// Package client implements the umbralink WebTransport client core. It is
// transport-only and UI-agnostic: it dials a WebTransport session, performs
// the signature-based authentication, applies the server-pushed topology as
// local 127.0.0.x listeners, and relays tunneled TCP/UDP traffic in both
// directions. Both the Fyne GUI client and the headless client build on it.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/webtransport-go"

	"github.com/zeront4e/umbralink/internal/e2e"
	"github.com/zeront4e/umbralink/internal/probe"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
	"github.com/zeront4e/umbralink/internal/version"
)

// ErrAwaitingApproval is returned by Connect when the server verified the
// client's key signature but the client is not (yet) registered: a join
// request was recorded and an admin must approve it before the client can
// connect. Connect actually returns an *awaitingApprovalError (which wraps
// this sentinel) carrying the client's short key-id so it can be told to
// the admin out-of-band. AwaitingKeyID extracts it.
var ErrAwaitingApproval = errors.New("awaiting admin approval")

// ErrRejected is returned (directly or wrapped) when the server refused this
// client for a reason that retrying cannot change: an invalid or expired key,
// a server error during the handshake, or an HTTP status that indicates a
// wrong address/credentials. Automatic reconnection treats it as permanent,
// so a rejected client does not keep hammering the server in the background.
var ErrRejected = errors.New("server rejected the client")

// awaitingApprovalError is the concrete error Connect returns for
// ErrAwaitingApproval. It carries the client's short key-id.
type awaitingApprovalError struct {
	keyID string
}

func (e *awaitingApprovalError) Error() string {
	return ErrAwaitingApproval.Error() + ": key-id " + e.keyID
}

// Unwrap reports that this is an ErrAwaitingApproval.
func (e *awaitingApprovalError) Unwrap() error { return ErrAwaitingApproval }

// AwaitingKeyID extracts the short key-id from an error chain containing
// ErrAwaitingApproval. It returns the key-id and true when present.
func AwaitingKeyID(err error) (string, bool) {
	var e *awaitingApprovalError
	if errors.As(err, &e) {
		return e.keyID, true
	}
	return "", false
}

// Identity is an unlocked client identity (Ed25519 keypair).
type Identity struct {
	Name      string
	CreatedAt time.Time
	PrivKey   []byte
	PubKey    []byte
}

// Status describes the current connection state (for UI status bars).
type Status struct {
	Connected bool
	RTT       time.Duration
	// Detail is the connected identity's name ("" when disconnected).
	Detail string
}

// Callbacks receives async events from a Client.
type Callbacks struct {
	// OnAuthResult is called with the server's authentication outcome.
	OnAuthResult func(protocol.AuthResult)
	// OnTopology is called with each topology update.
	OnTopology func(protocol.Topology)
	// OnServiceStatus is called when a peer reports service reachability.
	OnServiceStatus func(protocol.ServiceStatus)
	// OnServiceNotification is called for a service notification pushed by the
	// server for a service this client is allowed to reach. It is invoked on
	// its own goroutine so it may show the notification without blocking the
	// control stream.
	OnServiceNotification func(protocol.ServiceNotification)
	// OnServiceConfigStatus is called with the server's view of this client's
	// announced services (allowed/pending/conflict/not-configured).
	OnServiceConfigStatus func(protocol.ServiceConfigStatus)
	// OnStatus is called on connection-state and latency changes.
	OnStatus func(Status)
	// OnClose is called exactly once when the session ends (nil for a clean
	// close requested by the user, io.EOF for a remote close).
	OnClose func(error)
}

// Options configures a Client.
type Options struct {
	// Host is the server host (name or IP).
	Host string
	// Port is the server port. Defaults to protocol.DefaultPort when 0.
	Port int
	// Path is the WebTransport path. Defaults to protocol.DefaultPath.
	Path string
	// Identity is the client's unlocked keypair. Required.
	Identity *Identity
	// TLS is the TLS client configuration. Defaults to an empty config
	// (system CA verification, TLS 1.3).
	TLS *tls.Config
	// QUIC is the QUIC configuration.
	QUIC *quic.Config
	// Services, when non-empty, are announced to the server after
	// authentication (services this client exposes).
	Services []protocol.Service
	// ServiceAddr is the address at which this client's OWN services are
	// reached locally when a peer's tunneled connection/datagram arrives -
	// an IP or a hostname (resolved per dial). Default "127.0.0.1" when
	// empty. Set this to reach services that live outside the client's own
	// network namespace (e.g. a sibling container's name, or the Docker host
	// gateway) instead of sharing a network namespace or using host
	// networking.
	ServiceAddr string
	// Trust persists the user's manual peer-identity verification decisions.
	// When nil, an in-memory store is used (verification decisions are not
	// persisted, but end-to-end encryption still works).
	Trust *TrustStore
	// RequireVerified refuses client-to-client tunnels to peers the user has
	// not manually verified (and to peers whose verified key changed).
	RequireVerified bool
	// IdleTimeout, when greater than zero, closes the session after that long
	// without tunnel activity while no tunnel is open, so a mobile device can
	// power down instead of keeping the radio and the relay alive for nothing.
	// Control-plane keep-alive traffic (pings, probes) deliberately does NOT
	// count as activity: only real peer traffic through a listener, a UDP
	// datagram, or a user action (TouchActivity) does. The GUI enables it
	// while the app is in the background and suspends it in the foreground;
	// zero disables it entirely (e.g. the headless client).
	IdleTimeout time.Duration
	// Callbacks receives messages and close events.
	Callbacks Callbacks
	// Logger overrides the log destination.
	Logger *log.Logger
}

// Client is a live umbralink WebTransport client.
type Client struct {
	opts      Options
	log       *log.Logger
	transport *webtransport.Transport

	mu        sync.RWMutex
	session   *webtransport.Session
	ctrl      io.ReadWriteCloser
	writeMx   sync.Mutex
	closeOnce sync.Once
	closedCh  chan struct{}
	userClose bool
	closeErr  error // guarded by mu: the reason recorded by teardown
	// dialed is set once the WebTransport dial was attempted (webtransport's
	// Transport.Close touches state that only its Dial initializes, so closing
	// the transport of a client that never dialed panics).
	dialed atomic.Bool

	// Activity bookkeeping for the idle watchdog (see activity.go). The
	// timestamps are Unix nanoseconds. ActiveTunnels counts relays currently
	// carrying traffic (accepted local connections and incoming peer
	// streams), so an open tunnel keeps the session alive.
	activityLast  atomic.Int64
	activeTunnels atomic.Int32
	idleTimeout   atomic.Int64  // nanoseconds; 0 = disabled
	idleWake      chan struct{} // buffered: wakes the idle watchdog on a policy change

	topoMu   sync.RWMutex
	topology protocol.Topology

	// Service notification request/result correlation and the server's
	// advertised support (Hello/HelloAck capability).
	notifyMu             sync.Mutex
	pendingNotifications map[string]chan protocol.ServiceNotificationResult
	serverNotifications  atomic.Bool
	serverConfigRequests atomic.Bool

	configStatusMu sync.RWMutex
	configStatus   protocol.ServiceConfigStatus

	// serverName is the server's own peer name, learned from the
	// TLS-authenticated AuthResult (see protocol.AuthResult.ServerName). It is
	// the only peer a client may talk to in plaintext. Every other peer is
	// reached end-to-end. Guarded by mu.
	serverName string

	// myServices is the latest service list this client exposes (used by the
	// status probe).
	svcMu      sync.Mutex
	myServices []protocol.Service

	pingMu       sync.Mutex
	pendingPings map[string]time.Time
	lastRTT      atomic.Int64 // nanoseconds
	// lastControl is when the last control-plane message was received (Unix
	// nanoseconds. The handshake completion counts as one). pingLoop compares
	// it against the ping cadence to detect a session whose QUIC transport is
	// still alive but whose control stream stopped responding (a "zombie"
	// session: stale topology/status in the UI, tunnels that go nowhere).
	lastControl atomic.Int64

	// Status probe throttling (see statusProbeLoop): the last reachability
	// sent per "peer/service" and a kick channel used to probe immediately
	// after a topology change (so a newly joined peer learns the state).
	probeMu   sync.Mutex
	probeSent map[string]probeRecord
	probeKick chan struct{}

	listeners *listenerMgr
	peers     *peerManager
	trust     *TrustStore
	trustErr  error

	// requireVerified is the live strict-mode flag. Options.RequireVerified
	// seeds it. SetRequireVerified updates it for the current session and
	// drops unverified pairings immediately.
	requireVerified atomic.Bool

	udpErrMu sync.Mutex
	udpErrAt map[string]time.Time

	// notifySem bounds concurrent notification callback goroutines so a
	// malicious server cannot spawn an unbounded number of them.
	notifySem chan struct{}
}

const maxConcurrentNotifyCallbacks = 16

// notificationAllowed reports whether the notification's (owner, service)
// pair is visible in the current topology. This prevents a malicious relay
// from spoofing another owner's service name to evade a per-service mute.
func (c *Client) notificationAllowed(note protocol.ServiceNotification) bool {
	return c.topologyHasService(note.Owner, note.Service)
}

// topologyHasService reports whether the current topology contains peer's
// service. It bounds client-side status handling and rejects spoofed
// notification owners/services from a malicious relay.
func (c *Client) topologyHasService(peer, service string) bool {
	top := c.Topology()

	for _, p := range top.Peers {
		if p.ID != peer {
			continue
		}

		for _, svc := range p.Services {
			if svc.Name == service {
				return true
			}
		}
	}

	return false
}

// New creates a Client from options. Call Connect to establish the session.
func New(opts Options) *Client {
	lg := opts.Logger

	if lg == nil {
		lg = log.New(os.Stderr, "[umbralink-client] ", log.LstdFlags)
	}

	quicCfg := opts.QUIC

	if quicCfg == nil {
		quicCfg = &quic.Config{
			EnableDatagrams:                  true,
			EnableStreamResetPartialDelivery: true,
			// Keep the session alive when the app idles (e.g. in the
			// Android background). The cadence is a power/battery tradeoff:
			// a shorter period detects a dead path sooner but wakes the
			// mobile radio more often. 20s is the default, with a 90s idle
			// timeout, so a dead network is noticed within ~1.5 minutes
			// while an idle session costs only one tiny packet per 20s.
			KeepAlivePeriod: 20 * time.Second,
			MaxIdleTimeout:  90 * time.Second,
		}
	}

	tlsCfg := opts.TLS

	if tlsCfg == nil {
		tlsCfg = &tls.Config{
			MinVersion:       tls.VersionTLS13,
			CurvePreferences: security.DefaultCurvePreferences,
		}
	}

	c := &Client{
		opts: opts,
		log:  lg,
		transport: &webtransport.Transport{
			ApplicationProtocols: []string{protocol.AppProtocol},
			TLSClientConfig:      tlsCfg,
			QUICConfig:           quicCfg,
		},
		closedCh:             make(chan struct{}),
		pendingPings:         make(map[string]time.Time),
		pendingNotifications: make(map[string]chan protocol.ServiceNotificationResult),
		idleWake:             make(chan struct{}, 1),
		probeSent:            make(map[string]probeRecord),
		probeKick:            make(chan struct{}, 1),
		notifySem:            make(chan struct{}, maxConcurrentNotifyCallbacks),
	}

	if opts.IdleTimeout > 0 {
		c.idleTimeout.Store(int64(opts.IdleTimeout))
	}

	c.requireVerified.Store(opts.RequireVerified)

	trust := opts.Trust

	if trust == nil {
		ts, err := NewTrustStore("")

		if err != nil {
			c.trustErr = fmt.Errorf("load trust store: %w", err)
			trust = newMemoryTrustStore()
		} else {
			trust = ts
		}
	}

	c.trust = trust

	c.listeners = newListenerMgr(c)
	c.peers = newPeerManager(c)
	c.setMyServices(opts.Services)

	return c
}

// URL is the WebTransport URL this client dials.
func (c *Client) URL() string {
	port := c.opts.Port

	if port == 0 {
		port = protocol.DefaultPort
	}

	path := c.opts.Path

	if path == "" {
		path = protocol.DefaultPath
	}

	return "https://" + net.JoinHostPort(c.opts.Host, fmt.Sprint(port)) + path
}

// Name returns this client's name (its identity name).
func (c *Client) Name() string {
	if c.opts.Identity == nil {
		return ""
	}

	return c.opts.Identity.Name
}

// localServiceAddr is the address this client's own services are dialed at
// when a peer's traffic arrives for them (Options.ServiceAddr, or 127.0.0.1
// when unset).
func (c *Client) localServiceAddr() string {
	if c.opts.ServiceAddr != "" {
		return c.opts.ServiceAddr
	}

	return "127.0.0.1"
}

// newMemoryTrustStore returns a trust store that is never persisted.
func newMemoryTrustStore() *TrustStore {
	return &TrustStore{entries: make(map[string]PeerTrust)}
}

// Connect dials the server, performs the handshake and authentication, and
// starts the background loops. It returns once AuthResult was received.
func (c *Client) Connect(ctx context.Context) error {
	if c.opts.Identity == nil {
		return errors.New("client: identity is required")
	}

	if c.trustErr != nil {
		return c.trustErr
	}

	c.peers.rebuild()

	// webtransport's Transport.Close touches state that only its Dial
	// initializes. Mark the dial attempted so teardown can close the
	// transport safely (a client that never dialed must not panic on Close).
	c.dialed.Store(true)

	rsp, sess, err := c.transport.Dial(ctx, c.URL(), nil)

	if rsp != nil && (rsp.StatusCode == 404 || rsp.StatusCode == 401 || rsp.StatusCode == 403) {
		return fmt.Errorf("%w: server returned status %d", ErrRejected, rsp.StatusCode)
	}

	if err != nil {
		return err
	}

	// Close the session on the way out unless the handshake completes, so
	// the server releases it promptly. The server relies on this in
	// particular for the pending-approval case, where it ends the control
	// stream with a FIN and waits for the client to close the session.
	handshakeComplete := false

	defer func() {
		if !handshakeComplete {
			_ = sess.CloseWithError(webtransport.SessionErrorCode(0), "")
		}
	}()

	if rsp.StatusCode < 200 || rsp.StatusCode >= 300 {
		// A wrong path (404) or an authentication-style refusal will not
		// improve by retrying. An overload/5xx response (503 + Retry-After)
		// will. Only the permanent statuses wrap ErrRejected so a background
		// reconnect keeps retrying overload responses.
		if rsp.StatusCode == http.StatusNotFound ||
			rsp.StatusCode == http.StatusUnauthorized ||
			rsp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: server returned status %d", ErrRejected, rsp.StatusCode)
		}

		return fmt.Errorf("server returned non-2xx status %d", rsp.StatusCode)
	}

	// Refuse a non-hybrid outer key exchange before sending any credentials
	// or traffic. The server enforces the same requirement.
	if curve := sess.SessionState().ConnectionState.TLS.CurveID; !security.IsHybridCurve(curve) {
		return fmt.Errorf("server negotiated a non-hybrid key exchange group %s (a hybrid post-quantum group is required)", curve)
	}

	str, err := sess.OpenStream()

	if err != nil {
		return err
	}

	// Hello
	nonce, err := newNonce()

	if err != nil {
		return fmt.Errorf("generate hello nonce: %w", err)
	}

	c.serverNotifications.Store(false)
	c.serverConfigRequests.Store(false)

	hello, _ := protocol.EncodeJSON(&protocol.Hello{
		AppName: version.Name,
		Version: version.Version,
		Nonce:   nonce,
		Capabilities: []string{
			protocol.CapabilityServiceNotification,
			protocol.CapabilityServiceConfigRequests,
		},
	})

	if err := protocol.Encode(str, protocol.TypeHello, hello); err != nil {
		return err
	}

	// Wait for HelloAck with a fresh nonce.
	_ = str.SetReadDeadline(time.Now().Add(15 * time.Second))

	env, err := protocol.DecodeLimited(str, protocol.MaxAuthPayload)

	if err != nil {
		return fmt.Errorf("read hello-ack: %w", err)
	}

	if env.Type != protocol.TypeHelloAck {
		return fmt.Errorf("expected hello-ack, got type %d", env.Type)
	}

	var ack protocol.Hello

	if err := protocol.DecodeJSON(env.Data, &ack); err != nil {
		return fmt.Errorf("decode hello-ack: %w", err)
	}

	for _, capability := range ack.Capabilities {
		switch capability {
		case protocol.CapabilityServiceNotification:
			c.serverNotifications.Store(true)
		case protocol.CapabilityServiceConfigRequests:
			c.serverConfigRequests.Store(true)
		}
	}

	// Auth: sign name + key-creation time + this TLS connection's channel
	// binding + server nonce. The binding prevents a malicious server from
	// relaying the signature to another server the client is registered on.
	id := c.opts.Identity

	binding, err := security.AuthChannelBinding(sess.SessionState().ConnectionState.TLS)

	if err != nil {
		return fmt.Errorf("auth channel binding: %w", err)
	}

	payload := protocol.Auth{
		ClientName: id.Name,
		PublicKey:  security.EncodePublicKey(id.PubKey),
		CreatedAt:  id.CreatedAt.Unix(),
	}.SignPayload(ack.Nonce[:], binding)

	if payload == nil {
		return errors.New("auth payload field too long")
	}

	sig, err := security.Sign(id.PrivKey, payload)

	if err != nil {
		return err
	}

	authData, _ := protocol.EncodeJSON(&protocol.Auth{
		ClientName: id.Name,
		PublicKey:  security.EncodePublicKey(id.PubKey),
		CreatedAt:  id.CreatedAt.Unix(),
		Signature:  sig,
	})

	if err := protocol.Encode(str, protocol.TypeAuth, authData); err != nil {
		return err
	}

	// Wait for AuthResult.
	_ = str.SetReadDeadline(time.Now().Add(15 * time.Second))

	resEnv, err := protocol.DecodeLimited(str, protocol.MaxAuthPayload)

	if err != nil {
		return fmt.Errorf("read auth result: %w", err)
	}

	if resEnv.Type == protocol.TypeErr {
		return fmt.Errorf("%w: %s", ErrRejected, cappedServerError(resEnv.Data))
	}

	if resEnv.Type != protocol.TypeAuthResult {
		return fmt.Errorf("expected auth result, got type %d", resEnv.Type)
	}

	var result protocol.AuthResult

	if err := protocol.DecodeJSON(resEnv.Data, &result); err != nil {
		return fmt.Errorf("decode auth result: %w", err)
	}

	if !result.OK {
		if result.AwaitingApproval {
			return &awaitingApprovalError{keyID: security.ShortKeyID(result.Fingerprint)}
		}

		return fmt.Errorf("%w: authentication failed: %s", ErrRejected, result.Error)
	}

	_ = str.SetReadDeadline(time.Time{})

	c.mu.Lock()
	c.session = sess
	c.ctrl = str
	c.serverName = result.ServerName
	c.mu.Unlock()

	// The handshake itself is the first activity: start the idle clock here
	// rather than at construction (a slow first dial must not count as idle).
	c.TouchActivity()

	// ...and the first control-plane response: the liveness watchdog counts
	// from the handshake answer, not from zero.
	c.lastControl.Store(time.Now().UnixNano())

	go c.readLoop(sess, str)
	go c.acceptStreamsLoop(sess)
	go c.datagramLoop(sess)
	go c.pingLoop()
	go c.statusProbeLoop()
	go c.idleWatchLoop()

	if cb := c.opts.Callbacks.OnAuthResult; cb != nil {
		cb(result)
	}

	c.sendStatus(Status{Connected: true, Detail: id.Name})

	// Announce our own services.
	if len(c.opts.Services) > 0 {
		_ = c.SendServiceAnnounce(c.opts.Services)
	}

	handshakeComplete = true

	return nil
}

// statusProbeInterval is how often the client checks its own services.
const statusProbeInterval = 5 * time.Second

// setMyServices records the services this client currently exposes.
func (c *Client) setMyServices(services []protocol.Service) {
	c.svcMu.Lock()
	c.myServices = append([]protocol.Service(nil), services...)
	c.svcMu.Unlock()
}

// exposedService reports whether this client's current announce list exposes
// a port/protocol. The tunnel data path must only dial its own services: the
// target port rides in the server-supplied data header, and dialing whatever
// port the server names would let a rogue server use this client as a blind
// proxy to arbitrary local listeners (port scans, local admin ports).
func (c *Client) exposedService(proto byte, port int) bool {
	name := "tcp"

	if proto == protocol.ProtoUDP {
		name = "udp"
	}

	c.svcMu.Lock()

	defer c.svcMu.Unlock()

	for _, svc := range c.myServices {
		for _, p := range svc.Ports {
			if p.Port == port && strings.EqualFold(p.Protocol, name) {
				return true
			}
		}
	}

	return false
}

// ServerSupportsServiceConfigRequests reports whether the connected server
// advertised the service-config-requests capability in HelloAck.
func (c *Client) ServerSupportsServiceConfigRequests() bool {
	return c.serverConfigRequests.Load()
}

// ServiceConfigStatus returns the latest server-reported configuration status
// for this client's announced services.
func (c *Client) ServiceConfigStatus() protocol.ServiceConfigStatus {
	c.configStatusMu.RLock()
	defer c.configStatusMu.RUnlock()

	return c.configStatus
}

// SendServiceAnnounce publishes the services this client exposes.
func (c *Client) SendServiceAnnounce(services []protocol.Service) error {
	c.setMyServices(services)

	data, err := protocol.EncodeJSON(&protocol.ServiceAnnounce{Services: services})

	if err != nil {
		return err
	}

	return c.sendControl(protocol.TypeServiceAnnounce, data)
}

// Topology returns the most recent topology.
func (c *Client) Topology() protocol.Topology {
	c.topoMu.RLock()

	defer c.topoMu.RUnlock()

	return c.topology
}

// BindErrors returns local listener bind errors (e.g. port in use), keyed by
// "ip:port/proto" - for UI display.
func (c *Client) BindErrors() map[string]error {
	return c.listeners.bindErrors()
}

// RTT returns the last measured round trip time (0 if not yet measured).
func (c *Client) RTT() time.Duration {
	return time.Duration(c.lastRTT.Load())
}

func (c *Client) sendControl(t protocol.Type, data []byte) error {
	c.mu.RLock()

	if c.closedChClosed() || c.ctrl == nil {
		c.mu.RUnlock()
		return errors.New("client is not connected")
	}

	ctrl := c.ctrl

	c.mu.RUnlock()
	c.writeMx.Lock()

	defer c.writeMx.Unlock()

	return protocol.Encode(ctrl, t, data)
}

// openDataStream opens a fresh data-plane stream for (proto, port, target),
// wrapped in the end-to-end encryption layer when the target is another
// client. Traffic to the server itself (its own services) stays on the
// transport, because the server is the endpoint.
func (c *Client) openDataStream(proto byte, port int, target string) (io.ReadWriteCloser, error) {
	c.mu.RLock()

	sess := c.session

	closed := c.closedChClosed()

	c.mu.RUnlock()

	if closed || sess == nil {
		return nil, errors.New("client is not connected")
	}

	str, err := sess.OpenStream()

	if err != nil {
		return nil, err
	}

	// A local application is using a tunnel listener: that is real activity
	// for the idle watchdog.
	c.TouchActivity()

	if err := protocol.EncodeDataHeader(str, proto, port, target, c.Name()); err != nil {
		_ = str.Close()
		return nil, err
	}

	if c.isServerPeer(target) {
		// Use the data-stream adapter so a hard teardown cancels the receive
		// side too (a bare WebTransport Stream.Close only sends a FIN).
		return newWTDataStream(str), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), e2e.PairingTimeout)
	defer cancel()

	pair, err := c.peers.ensure(ctx, target)

	if err != nil {
		_ = str.Close()
		return nil, err
	}

	// Bind the routing header into the stream so the relay cannot rewrite it
	// (see e2e.Pair.OpenStream).
	hdrAAD := protocol.DataHeader{Proto: proto, Port: port, Target: target, Source: c.Name()}.AAD()

	es, err := pair.OpenStream(newWTDataStream(str), hdrAAD)

	if err != nil {
		_ = str.Close()
		return nil, err
	}

	return es, nil
}

// sendDatagram sends one data-plane UDP datagram to (target, port), sealed
// with the peer's end-to-end key when the target is another client.
func (c *Client) sendDatagram(proto byte, port int, target string, payload []byte) error {
	c.mu.RLock()

	sess := c.session
	closed := c.closedChClosed()

	c.mu.RUnlock()

	if closed || sess == nil {
		return errors.New("client is not connected")
	}

	c.TouchActivity()

	source := c.Name()

	var hdrBuf bytes.Buffer

	if err := protocol.EncodeDataHeader(&hdrBuf, proto, port, target, source); err != nil {
		return err
	}

	header := hdrBuf.Bytes()

	if c.isServerPeer(target) {
		out := make([]byte, 0, len(header)+len(payload))
		out = append(out, header...)
		out = append(out, payload...)

		return sess.SendDatagram(out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), e2e.PairingTimeout)
	defer cancel()

	pair, err := c.peers.ensure(ctx, target)

	if err != nil {
		return err
	}

	sealed, err := pair.SealDatagram(protocol.DataHeader{Proto: proto, Port: port, Target: target, Source: source}.AAD(), payload)

	if err != nil {
		return err
	}

	out := make([]byte, 0, len(header)+len(sealed))
	out = append(out, header...)
	out = append(out, sealed...)

	return sess.SendDatagram(out)
}

func (c *Client) dispatchNotification(cb func(protocol.ServiceNotification), note protocol.ServiceNotification) {
	if c.notifySem == nil {
		go cb(note)

		return
	}

	select {
	case c.notifySem <- struct{}{}:
		go func() {
			defer func() { <-c.notifySem }()

			cb(note)
		}()
	default:
		c.log.Printf("dropping service notification: callback backlog full")
	}
}

func (c *Client) closedChClosed() bool {
	select {
	case <-c.closedCh:
		return true
	default:
		return false
	}
}

// Close cleanly tears down the session.
func (c *Client) Close() {
	c.mu.Lock()

	c.userClose = true

	c.mu.Unlock()
	c.teardown(nil)
}

// Done returns a channel closed when the session ends.
func (c *Client) Done() <-chan struct{} { return c.closedCh }

// CloseError returns the reason recorded when the session ended: nil for a
// clean user-requested Close, ErrIdleTimeout when the idle watchdog closed it,
// or the transport/protocol error that ended it. It is valid only after Done
// is closed (and returns nil before then). Keepers use it to decide whether a
// reconnect is appropriate.
func (c *Client) CloseError() error {
	c.mu.RLock()

	defer c.mu.RUnlock()

	if !c.closedChClosedLocked() {
		return nil
	}

	return c.closeErr
}

func (c *Client) closedChClosedLocked() bool {
	select {
	case <-c.closedCh:
		return true
	default:
		return false
	}
}

func (c *Client) teardown(closeErr error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closeErr = closeErr
		c.mu.Unlock()

		close(c.closedCh)

		c.listeners.teardown()
		c.peers.reset()

		c.mu.RLock()

		sess := c.session

		c.mu.RUnlock()

		if sess != nil {
			_ = sess.CloseWithError(webtransport.SessionErrorCode(0), "closed")
		}

		// webtransport's Transport.Close only cancels an in-flight dial. It
		// touches state Dial initializes, so it must not run for a client
		// that never dialed (which would panic on a nil cancel).
		if c.transport != nil && c.dialed.Load() {
			_ = c.transport.Close()
		}

		// Notify exactly once, inside the once-guarded teardown, so racing
		// close paths cannot invoke callbacks twice or with conflicting
		// reasons.
		if !c.userCloseFlag() {
			if cb := c.opts.Callbacks.OnClose; cb != nil {
				cb(closeErr)
			}
		}

		c.sendStatus(Status{Connected: false, Detail: "disconnected"})
	})
}

func (c *Client) userCloseFlag() bool {
	c.mu.RLock()

	defer c.mu.RUnlock()

	return c.userClose
}

func (c *Client) sendStatus(st Status) {
	if cb := c.opts.Callbacks.OnStatus; cb != nil {
		cb(st)
	}
}

func (c *Client) setTopology(top protocol.Topology) {
	top = sanitizeTopology(top)

	c.topoMu.Lock()

	c.topology = top

	c.topoMu.Unlock()

	c.peers.onTopology(top)
	c.listeners.apply(top)

	// A peer joining may need our reachability soon (its UI shows our
	// services): probe immediately instead of waiting for the next tick.
	select {
	case c.probeKick <- struct{}{}:
	default:
	}

	if cb := c.opts.Callbacks.OnTopology; cb != nil {
		cb(top)
	}
}

// readLoop dispatches control messages until the session ends.
func (c *Client) readLoop(sess *webtransport.Session, str io.ReadWriteCloser) {
	defer str.Close()

	var closeErr error

	for {
		env, err := protocol.Decode(str)

		if err != nil {
			closeErr = err
			break
		}

		// Any control-plane message proves the session's control stream is
		// still flowing. The liveness watchdog in pingLoop watches this.
		c.lastControl.Store(time.Now().UnixNano())

		switch env.Type {
		case protocol.TypeTopology:
			var top protocol.Topology
			if err := protocol.DecodeJSON(env.Data, &top); err != nil {
				c.log.Printf("decode topology: %v", err)
				continue
			}
			c.setTopology(top)
		case protocol.TypeServiceStatus:
			var st protocol.ServiceStatus
			if err := protocol.DecodeJSON(env.Data, &st); err == nil {
				if !c.topologyHasService(st.Peer, st.Service) {
					continue
				}

				if cb := c.opts.Callbacks.OnServiceStatus; cb != nil {
					cb(st)
				}
			}
		case protocol.TypeServiceNotifyResult:
			var res protocol.ServiceNotificationResult
			if err := protocol.DecodeJSON(env.Data, &res); err == nil {
				c.notifyMu.Lock()

				ch := c.pendingNotifications[res.RequestID]

				if ch != nil {
					delete(c.pendingNotifications, res.RequestID)

					select {
					case ch <- res:
					default:
					}
				}

				c.notifyMu.Unlock()
			}
		case protocol.TypeServiceNotification:
			var note protocol.ServiceNotification
			if err := protocol.DecodeJSON(env.Data, &note); err == nil {
				if !c.notificationAllowed(note) {
					c.log.Printf("dropping service notification for unknown service %q of %q",
						sanitizeClientLog(note.Service, 64), sanitizeClientLog(note.Owner, 64))
					continue
				}

				if cb := c.opts.Callbacks.OnServiceNotification; cb != nil {
					c.dispatchNotification(cb, note)
				}
			} else {
				c.log.Printf("decode service notification: %v", err)
			}
		case protocol.TypeServiceConfigStatus:
			var status protocol.ServiceConfigStatus
			if err := protocol.DecodeJSON(env.Data, &status); err == nil {
				c.configStatusMu.Lock()
				c.configStatus = status
				c.configStatusMu.Unlock()

				if cb := c.opts.Callbacks.OnServiceConfigStatus; cb != nil {
					go cb(status)
				}
			} else {
				c.log.Printf("decode service config status: %v", err)
			}
		case protocol.TypePong:
			c.handlePong(env.Data)
		case protocol.TypeErr:
			c.log.Printf("server error: %s", sanitizeClientLog(cappedServerError(env.Data), 512))
		}
	}

	if closeErr != nil && !errors.Is(closeErr, io.EOF) && !c.userCloseFlag() {
		c.log.Printf("session closed: %v", closeErr)
	}

	c.teardown(closeErr)
}

// maxIncomingClientStreams bounds concurrent incoming stream handlers on a
// client. A malicious server can otherwise open streams faster than they are
// processed and park an unbounded number of goroutines.
const maxIncomingClientStreams = 256

// incomingHeaderTimeout bounds how long a stream may take to deliver its
// plaintext data header/prefix before it is torn down.
const incomingHeaderTimeout = 5 * time.Second

// acceptStreamsLoop handles data streams opened by the server (traffic for
// services this client exposes).
func (c *Client) acceptStreamsLoop(sess *webtransport.Session) {
	ctx := sess.Context()
	sem := make(chan struct{}, maxIncomingClientStreams)

	for {
		str, err := sess.AcceptStream(ctx)

		if err != nil {
			return
		}

		select {
		case sem <- struct{}{}:
			go func() {
				defer func() { <-sem }()

				c.handleIncomingStream(str)
			}()
		default:
			c.log.Printf("dropping incoming stream: too many concurrent streams")
			abortWTStream(str)
		}
	}
}

// abortWTStream closes both directions of a WebTransport stream. Close alone
// only sends FIN on the send side.
func abortWTStream(str *webtransport.Stream) {
	if str == nil {
		return
	}

	str.CancelRead(0)
	str.CancelWrite(0)
	_ = str.Close()
}

func (c *Client) handleIncomingStream(str *webtransport.Stream) {
	defer abortWTStream(str)

	// Bound the unauthenticated header/prefix phase so a stalled stream cannot
	// pin a handler goroutine forever.
	_ = str.SetReadDeadline(time.Now().Add(incomingHeaderTimeout))

	hdr, err := protocol.DecodeDataHeader(str)

	if err != nil {
		return
	}

	// An incoming pairing stream: run the responder side of the E2E
	// handshake. Pairing carries no service traffic. Clear our short header
	// deadline. The pairing handshake sets its own 15s deadline.
	if hdr.Proto == protocol.ProtoPair {
		if hdr.Target != c.Name() {
			return
		}

		_ = str.SetReadDeadline(time.Time{})

		c.peers.accept(str, hdr)

		return
	}

	if hdr.Proto != protocol.ProtoTCP {
		return
	}

	if hdr.Target != c.Name() {
		return
	}

	// Client-to-client data is end-to-end encrypted. There is no plaintext
	// path. Only the server itself may source plaintext TCP traffic, and it
	// never relays its own services through a client, so any plaintext
	// client-to-client stream is refused.
	if hdr.Source == "" || hdr.Source == c.Name() || c.isServerPeer(hdr.Source) {
		c.log.Printf("dropping incoming tcp for %s: missing or invalid source", c.Name())

		return
	}

	// Only dial ports this client actually exposes. Any other port the
	// server names is dropped (see exposedService).
	if !c.exposedService(protocol.ProtoTCP, hdr.Port) {
		c.log.Printf("incoming tcp for %s: dropping, port %d is not an exposed service", c.Name(), hdr.Port)

		return
	}

	prefix, err := e2e.ReadPrefix(str)

	if err != nil {
		c.log.Printf("incoming tcp from %s: %s", sanitizeClientLog(hdr.Source, 64), sanitizeClientLog(err.Error(), 256))

		return
	}

	_ = str.SetReadDeadline(time.Time{})

	// Wait briefly for the pairing to be recorded: the peer may open its
	// first stream microseconds before our accept path finishes.
	pair, ok := c.peers.pairForPeerByIDWait(prefix.ID, hdr.Source, 2*time.Second)

	if !ok {
		c.log.Printf("incoming tcp from %s: no pairing for stream (dropped)", sanitizeClientLog(hdr.Source, 64))

		return
	}

	es, err := pair.AcceptStream(newWTDataStream(str), prefix, hdr.AAD())

	if err != nil {
		c.log.Printf("incoming tcp from %s: %s", sanitizeClientLog(hdr.Source, 64), sanitizeClientLog(err.Error(), 256))

		return
	}

	localAddr := c.localServiceAddr()

	conn, err := net.DialTimeout("tcp", net.JoinHostPort(localAddr, fmt.Sprint(hdr.Port)), 5*time.Second)

	if err != nil {
		c.log.Printf("incoming tcp for %s:%d: local service not reachable: %v", localAddr, hdr.Port, err)

		return
	}

	defer conn.Close()

	// A peer's application is using one of our exposed services: real
	// activity, and an open tunnel keeps the session alive indefinitely.
	c.beginTunnel()

	defer c.endTunnel()

	relay(&activityRW{c: c, inner: es}, &activityRW{c: c, inner: conn})
}

// datagramLoop handles UDP datagrams sent by the server (responses for UDP
// services this client exposes, or forwarded client-to-client traffic).
func (c *Client) datagramLoop(sess *webtransport.Session) {
	ctx := sess.Context()

	for {
		b, err := sess.ReceiveDatagram(ctx)

		if err != nil {
			return
		}

		r := &sliceReader{data: b}

		hdr, err := protocol.DecodeDataHeader(r)

		if err != nil || hdr.Proto != protocol.ProtoUDP {
			continue
		}

		if hdr.Target != c.Name() {
			continue
		}

		payload := r.rest()

		if hdr.Source == "" || hdr.Source == c.Name() {
			continue
		}

		// Every datagram delivered to this client's own services must be
		// end-to-end authenticated. There is no plaintext server→client UDP
		// path: a server-sourced datagram is not a legitimate sender of this
		// client's services, and accepting one would let a malicious server
		// inject plaintext into them (bypassing E2E).
		id, err := e2e.DatagramPairID(payload)

		if err != nil {
			continue
		}

		pair, ok := c.peers.pairForPeerByIDWait(id, hdr.Source, 0)

		if !ok {
			c.logUDPErrThrottled(hdr.Source, "no pairing for datagram (dropped)")

			continue
		}

		plain, err := pair.OpenDatagram(hdr.AAD(), payload)

		if err != nil {
			c.logUDPErrThrottled(hdr.Source, err.Error())

			continue
		}

		c.TouchActivity()

		c.listeners.udpIncoming(hdr.Source, hdr.Port, plain)
	}
}

// logUDPErrThrottled logs at most one datagram error message per source peer
// per 10 seconds, so a hostile relay cannot flood the log by replaying
// malformed datagrams.
func (c *Client) logUDPErrThrottled(source, msg string) {
	const window = 10 * time.Second

	now := time.Now()

	c.udpErrMu.Lock()

	if c.udpErrAt == nil {
		c.udpErrAt = make(map[string]time.Time)
	}

	if last, ok := c.udpErrAt[source]; ok && now.Sub(last) < window {
		c.udpErrMu.Unlock()

		return
	}

	c.udpErrAt[source] = now

	c.udpErrMu.Unlock()

	c.log.Printf("udp from %s: %s", sanitizeClientLog(source, 64), sanitizeClientLog(msg, 256))
}

// maxPendingPings bounds the map of pings awaiting a reply: a peer that never
// pongs would otherwise grow the map by one entry per ping tick forever.
const maxPendingPings = 64

// pendingPingMaxAge drops pings older than this on every tick: once a ping is
// older than the session's idle timeout, its pong (if it ever arrives) can no
// longer keep the session alive, so the entry is only a leak.
const pendingPingMaxAge = 3 * time.Minute

// Latency ping cadence. While the tunnel is in use the RTT is refreshed every
// 2 seconds (what the UI shows). An idle session pings only every 30 seconds:
// on a phone every radio wake-up has a fixed power cost far above the bytes,
// so the idle cadence is deliberately slow. Control-plane pings do not reset
// the idle clock (see activity.go).
const (
	pingActiveInterval = 2 * time.Second
	pingIdleInterval   = 30 * time.Second
	// pingActiveWindow is how long after the last real activity the fast
	// cadence is kept (a just-finished transfer leaves the UI "hot").
	pingActiveWindow = 30 * time.Second
)

// pingInterval returns the cadence for the next latency probe.
func (c *Client) pingInterval() time.Duration {
	if last := c.LastActivity(); !last.IsZero() && time.Since(last) < pingActiveWindow {
		return pingActiveInterval
	}

	return pingIdleInterval
}

// pingLoop probes latency, slowing down when the link is idle. It is also the
// control-plane liveness watchdog: if no control message (a pong, a topology
// update, a service status, ...) arrives for several ping cycles, the QUIC
// transport is still "alive" but the control stream has gone deaf - a zombie
// session with a stale topology and service statuses in the UI and local
// listeners dialing into a dead relay. It tears the session down so the
// supervisor redials and re-receives the current topology and statuses.
func (c *Client) pingLoop() {
	for {
		wait := c.pingInterval()

		t := time.NewTimer(wait)

		select {
		case <-t.C:
		case <-c.closedCh:
			t.Stop()
			return
		}

		seq := make([]byte, 8)
		_, _ = rand.Read(seq)
		now := time.Now()
		c.pingMu.Lock()
		c.prunePendingPingsLocked(now)
		if len(c.pendingPings) >= maxPendingPings {
			c.dropOldestPendingPingLocked()
		}
		c.pendingPings[string(seq)] = now
		c.pingMu.Unlock()
		if err := c.sendControl(protocol.TypePing, seq); err != nil {
			// The control stream stopped accepting writes: the session is
			// dead. teardown is once-guarded, so this is a no-op when the
			// session already ended (a user close records nil instead).
			c.teardown(err)

			return
		}

		c.watchControlLiveness(wait)
	}
}

// watchControlLiveness closes the session when the control plane has been
// silent for several ping cycles. Pongs are control messages, so a healthy
// session refreshes lastControl within one cycle. Silence means the server -
// or the path to it - stopped answering without the QUIC transport noticing
// (a half-open network, a stuck stream after a Wi-Fi/sleep transition). The
// window follows the current cadence: three cycles is about 6 s while the
// tunnel is in use and about 90 s when it is idle (matching the slow idle
// ping, which a mobile radio should not wake more often).
func (c *Client) watchControlLiveness(cycle time.Duration) {
	last := c.lastControl.Load()

	if last == 0 {
		return
	}

	since := time.Since(time.Unix(0, last))

	if since <= 3*cycle {
		return
	}

	c.log.Printf("no control response from the server for %s. Closing the session to redial", since.Round(time.Second))

	c.teardown(fmt.Errorf("no control response from the server for %s", since.Round(time.Second)))
}

// prunePendingPingsLocked drops replies that can no longer matter. The caller
// holds c.pingMu.
func (c *Client) prunePendingPingsLocked(now time.Time) {
	for k, sentAt := range c.pendingPings {
		if now.Sub(sentAt) > pendingPingMaxAge {
			delete(c.pendingPings, k)
		}
	}
}

// dropOldestPendingPingLocked removes the oldest pending ping. The caller
// holds c.pingMu and the map must be at its cap.
func (c *Client) dropOldestPendingPingLocked() {
	var oldestKey string

	var oldest time.Time

	for k, sentAt := range c.pendingPings {
		if oldestKey == "" || sentAt.Before(oldest) {
			oldestKey = k
			oldest = sentAt
		}
	}

	delete(c.pendingPings, oldestKey)
}

func (c *Client) handlePong(data []byte) {
	if len(data) != 8 {
		return
	}

	key := string(data)

	c.pingMu.Lock()

	sentAt, ok := c.pendingPings[key]

	delete(c.pendingPings, key)

	c.pingMu.Unlock()

	if !ok {
		return
	}

	rtt := time.Since(sentAt)

	c.lastRTT.Store(int64(rtt))

	c.sendStatus(Status{Connected: true, RTT: rtt, Detail: c.Name()})
}

// Status-probe cadence. Reachability is advisory, and every report is relayed
// to every peer, so an idle client probes rarely. Only a *changed* status (or
// one older than statusProbeRefresh) is actually sent. The probe itself is a
// cheap local TCP dial.
const (
	statusProbeRefresh = 60 * time.Second
	// statusProbeSettle makes a probe the server just kicked wait a moment:
	// the new topology and the peer's listeners need a beat to come up.
	statusProbeSettle = 500 * time.Millisecond
)

// probeRecord is the last reachability report sent for one service.
type probeRecord struct {
	reachable bool
	sentAt    time.Time
}

// statusProbeStep is how long to wait before the next probe: fast while the
// tunnel is in use (the UI is watching), slow when idle.
func (c *Client) statusProbeStep() time.Duration {
	if last := c.LastActivity(); !last.IsZero() && time.Since(last) < pingActiveWindow {
		return statusProbeInterval
	}

	return 3 * statusProbeInterval
}

// statusProbeLoop periodically checks the reachability of this client's own
// exposed services and reports changes to the server, which relays them to the
// other connected clients.
func (c *Client) statusProbeLoop() {
	for {
		t := time.NewTimer(c.statusProbeStep())

		select {
		case <-t.C:
			c.probeMyServices()
		case <-c.probeKick:
			t.Stop()

			select {
			case <-time.After(statusProbeSettle):
			case <-c.closedCh:
				return
			}

			c.probeMyServices()
		case <-c.closedCh:
			t.Stop()

			return
		}
	}
}

// probeMyServices checks the local ports of every service this client exposes
// and sends a TypeServiceStatus report for each service that can be checked.
// The data path dials this client's own services at localServiceAddr():<port>,
// so the probe uses the same address.
func (c *Client) probeMyServices() {
	c.svcMu.Lock()

	services := c.myServices

	c.svcMu.Unlock()

	name := c.Name()

	for _, svc := range services {
		ports := make([]probe.Port, 0, len(svc.Ports))

		for _, p := range svc.Ports {
			ports = append(ports, probe.Port{Port: p.Port, Protocol: p.Protocol})
		}

		reachable, checkable := probe.CheckService(c.localServiceAddr(), ports)

		if !checkable {
			continue
		}

		if !c.statusShouldSend(name+"/"+svc.Name, reachable) {
			continue
		}

		data, err := protocol.EncodeJSON(&protocol.ServiceStatus{
			Peer:      name,
			Service:   svc.Name,
			Reachable: reachable,
		})

		if err != nil {
			return
		}

		if err := c.sendControl(protocol.TypeServiceStatus, data); err != nil {
			return // session ended
		}
	}
}

// statusShouldSend reports whether this reachability must be sent now: it
// changed, or the last report is older than statusProbeRefresh (so a peer
// that connected later still learns the state), or it was never sent. It
// records the send.
func (c *Client) statusShouldSend(key string, reachable bool) bool {
	now := time.Now()

	c.probeMu.Lock()

	defer c.probeMu.Unlock()

	if prev, ok := c.probeSent[key]; ok &&
		prev.reachable == reachable &&
		now.Sub(prev.sentAt) < statusProbeRefresh {
		return false
	}

	c.probeSent[key] = probeRecord{reachable: reachable, sentAt: now}

	return true
}

// relay copies bytes bidirectionally between a and b and blocks until the
// tunnel is fully torn down. When one direction reaches EOF (its peer stopped
// sending), the corresponding far end is half-closed (FIN) so that peer
// observes end-of-stream, while the opposite direction keeps flowing. Both
// ends are fully closed only once both directions have finished, or
// immediately if a hard error/reset occurs.
func relay(a, b io.ReadWriteCloser) {
	var once sync.Once

	teardown := func() {
		once.Do(func() {
			for _, c := range []io.ReadWriteCloser{a, b} {
				if st, ok := c.(*webtransport.Stream); ok {
					st.CancelRead(0)
					st.CancelWrite(0)
				}

				_ = c.Close()
			}
		})
	}

	// halfClose closes the sending side of w (FIN) without touching its
	// receiving side, if the concrete type supports it.
	halfClose := func(w io.ReadWriteCloser) {
		if hc, ok := w.(interface{ CloseWrite() error }); ok {
			_ = hc.CloseWrite()
		} else {
			_ = w.Close()
		}
	}

	done := make(chan struct{}, 2)

	go func() {
		if _, err := io.Copy(b, a); err != nil && !errors.Is(err, io.EOF) {
			teardown()
		} else {
			halfClose(b)
		}

		done <- struct{}{}
	}()
	go func() {
		if _, err := io.Copy(a, b); err != nil && !errors.Is(err, io.EOF) {
			teardown()
		} else {
			halfClose(a)
		}
		done <- struct{}{}
	}()
	<-done
	<-done
	teardown()
}

// activityRW wraps a ReadWriteCloser and records tunnel activity on every
// successful write, so an active long-lived relay keeps LastActivity fresh
// even when no new tunnel is opened.
type activityRW struct {
	c     *Client
	inner io.ReadWriteCloser
}

func (a *activityRW) Read(p []byte) (int, error) { return a.inner.Read(p) }

func (a *activityRW) Write(p []byte) (int, error) {
	n, err := a.inner.Write(p)

	if n > 0 {
		a.c.TouchActivity()
	}

	return n, err
}

func (a *activityRW) Close() error { return a.inner.Close() }

func (a *activityRW) CloseWrite() error {
	if cw, ok := a.inner.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}

	return a.inner.Close()
}

// appendWriter is an io.Writer that appends to a byte slice.
type appendWriter struct {
	buf *[]byte
}

func (w *appendWriter) Write(p []byte) (int, error) {
	*w.buf = append(*w.buf, p...)
	return len(p), nil
}

// sliceReader reads from a slice with an offset.
type sliceReader struct {
	data []byte
	off  int
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}

	n := copy(p, r.data[r.off:])

	r.off += n

	return n, nil
}

func (r *sliceReader) rest() []byte {
	return r.data[r.off:]
}

func newNonce() ([16]byte, error) {
	var n [16]byte

	if _, err := rand.Read(n[:]); err != nil {
		return n, err
	}

	return n, nil
}

// makeNonce is the test helper form. Production handshakes use newNonce.
func makeNonce() [16]byte {
	n, err := newNonce()

	if err != nil {
		panic(err)
	}

	return n
}

// maxServerErrorBytes caps how much of a server-supplied error message is
// copied into local error strings and logs: a hostile server could otherwise
// force multi-megabyte "error" text into the UI and terminal.
const maxServerErrorBytes = 256

// cappedServerError returns the server error text for display, truncated to a
// bounded prefix plus an ellipsis marker when it exceeds the cap.
func cappedServerError(data []byte) string {
	if len(data) <= maxServerErrorBytes {
		return string(data)
	}

	return string(bytes.ToValidUTF8(data[:maxServerErrorBytes], []byte("\uFFFD"))) + "…"
}
