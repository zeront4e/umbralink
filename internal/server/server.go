// Package server implements the umbralink WebTransport (HTTP/3 over QUIC/TLS)
// server: client authentication, the peer registry and topology distribution,
// and the data-plane relay that forwards tunneled TCP/UDP traffic between
// clients and the server's own local services.
package server

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/webtransport-go"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// Options configures a Server.
type Options struct {
	// Cfg is the initial (validated) configuration.
	Cfg *config.File
	// ConfigPath, when set, enables runtime config reloading by watching the
	// file. Invalid reloads are rejected and the previous config stays active.
	ConfigPath string
	// WebUIListen is where the management web UI listens (default
	// 127.0.0.1:7243; "off" disables it).
	WebUIListen string
	// WebUISecretPath is an explicit path to the web UI password file. When
	// empty, server-webui-secret.txt is looked up next to the binary and in
	// the working directory. The web UI only starts when the file exists and
	// holds a password hash. There is no unauthenticated mode.
	WebUISecretPath string
	// WebUIAllowExposed permits binding the web UI to a non-loopback
	// address. It is only for container deployments whose published port is
	// itself bound to host loopback: the web UI speaks plain HTTP, so any
	// other exposure sends the password in cleartext.
	WebUIAllowExposed bool
	// Logger overrides the log destination. It is treated as a plain line
	// sink: each formatted log line is emitted to it via Print, so use a
	// logger without prefix or flags (e.g. log.New(w, "", 0)) to avoid
	// duplicate decoration.
	Logger *log.Logger
}

// Server is a running umbralink server.
type Server struct {
	opts   Options
	log    *log.Logger
	logBuf *logRing // in-memory recent log lines, served by the web UI /api/logs
	state  state
	wt     *webtransport.Server
	h3     *http3.Server
	leafMu sync.RWMutex // guards leaf (set in Start for ACME)
	leaf   *x509.Certificate
	tlsCfg *tls.Config
	acme   *acmeManager // in-process Let's Encrypt (set when tls.acme-domain is set)

	// wtSessions maps live WebTransport sessions to their umbralink session
	// (so data streams/datagrams can find their source client).
	wtSessionsMu sync.RWMutex
	wtSessions   map[*webtransport.Session]*session

	// udpSockets caches dials to the server's own local UDP services.
	udpMu      sync.Mutex
	udpSockets map[string]*udpEntry

	watcher    *config.FileWatcher
	webui      *webUI
	httpAPI    *httpapi.Manager
	httpAPIErr error
	closeCh    chan struct{}
	closeOnce  sync.Once

	// joinStore records join requests from unregistered clients (persisted
	// to join-requests.json next to the config file when ConfigPath is set).
	joinStore *joinStore

	// serviceRequests records announced services that are not yet configured
	// (persisted to service-requests.json next to the config file).
	serviceRequests *serviceRequestStore

	// pairings bounds client-to-client pairing streams (see pairing.go).
	pairings *pairingLimiter

	// statusMu/statusCache throttle service-reachability broadcasts (see
	// statusfeed.go): a status is broadcast when it changes or once per
	// refresh interval, instead of on every probe tick, so idle clients are
	// not woken every few seconds.
	statusMu    sync.Mutex
	statusCache map[string]serviceStatusEntry

	// bcMu/bcTimer coalesce rapid topology changes (service announces) into
	// at most one broadcast per topologyBroadcastMinInterval: every announce
	// updates the announced state immediately (so none is lost), but the
	// O(clients×services) broadcast that each one would trigger is bounded.
	bcMu        sync.Mutex
	bcTimer     *time.Timer
	broadcastMu sync.Mutex

	// sessionCount tracks in-flight client sessions (from acceptance in the
	// mux until handleSession returns). It bounds the total concurrent work
	// a burst of inbound connections can force, independent of the
	// authenticated live registry.
	sessionCount atomic.Int64

	// sessionsByIP bounds how many in-flight sessions one source address may
	// hold, so a single host cannot occupy every slot before authenticating.
	ipMu         sync.Mutex
	sessionsByIP map[string]int

	// QUIC-level connection accounting. The HTTP handler only sees requests
	// that complete an HTTP/3 request. A peer can otherwise open unlimited
	// QUIC connections that never send a request and bypass the session caps.
	quicMu        sync.Mutex
	quicConns     int
	quicConnsByIP map[string]int
	quicValidator *quicSourceValidator

	// preAuthLogMu bounds pre-authentication log lines so an unauthenticated
	// peer cannot flood/erase the admin log ring with probe attempts.
	preAuthLogMu    sync.Mutex
	preAuthLogTimes []time.Time
}

// logPreAuthf writes a pre-authentication diagnostic at a bounded rate.
func (s *Server) logPreAuthf(format string, args ...any) {
	s.preAuthLogMu.Lock()

	ok := allowSliding(&s.preAuthLogTimes, time.Now(), 20, time.Second)

	s.preAuthLogMu.Unlock()

	if ok {
		s.log.Printf(format, args...)
	}
}

// tryBeginSession atomically reserves a session slot for the given source IP,
// reporting false (and a human-readable reason) when either the global or the
// per-IP limit is already reached.
func (s *Server) tryBeginSession(remoteIP string) (bool, string) {
	cfg := s.snapshot().Server

	s.ipMu.Lock()
	defer s.ipMu.Unlock()

	if n := s.sessionsByIP[remoteIP]; n >= cfg.EffectiveMaxSessionsPerIP() {
		return false, fmt.Sprintf("maximum %d concurrent sessions per IP", cfg.EffectiveMaxSessionsPerIP())
	}

	for {
		n := s.sessionCount.Load()

		if n >= int64(cfg.EffectiveMaxSessions()) {
			return false, fmt.Sprintf("maximum %d concurrent sessions", cfg.EffectiveMaxSessions())
		}

		if s.sessionCount.CompareAndSwap(n, n+1) {
			break
		}
	}

	s.sessionsByIP[remoteIP]++

	return true, ""
}

// releaseSession releases a session slot reserved by tryBeginSession.
func (s *Server) releaseSession(remoteIP string) {
	s.sessionCount.Add(-1)

	s.ipMu.Lock()

	if n := s.sessionsByIP[remoteIP]; n <= 1 {
		delete(s.sessionsByIP, remoteIP)
	} else {
		s.sessionsByIP[remoteIP] = n - 1
	}

	s.ipMu.Unlock()
}

// connCtxKey carries the QUIC connection in the request context (installed
// via h3.ConnContext in Start) so the handler can drop the whole connection
// without sending any HTTP response.
var connCtxKey struct{}

// dropRequest ends a request without sending any HTTP response: it closes
// the peer's QUIC connection with an empty application error, which to the
// peer is indistinguishable from an ordinary network failure. Closing the
// connection also makes the http3 server's post-handler flush fail, so the
// server's default empty-200 reply is never delivered. It is the
// pre-authentication filter of the endpoint: a request without the required
// pre-authentication data (a real path) must not reveal its existence with a
// 404/400 reply, or an attacker could enumerate paths and confirm a join
// token (404 = wrong token, upgrade = right one).
func (s *Server) dropRequest(r *http.Request) {
	conn, _ := r.Context().Value(connCtxKey).(*quic.Conn)

	if conn == nil {
		// No connection handle (degraded setup): return without replying.
		// The http3 server then writes its default empty 200, which leaks no
		// path oracle because every path gets the same reply.
		return
	}

	_ = conn.CloseWithError(quic.ApplicationErrorCode(0), "")
}

// New validates options and builds a Server (without listening yet).
func New(opts Options) (*Server, error) {
	if opts.Cfg == nil {
		return nil, errors.New("server: Cfg is required")
	}

	// Log output goes to the raw destination (stderr by default) AND the
	// in-memory ring the web UI serves at /api/logs.
	var (
		dest   io.Writer
		prefix string
		flags  int
	)

	if opts.Logger != nil {
		// Plain line sink - see the Options.Logger contract.
		dest, prefix, flags = logWriter{lg: opts.Logger}, "", 0
	} else {
		dest, prefix, flags = os.Stderr, "[umbralink-server] ", log.LstdFlags
	}

	s := &Server{
		opts:          opts,
		state:         state{cfg: opts.Cfg, live: make(map[string]*session), announced: make(map[string][]protocol.Service)},
		wtSessions:    make(map[*webtransport.Session]*session),
		udpSockets:    make(map[string]*udpEntry),
		sessionsByIP:  make(map[string]int),
		quicConnsByIP: make(map[string]int),
		quicValidator: &quicSourceValidator{},
		pairings:      newPairingLimiter(),
		closeCh:       make(chan struct{}),
	}

	s.wrapLogWithRing(dest, prefix, flags)

	s.initHTTPAPI()

	// Build the TLS stack eagerly so Fingerprint()/Leaf() are valid right
	// after New (used by the startup banner and client pairing flows).
	tlsCfg, leaf, err := s.buildTLS(opts.Cfg)

	if err != nil {
		return nil, err
	}

	s.tlsCfg = tlsCfg
	s.leaf = leaf

	// Join requests persist next to the configuration file. Without a config
	// file the store is in-memory only.
	joinPath := ""

	if opts.ConfigPath != "" {
		joinPath = filepath.Join(filepath.Dir(opts.ConfigPath), JoinRequestFileName)
	}

	s.joinStore = newJoinStoreWith(joinPath, s.log, s.opts.Cfg.Server.EffectiveJoinRequestExpiry())

	reqPath := ""

	if opts.ConfigPath != "" {
		reqPath = filepath.Join(filepath.Dir(opts.ConfigPath), ServiceRequestFileName)
	}

	s.serviceRequests = newServiceRequestStore(reqPath, s.log)

	return s, nil
}

// URL returns the WebTransport URL clients should dial.
func (s *Server) URL() string {
	return "https://" + displayHost(s.snapshot().Server.EffectiveListen()) + protocol.DefaultPath
}

// JoinEndpoint returns the URL unregistered clients dial to request a join
// (https://<host>:<port>/<default path>/<token>), or "" when the server uses
// the default path for joins (back-compat mode, where the join endpoint is
// the same as the main URL). Listeners bound to 0.0.0.0 render as
// "<server-host-or-ip>" so the value can be shared with the client.
func (s *Server) JoinEndpoint() string {
	cfg := s.snapshot()

	if cfg.Server.JoinPath == "" {
		return ""
	}

	host, port, err := net.SplitHostPort(cfg.Server.EffectiveListen())

	if err == nil && host == "0.0.0.0" {
		host = "<server-host-or-ip>"
	}

	return "https://" + net.JoinHostPort(host, port) + cfg.Server.EffectiveJoinPath()
}

// Fingerprint returns the SHA-256 fingerprint of the server's leaf certificate
// (valid after New). Clients can pin this value.
func (s *Server) Fingerprint() string {
	s.leafMu.RLock()

	defer s.leafMu.RUnlock()

	if s.leaf == nil {
		return ""
	}

	return security.CertFingerprint(s.leaf)
}

// Leaf returns the active leaf certificate (valid after New; for ACME the
// leaf is set once the certificate is issued, during Start). Useful for
// building a client CA pool in tests or pairing flows.
func (s *Server) Leaf() *x509.Certificate {
	s.leafMu.RLock()

	defer s.leafMu.RUnlock()

	return s.leaf
}

// ACMEDomain returns the ACME domain being managed by the server, or "" when
// the server does not use in-process Let's Encrypt.
func (s *Server) ACMEDomain() string {
	if s.acme == nil {
		return ""
	}

	return s.acme.domain
}

// displayHost renders a listen address as a dialable host:port.
func displayHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)

	if err != nil {
		return addr
	}

	if host == "" {
		host = "127.0.0.1"
	}

	return net.JoinHostPort(host, port)
}

// Start builds the TLS/QUIC/HTTP3 stack and serves until ctx is cancelled or
// a fatal error occurs. It blocks.
func (s *Server) Start(ctx context.Context) error {
	cfg := s.snapshot()

	s.warnLegacyKeyTimestamps(cfg)

	// The web UI comes up before certificate issuance: it is the
	// administrative interface for exactly the state where the rest of the
	// server cannot start yet (e.g. ACME issuance failing and retrying), and
	// its Logs tab shows those retry lines as they happen.
	s.startWebUI()

	if s.httpAPI != nil {
		s.startHTTPAPI()
	}

	if acme := s.acme; acme != nil {
		s.log.Printf("issuing Let's Encrypt certificate for %s (ACME HTTP-01 on port %d)...",
			acme.domain, cfg.Server.TLS.EffectiveAcmeHTTPPort())

		if err := acme.ensureIssued(ctx, s.log); err != nil {
			acme.stop()
			s.Close()
			return err
		}

		leaf, err := acme.leaf(ctx)

		if err != nil {
			acme.stop()
			s.Close()
			return fmt.Errorf("acme: loading issued certificate: %w", err)
		}

		s.leafMu.Lock()

		s.leaf = leaf

		s.leafMu.Unlock()

		s.log.Printf("Let's Encrypt certificate for %s: valid until %s, fingerprint=%s",
			acme.domain, leaf.NotAfter.Format(time.RFC3339), s.Fingerprint())
	}

	mux := http.NewServeMux()

	s.h3 = &http3.Server{
		Addr:           cfg.Server.EffectiveListen(),
		TLSConfig:      http3.ConfigureTLSConfig(s.tlsCfg),
		MaxHeaderBytes: 16 << 10,
		QUICConfig: &quic.Config{
			EnableDatagrams:                  true,
			EnableStreamResetPartialDelivery: true,
			// Match the client default: keep alive on idle sessions so
			// backgrounded clients are not dropped after 30s of inactivity.
			// The 20s cadence (instead of 10s) halves the idle radio wake-ups
			// on mobile clients. The 90s idle timeout is the upper bound for
			// detecting a dead path.
			KeepAlivePeriod: 20 * time.Second,
			MaxIdleTimeout:  90 * time.Second,
		},
		Handler: mux,
	}

	// Carry the QUIC connection in the per-request context so the handler
	// can drop a connection without replying (see dropRequest).
	// webtransport-go chains this hook: its ConfigureHTTP3Server (run when
	// the transport is first used) wraps the existing ConnContext instead of
	// replacing it, so the value survives the webtransport setup.
	s.h3.ConnContext = func(ctx context.Context, conn *quic.Conn) context.Context {
		return context.WithValue(ctx, connCtxKey, conn)
	}

	s.wt = &webtransport.Server{
		ApplicationProtocols: []string{protocol.AppProtocol},
		H3:                   s.h3,
		// umbralink clients are native applications that do not send an Origin
		// header. The default same-origin check already accepts a missing Origin.
	}

	// Single catch-all handler so the join path stays correct across config
	// reloads (a static HandleFunc registration would go stale).
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.snapshot()

		// Reserve the session slot before the path check so a saturated
		// server answers the same 503 for every path: checking only after
		// the path comparison turned 503-vs-drop into a join-token oracle.
		remoteIP := ipKey(r.RemoteAddr)

		if ok, reason := s.tryBeginSession(remoteIP); !ok {
			s.log.Printf("refusing new session from %s: %s", remoteIP, reason)

			w.Header().Set("Retry-After", "5")

			http.Error(w, "too many concurrent sessions", http.StatusServiceUnavailable)

			return
		}

		// isJoinPath is true only when a join token is configured and the
		// request is on that secret path. An empty join-path disables join
		// requests entirely. The default path serves registered clients only.
		// The join token is a bearer secret, so compare it in constant time.
		isJoinPath := cfg.Server.JoinPath != "" &&
			subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte(cfg.Server.EffectiveJoinPath())) == 1

		// Pre-authentication filter: only the default path (registered
		// clients) and the secret join path (unregistered clients) are
		// served. Every other request is dropped without a reply - a 404
		// would let an attacker enumerate paths and confirm a join token
		// (404 = wrong token, upgrade = right one). The drop closes the
		// QUIC connection, so unknown paths are indistinguishable from
		// each other and from a network failure.
		if r.URL.Path != protocol.DefaultPath && !isJoinPath {
			s.releaseSession(remoteIP)

			// The path is attacker-controlled. Sanitize it for the log ring.
			s.logPreAuthf("dropping request for unknown path %q from %s (no reply)", sanitizeLog(r.URL.Path, 128), remoteIP)

			s.dropRequest(r)

			return
		}

		// Bound the WebTransport upgrade itself: a client that advertises a
		// tiny stream receive window can stall the HTTP/3 response headers
		// inside Upgrade, pinning the session slot without ever reaching
		// handleSession. Closing the QUIC connection on timeout makes Upgrade
		// return so the slot is released.
		upgradeDone := make(chan struct{})
		upgradeTimer := time.AfterFunc(cfg.Server.EffectiveAuthTimeout(), func() {
			select {
			case <-upgradeDone:
				return
			default:
			}

			s.dropRequest(r)
		})

		wtsess, err := s.wt.Upgrade(w, r)

		close(upgradeDone)
		upgradeTimer.Stop()

		if err != nil {
			s.releaseSession(remoteIP)
			s.logPreAuthf("upgrade failed: %s", sanitizeLog(err.Error(), 256))

			// A plain HTTP/3 request (curl, a scanner) on a real path:
			// drop the connection instead of replying 400, so a real path
			// stays indistinguishable from an unknown one.
			s.dropRequest(r)

			return
		}

		go s.handleSession(wtsess, isJoinPath, remoteIP)
	})

	if s.opts.ConfigPath != "" {
		w, err := config.NewFileWatcher(s.opts.ConfigPath, s.reload, s.log)

		if err != nil {
			s.log.Printf("config watching disabled: %v", err)
		} else {
			s.watcher = w
		}
	}

	go func() {
		select {
		case <-ctx.Done():
			s.log.Printf("shutting down: %v", ctx.Err())
			s.Close()
		case <-s.closeCh:
		}
	}()

	go s.serviceProbeLoop()

	s.log.Printf("listening on %s (TLS 1.3 / QUIC, WebTransport), server name %q", s.URL(), cfg.Server.EffectiveName())

	// Note: the join endpoint is a bearer secret. It is printed by the CLI
	// startup banner (cmd/umbralink/server.go), but deliberately NOT logged
	// here: the log ring is served by the web UI at /api/logs.
	if s.acme == nil && (cfg.Server.TLS.Cert == "" || cfg.Server.TLS.Key == "" || cfg.Server.TLS.SelfSigned) {
		s.log.Printf("using generated self-signed certificate; fingerprint=%s", s.Fingerprint())
	}

	if err := s.serveQUIC(); err != nil {
		s.Close()
		return err
	}

	return nil
}

// maxNewQUICConnsPerSecond is the global threshold above which new incoming
// connections are required to pass QUIC address validation (Retry). Normal
// clients under the threshold pay no extra roundtrip. A flood triggers Retry
// so spoofed source addresses cannot occupy handshake state.
const maxNewQUICConnsPerSecond = 200

type quicSourceValidator struct {
	mu    sync.Mutex
	times []time.Time
}

// verify is called by quic.Transport.VerifySourceAddress. Returning true
// requires the peer to prove address ownership via a Retry token.
func (v *quicSourceValidator) verify(_ net.Addr) bool {
	now := time.Now()
	cutoff := now.Add(-time.Second)

	v.mu.Lock()

	defer v.mu.Unlock()

	kept := v.times[:0]

	for _, ts := range v.times {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}

	if len(kept) >= maxNewQUICConnsPerSecond {
		v.times = kept

		return true
	}

	v.times = append(kept, now)

	return false
}

func (s *Server) tryBeginQUICConn(ip string) bool {
	cfg := s.snapshot().Server
	maxGlobal := cfg.EffectiveMaxSessions() * 2
	maxPerIP := cfg.EffectiveMaxSessionsPerIP() * 2

	s.quicMu.Lock()

	defer s.quicMu.Unlock()

	if s.quicConns >= maxGlobal || s.quicConnsByIP[ip] >= maxPerIP {
		return false
	}

	s.quicConns++
	s.quicConnsByIP[ip]++

	return true
}

func (s *Server) releaseQUICConn(ip string) {
	s.quicMu.Lock()

	defer s.quicMu.Unlock()

	if s.quicConns > 0 {
		s.quicConns--
	}

	if n := s.quicConnsByIP[ip]; n <= 1 {
		delete(s.quicConnsByIP, ip)
	} else {
		s.quicConnsByIP[ip] = n - 1
	}
}

// quicConnContext enforces a global and per-source-IP cap at the QUIC layer,
// before any HTTP/3 request exists, and releases the slot when the connection
// context closes (connection closed or handshake failed).
func (s *Server) quicConnContext(ctx context.Context, info *quic.ClientInfo) (context.Context, error) {
	if info == nil || info.RemoteAddr == nil {
		return nil, errors.New("missing remote address")
	}

	ip := ipKey(info.RemoteAddr.String())

	if !s.tryBeginQUICConn(ip) {
		return nil, errors.New("too many concurrent QUIC connections")
	}

	context.AfterFunc(ctx, func() { s.releaseQUICConn(ip) })

	return ctx, nil
}

// serveQUIC runs the QUIC/HTTP3/WebTransport server using our own quic.Transport
// so connection-level limits and address validation are enforced.
func (s *Server) serveQUIC() error {
	udpAddr, err := net.ResolveUDPAddr("udp", s.h3.Addr)

	if err != nil {
		return err
	}

	udpConn, err := net.ListenUDP("udp", udpAddr)

	if err != nil {
		return err
	}

	defer udpConn.Close()

	tr := &quic.Transport{
		Conn:                udpConn,
		VerifySourceAddress: s.quicValidator.verify,
		ConnContext:         s.quicConnContext,
	}

	defer tr.Close()

	ln, err := tr.ListenEarly(s.h3.TLSConfig, s.h3.QUICConfig.Clone())

	if err != nil {
		return err
	}

	defer ln.Close()

	serveCtx, cancel := context.WithCancel(context.Background())

	defer cancel()

	go func() {
		select {
		case <-s.closeCh:
			cancel()
		case <-serveCtx.Done():
		}
	}()

	for {
		qconn, err := ln.Accept(serveCtx)

		if err != nil {
			if serveCtx.Err() != nil {
				return nil
			}

			return err
		}

		go func() {
			if err := s.wt.ServeQUICConn(qconn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				s.log.Printf("serve QUIC connection from %s: %s", qconn.RemoteAddr(), sanitizeLog(err.Error(), 256))
			}
		}()
	}
}

// Close shuts the server down and closes all client sessions.
func (s *Server) Close() {
	// Close is called by the owner and, on context cancellation, by the
	// shutdown watcher. Concurrent calls (a test's cleanup racing the
	// watcher) must not double-close the channel or run the teardown twice.
	s.closeOnce.Do(s.close)
}

// close performs the actual shutdown exactly once (see Close).
func (s *Server) close() {
	close(s.closeCh)

	// Cancel any pending coalesced topology broadcast.
	s.bcMu.Lock()

	if s.bcTimer != nil {
		s.bcTimer.Stop()
		s.bcTimer = nil
	}

	s.bcMu.Unlock()

	if s.watcher != nil {
		s.watcher.Stop()
	}

	if s.joinStore != nil {
		s.joinStore.Close() // flush any debounced pending join requests
	}

	if s.serviceRequests != nil {
		s.serviceRequests.Close() // flush pending service configuration requests
	}

	if s.httpAPI != nil {
		s.httpAPI.Close()
	}

	if s.webui != nil {
		// Bound the graceful shutdown: an open admin page or a stuck
		// in-flight request must not hold the server teardown forever.
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)

		_ = s.webui.srv.Shutdown(shutCtx)

		cancel()
		// Keep s.webui reachable: an in-flight request may still pass
		// through webUIAuth while Shutdown is timing out, and clearing the
		// pointer would race with its limiter access.
	}

	if s.wt != nil {
		_ = s.wt.Close()
	}

	if s.acme != nil {
		s.acme.stop() // idempotent. Also stopped on the Start error path
	}

	s.state.mu.Lock()

	sessions := make([]*session, 0, len(s.state.live))

	for _, sess := range s.state.live {
		sessions = append(sessions, sess)
	}

	s.state.live = make(map[string]*session)

	s.state.mu.Unlock()

	for _, sess := range sessions {
		sess.close()
	}

	s.udpMu.Lock()

	for k, entry := range s.udpSockets {
		_ = entry.uc.Close()
		delete(s.udpSockets, k)
	}

	s.udpMu.Unlock()
}

func (s *Server) buildTLS(cfg *config.File) (*tls.Config, *x509.Certificate, error) {
	if cfg.Server.TLS.AcmeDomain != "" {
		// In-process Let's Encrypt: the leaf is unknown until Start issues the
		// certificate, so it is filled in there.
		storagePath := "certmagic"

		if s.opts.ConfigPath != "" {
			storagePath = filepath.Join(filepath.Dir(s.opts.ConfigPath), "certmagic")
		} else {
			// No config file path to anchor the assets to: the certificate
			// assets (including the ACME private key) fall back to a
			// directory relative to the working directory. That is a
			// surprising place for a private key (a restart from a
			// different working directory loses it), so say exactly where
			// it goes.
			s.log.Printf("warning: no config file path set. ACME certificate assets (including the private key) will be stored in the CWD-relative directory %q - set the config file path so they live in a stable, known location", storagePath)
		}

		m, tlsCfg := newACMEManager(
			cfg.Server.TLS.AcmeDomain,
			cfg.Server.TLS.AcmeEmail,
			storagePath,
			cfg.Server.TLS.EffectiveAcmeHTTPPort(),
		)

		// Allow only the hybrid post-quantum groups (plus the X25519
		// fallback): the certificate itself is issued by a public CA and stays
		// classical, but the key exchange is post-quantum.
		tlsCfg.CurvePreferences = security.DefaultCurvePreferences

		s.acme = m

		return tlsCfg, nil, nil
	}

	if cfg.Server.TLS.Cert != "" && cfg.Server.TLS.Key != "" && !cfg.Server.TLS.SelfSigned {
		certs, err := security.LoadServerCert(cfg.Server.TLS.Cert, cfg.Server.TLS.Key)

		if err != nil {
			return nil, nil, err
		}

		leaf, err := x509.ParseCertificate(certs[0].Certificate[0])

		if err != nil {
			return nil, nil, err
		}

		return &tls.Config{
			MinVersion:       tls.VersionTLS13,
			Certificates:     certs,
			CurvePreferences: security.DefaultCurvePreferences,
		}, leaf, nil
	}

	cert, leaf, err := security.GenerateSelfSignedCert(
		cfg.Server.EffectiveName(),
		cfg.Server.TLS.DNSNames,
		cfg.Server.TLS.IPAddresses,
		cfg.Server.TLS.EffectiveValidity(),
	)

	if err != nil {
		return nil, nil, err
	}

	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		Certificates:     []tls.Certificate{cert},
		CurvePreferences: security.DefaultCurvePreferences,
	}, leaf, nil
}

// warnLegacyKeyTimestamps warns about registered clients whose entry carries
// no server-recorded key creation time. Config validation rejects such
// entries, but New can be called with an unvalidated config in tests or by an
// embedder. Authentication refuses them (fail closed).
func (s *Server) warnLegacyKeyTimestamps(cfg *config.File) {
	var legacy []string

	for _, c := range cfg.Clients {
		if c.CreatedAt.IsZero() {
			legacy = append(legacy, c.Name)
		}
	}

	if len(legacy) == 0 {
		return
	}

	s.log.Printf("WARNING: %d registered client(s) have no server-recorded key creation time: %v. They will be refused authentication until re-added (which stamps created-at).", len(legacy), legacy)
}

// reload re-reads the configuration file, validates it, and swaps it in if
// valid. Clients removed from the new config are disconnected.
func (s *Server) reload() {
	// Serialize the read + validate + swap with the web UI's config writers
	// (which call reloadLocked while already holding configWriteMu). Without
	// this, a watcher reload that read the old file could swap a stale config
	// after a newer save, reverting a revoked client or regenerated join token.
	configWriteMu.Lock()

	defer configWriteMu.Unlock()

	s.reloadLocked()
}

func (s *Server) reloadLocked() {
	newCfg, err := config.LoadFile(s.opts.ConfigPath)

	if err != nil {
		s.log.Printf("config reload rejected (keeping previous config): %v", err)
		return
	}

	s.state.mu.Lock()

	old := s.state.cfg

	s.state.cfg = newCfg

	if old.Server.EffectiveListen() != newCfg.Server.EffectiveListen() {
		s.log.Printf("WARNING: server.listen changed to %q. The active listener remains %q until restart", newCfg.Server.EffectiveListen(), old.Server.EffectiveListen())
	}

	if !reflect.DeepEqual(old.Server.TLS, newCfg.Server.TLS) {
		s.log.Printf("WARNING: server.tls changed. The active TLS configuration remains in effect until restart")
	}

	serverNameChanged := old.Server.EffectiveName() != newCfg.Server.EffectiveName()

	var evicted []*session

	evictReason := "removed from config"

	for name, sess := range s.state.live {
		newClient := newCfg.ClientByName(name)

		revoked := serverNameChanged || newClient == nil
		reason := "removed from config"

		if serverNameChanged {
			reason = "server name changed"
		}

		if !revoked {
			if oldClient := old.ClientByName(name); oldClient != nil {
				if oldClient.PublicKey != newClient.PublicKey || !oldClient.CreatedAt.Equal(newClient.CreatedAt) {
					revoked = true
					reason = "key changed in config"
				}
			}

			if !revoked && clientKeyExpired(newClient, time.Now(), newCfg.Server.EffectiveKeyExpiry()) {
				revoked = true
				reason = "key expired"
			}
		}

		if revoked {
			if evictReason == "" {
				evictReason = reason
			}

			sess.close()

			evicted = append(evicted, sess)

			delete(s.state.live, name)
			delete(s.state.announced, name)
		}
	}

	s.state.mu.Unlock()

	if s.joinStore != nil {
		s.joinStore.SetExpiry(newCfg.Server.EffectiveJoinRequestExpiry())
	}

	if len(evicted) > 0 {
		names := make([]string, 0, len(evicted))

		for _, sess := range evicted {
			names = append(names, sess.name)
		}

		s.log.Printf("disconnected clients (%s): %v", evictReason, names)
	}

	s.log.Printf("config reloaded: %d clients, %d services (was %d/%d)",
		len(newCfg.Clients), len(newCfg.Services), len(old.Clients), len(old.Services))

	s.warnLegacyKeyTimestamps(newCfg)

	if s.serviceRequests != nil {
		s.serviceRequests.RemoveSatisfied(newCfg)
	}

	s.broadcastTopology()
	s.broadcastServiceConfigStatus()
}

// handleSession runs the full umbralink protocol for one WebTransport session.
func (s *Server) handleSession(wtsess *webtransport.Session, isJoinPath bool, remoteIP string) {
	// Hold the global/per-IP session slot until the WebTransport session
	// actually ends, not merely until this handler returns: the error and
	// pending-approval paths keep the session alive for a short grace period
	// to deliver the final control message, and must remain counted.
	var releaseOnce sync.Once

	release := func() {
		releaseOnce.Do(func() { s.releaseSession(remoteIP) })
	}

	context.AfterFunc(wtsess.Context(), release)

	ctx := wtsess.Context()

	remote := wtsess.RemoteAddr().String()

	// The first stream a client opens is the control stream. It must arrive
	// promptly, so bound the wait with the auth timeout: a connection that
	// upgrades the session but never opens the control stream must not hold a
	// session slot (and its goroutines) indefinitely.
	acceptCtx, cancelAccept := context.WithTimeout(ctx, s.snapshot().Server.EffectiveAuthTimeout())

	ctrl, err := wtsess.AcceptStream(acceptCtx)

	cancelAccept()
	if err != nil {
		if ctx.Err() == nil {
			s.logPreAuthf("accept control stream from %s: %s", remote, sanitizeLog(err.Error(), 256))
		}

		// The session upgraded but never opened a control stream. Nothing was
		// sent to the peer, so close immediately instead of waiting through a
		// second grace period.
		_ = wtsess.CloseWithError(webtransport.SessionErrorCode(0), "session closed")

		release()

		return
	}

	sess := newSession(wtsess, ctrl, s.log)

	// The transport key exchange is expected to be hybrid post-quantum (see
	// security.DefaultCurvePreferences). Log a loud warning if it is not, so
	// an operator can spot a peer that somehow negotiated a classical group.
	if curve := wtsess.SessionState().ConnectionState.TLS.CurveID; curve != 0 && !security.IsHybridCurve(curve) {
		s.log.Printf("WARNING: session from %s negotiated non-hybrid key exchange group %s", remote, curve)
	}

	// Bind the authentication signature to this exact TLS connection so a
	// malicious server cannot relay a client's signature to another server.
	channelBinding, err := security.AuthChannelBinding(wtsess.SessionState().ConnectionState.TLS)

	if err != nil {
		s.log.Printf("auth channel binding failed for %s: %v", remote, err)
		sess.close()

		release()

		return
	}

	// Background loops for data streams and datagrams sent by the client.
	go s.acceptClientStreams(wtsess, ctx, sess)

	go s.acceptClientDatagrams(wtsess, ctx)

	auth, pending, err := s.handshake(sess, remote, isJoinPath, channelBinding)

	if err != nil {
		if errors.Is(err, errSilentAuthDrop) {
			// Pre-authentication drop: the requester is not authenticated
			// and carries no pre-authentication data, so no protocol reply
			// is sent - even an error would let an attacker confirm the
			// endpoint and probe client names.
			s.logPreAuthf("dropping unauthenticated session from %s (no reply)", remote)

			sess.close()

			return
		}

		// The error text embeds the client's claimed name, which is
		// attacker-controlled. Sanitize it for the log ring.
		sess.logRateLimited("auth failed for %s: %s", remote, sanitizeLog(err.Error(), 512))
		// Arm the teardown before sending so a stalled write cannot hold the
		// session (and its session slot) forever.
		s.teardownAfter(wtsess, remote, s.snapshot().Server.EffectiveAuthTimeout(), sess.close)

		sess.sendErr("authentication failed: " + sanitizeLog(err.Error(), 512))

		// End the control stream (FIN) so the client reads the error. A
		// session close capsule would reset the stream and hide the message.
		sess.finishControl()

		return
	}
	if pending != nil {
		sess.log.Printf("join request recorded for %q from %s (key-id %s)", pending.Name, remote, pending.ShortID())

		// A healthy client closes the session itself once it has handled the
		// result. Tear it down ourselves if it does not (see teardownAfter).
		// Armed before the send so a failed send cannot leave the session
		// held open either.
		s.teardownAfter(wtsess, remote, s.snapshot().Server.EffectiveAuthTimeout(), sess.close)

		if err := sess.sendJSON(protocol.TypeAuthResult, &protocol.AuthResult{
			OK:               false,
			Error:            "awaiting admin approval",
			AwaitingApproval: true,
			Fingerprint:      pending.Fingerprint,
		}); err != nil {
			return
		}

		// End the control stream with a FIN so the client reliably reads the
		// result. Deliberately no session close capsule: it would reset the
		// client's streams and the result would never be delivered.
		sess.finishControl()

		return
	}

	sess.name = auth.client.Name
	sess.log = s.log

	sess.log.Printf("client %q authenticated (%s)", sess.name, remote)

	// The outer transport must also use a hybrid post-quantum key exchange.
	// The client enforces the same check. Rejecting here too keeps a legacy
	// or downgraded client from establishing a classical-only session.
	if curve := wtsess.SessionState().ConnectionState.TLS.CurveID; !security.IsHybridCurve(curve) {
		sess.log.Printf("refusing session for %q: non-hybrid key exchange group %s", sess.name, curve)
		sess.sendErr("a hybrid post-quantum key exchange group is required")
		sess.finishControl()
		s.teardownAfter(wtsess, remote, s.snapshot().Server.EffectiveAuthTimeout(), sess.close)

		return
	}

	if !s.register(sess, auth.client) {
		sess.log.Printf("client %q no longer matches the active configuration. Refusing session", sess.name)
		sess.close()

		return
	}

	defer s.unregister(sess)
	defer sess.stopExpiryTimer()

	s.armSessionExpiry(sess)

	if err := sess.sendJSON(protocol.TypeAuthResult, &protocol.AuthResult{
		OK:         true,
		ClientIP:   auth.client.LocalIP,
		ServerName: s.snapshot().Server.EffectiveName(),
	}); err != nil {
		return
	}

	// Push the topology (the server's own services are part of it), then
	// replay the last known reachability so the new session's UI does not
	// stay on "unknown" until the next change/refresh, then let other clients
	// know this peer is online.
	s.sendTopologyTo(sess)
	s.sendServiceStatusSnapshot(sess)

	s.broadcastTopology()

	s.controlLoop(sess)

	sess.close()
}

// teardownAfter closes the WebTransport session once grace has elapsed - but
// only if the session is still alive when the timer fires. It is the
// fallback for sessions the server must not close itself immediately: the
// final control message (error or join result) was already written and the
// control stream FINed, so a healthy client closes the session on its own
// well within the grace window. Without this teardown a peer that keeps its
// QUIC connection alive (the client keep-alive pings reset the idle
// timeout) would hold the session - its goroutines and up to
// maxStreamsPerSession open streams - forever. And because the session slot
// has already been released, the global and per-source-IP session caps no
// longer count it, so one address could accumulate unbounded live sessions.
// The check on the session context makes firing on an already-ended session a
// no-op, and closeSession is idempotent, so a racing legitimate close is safe.
func (s *Server) teardownAfter(wtsess *webtransport.Session, remote string, grace time.Duration, closeSession func()) {
	time.AfterFunc(grace, func() {
		if wtsess.Context().Err() != nil {
			return
		}

		s.log.Printf("closing unresponsive session from %s (no close within %s)", remote, grace)

		closeSession()
	})
}

// clientKeyExpired reports whether a configured client's server-recorded
// registration time is older than expiry. Legacy entries without a
// server-recorded timestamp are handled by verifyAuth's signed-claim fallback.
func clientKeyExpired(c *config.ClientConfig, now time.Time, expiry time.Duration) bool {
	if c == nil || c.CreatedAt.IsZero() {
		return false
	}

	return now.Sub(c.CreatedAt) > expiry
}

// register marks the session as the live session for its client, replacing
// any previous session (which tears itself down through its own cleanup path).
// It re-validates the client against the current config under the state lock:
// a config reload that revoked or replaced the client while the handshake was
// in flight must not let the session register afterwards.
func (s *Server) register(sess *session, authClient *config.ClientConfig) bool {
	var old *session

	s.state.mu.Lock()

	cur := s.state.cfg.ClientByName(sess.name)

	if cur == nil || authClient == nil ||
		cur.PublicKey != authClient.PublicKey ||
		!cur.CreatedAt.Equal(authClient.CreatedAt) ||
		clientKeyExpired(cur, time.Now(), s.state.cfg.Server.EffectiveKeyExpiry()) {
		s.state.mu.Unlock()

		return false
	}

	if prev, ok := s.state.live[sess.name]; ok {
		old = prev
		delete(s.state.live, sess.name)
	}

	s.state.live[sess.name] = sess
	delete(s.state.announced, sess.name)

	s.state.mu.Unlock()

	if old != nil {
		s.log.Printf("client %q re-authenticated. Closing previous session", sess.name)

		old.close()
	}

	s.wtSessionsMu.Lock()

	s.wtSessions[sess.wt] = sess

	s.wtSessionsMu.Unlock()

	return true
}

// armSessionExpiry schedules session teardown at the configured key expiry.
// The timer re-checks the live config when it fires (a reload may have
// extended the expiry or the client may already be gone).
func (s *Server) armSessionExpiry(sess *session) {
	cfg := s.snapshot()
	cur := cfg.ClientByName(sess.name)

	sess.expiryMu.Lock()

	if sess.expiryTimer != nil {
		sess.expiryTimer.Stop()
		sess.expiryTimer = nil
	}

	if cur == nil || cur.CreatedAt.IsZero() {
		sess.expiryMu.Unlock()

		return
	}

	until := time.Until(cur.CreatedAt.Add(cfg.Server.EffectiveKeyExpiry()))

	if until <= 0 {
		sess.expiryMu.Unlock()
		sess.close()

		return
	}

	sess.expiryTimer = time.AfterFunc(until, func() {
		if s.sessionKeyInvalid(sess.name) {
			sess.log.Printf("closing session for %q: key expired", sess.name)
			sess.close()

			return
		}

		s.armSessionExpiry(sess)
	})
	sess.expiryMu.Unlock()
}

// sessionKeyInvalid reports whether the authenticated session's client was
// removed from the active config or its key has expired. Used by controlLoop
// so a long-lived session cannot outlive the key-expiry policy indefinitely.
func (s *Server) sessionKeyInvalid(name string) bool {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	cur := s.state.cfg.ClientByName(name)

	if cur == nil {
		return true
	}

	return clientKeyExpired(cur, time.Now(), s.state.cfg.Server.EffectiveKeyExpiry())
}

// unregister removes the session if it is still the live one.
func (s *Server) unregister(sess *session) {
	s.state.mu.Lock()

	if s.state.live[sess.name] == sess {
		delete(s.state.live, sess.name)
		delete(s.state.announced, sess.name)
	} else if s.state.live[sess.name] == nil {
		delete(s.state.announced, sess.name)
	}

	s.state.mu.Unlock()

	s.wtSessionsMu.Lock()

	delete(s.wtSessions, sess.wt)

	s.wtSessionsMu.Unlock()

	// Close and drop the cached UDP relay sockets this client was holding:
	// they are dials to the server's own local UDP services, one per
	// (service, client), and would otherwise stay open - each with its
	// read-loop goroutine and file descriptor - until the server itself
	// shuts down. The socket key ends in "/<client name>".
	s.udpMu.Lock()

	suffix := "/" + sess.name

	for k, entry := range s.udpSockets {
		if strings.HasSuffix(k, suffix) {
			_ = entry.uc.Close()
			delete(s.udpSockets, k)
		}
	}

	s.udpMu.Unlock()

	s.log.Printf("client %q disconnected", sess.name)

	s.broadcastTopology()
}

// liveSession returns the live session for a client name.
func (s *Server) liveSession(name string) *session {
	s.state.mu.RLock()

	defer s.state.mu.RUnlock()

	return s.state.live[name]
}

// setAnnounced records the client's announced services and re-broadcasts.
// The fleet icon budget check and the update happen under one lock so
// concurrent announcers cannot race past the budget.
func (s *Server) setAnnounced(sess *session, services []protocol.Service) bool {
	s.state.mu.Lock()

	if s.state.live[sess.name] != sess {
		s.state.mu.Unlock()
		return false
	}

	if !fitsFleetIconBudgetLocked(s.state.announced, sess.name, services, maxFleetIconBytes) {
		s.state.mu.Unlock()
		return false
	}

	s.state.announced[sess.name] = services

	s.state.mu.Unlock()

	s.log.Printf("client %q announced %d service(s)", sess.name, len(services))

	s.requestTopologyBroadcast()

	return true
}

// topologyBroadcastMinInterval is the minimum spacing between topology
// broadcasts triggered by service announces.
const topologyBroadcastMinInterval = 200 * time.Millisecond

// requestTopologyBroadcast schedules a topology broadcast, coalescing rapid
// changes into at most one broadcast per topologyBroadcastMinInterval. The
// broadcast always reads the latest announced state, so no change is lost.
func (s *Server) requestTopologyBroadcast() {
	s.bcMu.Lock()

	defer s.bcMu.Unlock()

	if s.bcTimer != nil {
		return // a broadcast is already scheduled and will pick up this change
	}

	s.bcTimer = time.AfterFunc(topologyBroadcastMinInterval, func() {
		s.bcMu.Lock()

		s.bcTimer = nil

		s.bcMu.Unlock()

		s.broadcastTopology()
	})
}

// sendTopologyTo pushes the (forClient-filtered) topology to one session.
func (s *Server) sendTopologyTo(sess *session) {
	top := s.buildTopology(sess.name)

	if err := sess.sendJSON(protocol.TypeTopology, &top); err != nil {
		// Service icons are decorative. If they pushed the topology past the
		// control-frame limit, resend it without them rather than silently
		// leaving every client with a stale topology.
		if errors.Is(err, protocol.ErrPayloadTooBig) {
			top = stripServiceIcons(top)

			if retryErr := sess.sendJSON(protocol.TypeTopology, &top); retryErr == nil {
				s.log.Printf("topology for %s exceeded the %d-byte frame limit. Sent without service icons",
					sess.name, protocol.MaxPayload)

				return
			}
		}

		s.log.Printf("send topology to %s: %v", sess.name, err)
	}
}

// stripServiceIcons returns top with every service icon cleared.
func stripServiceIcons(top protocol.Topology) protocol.Topology {
	for i := range top.Peers {
		for j := range top.Peers[i].Services {
			top.Peers[i].Services[j].Icon = ""
		}
	}

	return top
}

// topologyGroup is one distinct topology content and the live sessions that
// receive it within a single broadcast.
type topologyGroup struct {
	top      protocol.Topology
	sessions []*session
}

// topologyContentKey computes an exact content key for a topology: two
// topologies with the same key carry identical content. Between recipients the
// only things that vary are the online flags (identical for all live
// recipients) and which services a recipient may see - the service content
// itself, including the large icon payloads, is shared. So the visible peers,
// service names and online flags digest the content without ever touching the
// icon bytes.
func topologyContentKey(top protocol.Topology) string {
	var b strings.Builder

	for i, p := range top.Peers {
		if i > 0 {
			b.WriteByte(0)
		}

		b.WriteString(p.ID)
		b.WriteByte('|')

		if p.Online {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}

		for _, svc := range p.Services {
			b.WriteByte('|')
			b.WriteString(svc.Name)
		}
	}

	return b.String()
}

// broadcastTopology pushes updated topologies to all live sessions. The
// content a recipient sees usually differs from another recipient's only in
// the access-filtered service set, so recipients whose topologies end up
// identical are marshaled once and sent the same bytes: with icon-heavy
// announcements marshaling (up to the 4 MiB frame limit per recipient) is the
// dominant cost of a broadcast, and in the common case (open access, peers
// online) every recipient gets the very same topology.
func (s *Server) broadcastTopology() {
	s.broadcastMu.Lock()
	defer s.broadcastMu.Unlock()

	groups := make(map[string]*topologyGroup)

	order := make([]string, 0)

	// Build every recipient's topology from one consistent state snapshot so
	// a concurrent announce/reload cannot split recipients with different
	// service content under the same content key.
	s.state.mu.RLock()

	for _, sess := range s.state.live {
		top := s.buildTopologyLocked(sess.name)

		key := topologyContentKey(top)

		g := groups[key]

		if g == nil {
			g = &topologyGroup{top: top}
			groups[key] = g
			order = append(order, key)
		}

		g.sessions = append(g.sessions, sess)
	}

	s.state.mu.RUnlock()

	for _, k := range order {
		g := groups[k]

		data, err := protocol.EncodeJSON(g.top)

		if err != nil {
			// Service icons are decorative. If they pushed the topology
			// past the control-frame limit, resend it without them rather
			// than silently leaving every client with a stale topology.
			if errors.Is(err, protocol.ErrPayloadTooBig) {
				stripped := stripServiceIcons(g.top)

				if data, err = protocol.EncodeJSON(stripped); err == nil {
					s.log.Printf("topology exceeded the %d-byte frame limit. Sent without service icons", protocol.MaxPayload)

					s.sendTopologyData(g.sessions, data)

					continue
				}
			}

			s.log.Printf("encode topology: %v", err)

			continue
		}

		s.sendTopologyData(g.sessions, data)
	}
}

// sendTopologyData sends the same encoded topology to each session
// concurrently so one unresponsive peer cannot delay the others.
func (s *Server) sendTopologyData(sessions []*session, data []byte) {
	var wg sync.WaitGroup

	for _, sess := range sessions {
		wg.Add(1)

		go func(sess *session) {
			defer wg.Done()

			if sendErr := sess.send(protocol.TypeTopology, data); sendErr != nil {
				s.log.Printf("send topology to %s: %v", sess.name, sendErr)
			}
		}(sess)
	}

	wg.Wait()
}

// broadcastJSONTo sends a control message to all sessions except exceptSess.
func (s *Server) broadcastJSONTo(t protocol.Type, v any, exceptSess *session) {
	data, err := protocol.EncodeJSON(v)

	if err != nil {
		return
	}

	s.state.mu.RLock()

	sessions := make([]*session, 0, len(s.state.live))

	for _, sess := range s.state.live {
		if sess != exceptSess {
			sessions = append(sessions, sess)
		}
	}

	s.state.mu.RUnlock()

	var wg sync.WaitGroup

	for _, sess := range sessions {
		wg.Add(1)

		go func(sess *session) {
			defer wg.Done()
			_ = sess.send(t, data)
		}(sess)
	}

	wg.Wait()
}

// lookupWT resolves a WebTransport session to its umbralink session.
func (s *Server) lookupWT(wtsess *webtransport.Session) *session {
	s.wtSessionsMu.RLock()

	defer s.wtSessionsMu.RUnlock()

	return s.wtSessions[wtsess]
}

// maxStreamsPerSession bounds the number of simultaneously open data streams a
// single session may hold. It caps the per-connection memory and relay
// goroutines an individual (authenticated or not) client can force the server
// to allocate.
const maxStreamsPerSession = 256

// acceptClientStreams accepts data streams opened by a client and routes them.
// counter is the owning umbralink session. Its open-stream count is used to
// enforce the per-session cap (streams that exceed it are closed immediately).
func (s *Server) acceptClientStreams(wtsess *webtransport.Session, ctx context.Context, counter *session) {
	for {
		str, err := wtsess.AcceptStream(ctx)

		if err != nil {
			return
		}

		if counter.incStreams() > maxStreamsPerSession {
			counter.decStreams()

			abortStream(str)

			s.log.Printf("closing stream from %s: per-session stream limit (%d) exceeded",
				wtsess.RemoteAddr(), maxStreamsPerSession)

			continue
		}

		go s.routeClientStream(wtsess, str, counter)
	}
}

// routeClientStream routes one TCP data stream from a client to its target.
// counter is the owning umbralink session, whose open-stream count this stream
// is accounted against.
func (s *Server) routeClientStream(wtsess *webtransport.Session, str *webtransport.Stream, counter *session) {
	defer counter.decStreams()

	defer abortStream(str)

	src := s.lookupWT(wtsess)

	if src == nil || src.name == "" {
		return // not authenticated (yet). Drop
	}

	// A peer that opens a stream and never sends a data header must not pin
	// a relay goroutine indefinitely.
	_ = str.SetReadDeadline(time.Now().Add(5 * time.Second))

	hdr, err := protocol.DecodeDataHeader(str)

	_ = str.SetReadDeadline(time.Time{})

	if err != nil {
		return
	}

	// A pairing stream carries the clients' end-to-end key-exchange
	// handshake. It has no service port and is not subject to service access
	// control. It is routed to the target client, which authenticates the
	// sender with its identity key.
	if hdr.Proto == protocol.ProtoPair {
		s.routePairing(src, str, hdr)

		return
	}

	if hdr.Proto != protocol.ProtoTCP {
		return
	}

	allowed, isServer, addr := s.authorizeTarget(src.name, hdr.Target, hdr.Port, "tcp")

	if !allowed {
		// hdr.Target is chosen by the sending client. Sanitize it for the
		// log ring.
		src.log.Printf("denied tcp tunnel %s -> %s:%d (no access or unknown service)", src.name, sanitizeLog(hdr.Target, 128), hdr.Port)
		return
	}

	if isServer {
		// Target is the server itself: dial its local service.
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, fmt.Sprint(hdr.Port)), 5*time.Second)

		if err != nil {
			src.log.Printf("dial local service %s:%d: %v", addr, hdr.Port, err)
			return
		}

		defer conn.Close()

		relay(str, conn)

		return
	}

	dst := s.liveSession(hdr.Target)

	if dst == nil {
		src.log.Printf("tcp tunnel target %s is offline", sanitizeLog(hdr.Target, 128))
		return
	}

	// Count server-opened relay streams against the destination session too:
	// otherwise a client with access to any port of a peer could exhaust the
	// peer's inbound QUIC stream quota and block other clients' tunnels.
	if dst.incStreams() > maxStreamsPerSession {
		dst.decStreams()

		src.log.Printf("denied tcp tunnel %s -> %s: destination stream limit (%d) reached", src.name, sanitizeLog(hdr.Target, 128), maxStreamsPerSession)
		return
	}

	defer dst.decStreams()

	nstr, err := dst.wt.OpenStream()

	if err != nil {
		src.log.Printf("open stream to %s: %v", hdr.Target, err)
		return
	}

	defer abortStream(nstr)

	if err := protocol.EncodeDataHeader(nstr, protocol.ProtoTCP, hdr.Port, hdr.Target, src.name); err != nil {
		return
	}

	relay(str, nstr)
}

// routePairing relays one client-to-client pairing stream. The server does not
// (and cannot) inspect the handshake: it only verifies that the target is a
// live client and applies the pairing rate limits. The stream is accounted as
// a normal data stream by the caller.
func (s *Server) routePairing(src *session, str *webtransport.Stream, hdr protocol.DataHeader) {
	if hdr.Port != 0 {
		src.log.Printf("dropping pairing stream from %s: unexpected port %d", src.name, hdr.Port)

		return
	}

	if hdr.Target == src.name {
		src.log.Printf("dropping pairing stream from %s: target is itself", src.name)

		return
	}

	if hdr.Target == s.snapshot().Server.EffectiveName() {
		src.log.Printf("dropping pairing stream from %s: the server has no client identity", src.name)

		return
	}

	dst := s.liveSession(hdr.Target)

	if dst == nil {
		src.log.Printf("pairing stream target %s is offline", sanitizeLog(hdr.Target, 128))

		return
	}

	if dst.incStreams() > maxStreamsPerSession {
		dst.decStreams()

		src.log.Printf("dropping pairing stream from %s: destination stream limit (%d) reached", src.name, maxStreamsPerSession)

		return
	}

	defer dst.decStreams()

	if !s.pairings.acquire(src.name, time.Now()) {
		src.log.Printf("dropping pairing stream from %s: pairing rate limit reached", src.name)

		return
	}

	defer s.pairings.release(src.name)

	nstr, err := dst.wt.OpenStream()

	if err != nil {
		src.log.Printf("open pairing stream to %s: %v", sanitizeLog(hdr.Target, 128), err)

		return
	}

	defer abortStream(nstr)

	// Re-encode with the authenticated source name: the target must never
	// trust a source name the sender supplied itself.
	if err := protocol.EncodeDataHeader(nstr, protocol.ProtoPair, 0, hdr.Target, src.name); err != nil {
		return
	}

	relay(str, nstr)
}

// acceptClientDatagrams accepts UDP datagrams from a client and routes them.
func (s *Server) acceptClientDatagrams(wtsess *webtransport.Session, ctx context.Context) {
	for {
		b, err := wtsess.ReceiveDatagram(ctx)

		if err != nil {
			return
		}

		s.routeClientDatagram(wtsess, b)
	}
}

// routeClientDatagram routes one UDP datagram from a client to its target.
func (s *Server) routeClientDatagram(wtsess *webtransport.Session, b []byte) {
	src := s.lookupWT(wtsess)

	if src == nil || src.name == "" {
		return
	}

	r := &readerAt{data: b}

	hdr, err := protocol.DecodeDataHeader(r)

	if err != nil || hdr.Proto != protocol.ProtoUDP {
		return
	}

	payload := r.data[r.off:]

	if len(payload) == 0 {
		return
	}

	allowed, isServer, addr := s.authorizeTarget(src.name, hdr.Target, hdr.Port, "udp")

	if !allowed {
		return
	}

	if isServer {
		s.serverUDPWrite(src.name, addr, hdr.Port, payload)
		return
	}

	dst := s.liveSession(hdr.Target)

	if dst == nil {
		return
	}

	out := make([]byte, 0, len(payload)+16)

	ow := &writerAt{buf: &out}

	if err := protocol.EncodeDataHeader(ow, protocol.ProtoUDP, hdr.Port, hdr.Target, src.name); err != nil {
		return
	}

	out = append(out, payload...)

	if err := dst.wt.SendDatagram(out); err != nil {
		src.log.Printf("send datagram to %s: %v", hdr.Target, err)
	}
}

// udpEntry is one cached dial to a local UDP service.
type udpEntry struct {
	uc   *net.UDPConn
	port int
}

// serverUDPWrite forwards a datagram to one of the server's own local UDP
// services. A per-(service, source client) UDP socket is kept so responses
// come back to the right client.
func (s *Server) serverUDPWrite(srcName, addr string, port int, payload []byte) {
	key := fmt.Sprintf("%s:%d/%s", addr, port, srcName)

	s.udpMu.Lock()

	entry, ok := s.udpSockets[key]

	if !ok {
		dst, err := net.ResolveUDPAddr("udp", net.JoinHostPort(addr, fmt.Sprint(port)))

		if err != nil {
			s.udpMu.Unlock()
			return
		}

		uc, err := net.DialUDP("udp", nil, dst)

		if err != nil {
			s.udpMu.Unlock()
			s.log.Printf("dial local udp service %s: %v", key, err)
			return
		}

		entry = &udpEntry{uc: uc, port: port}

		s.udpSockets[key] = entry

		go s.serverUDPReadLoop(key, entry, srcName)
	}

	s.udpMu.Unlock()

	if _, err := entry.uc.Write(payload); err != nil {
		s.log.Printf("write to local udp service %s: %v", key, err)
	}
}

func (s *Server) serverUDPReadLoop(key string, entry *udpEntry, srcName string) {
	buf := make([]byte, 65000)

	for {
		n, _, err := entry.uc.ReadFromUDP(buf)

		if err != nil {
			s.udpMu.Lock()

			if s.udpSockets[key] == entry {
				delete(s.udpSockets, key)
			}

			s.udpMu.Unlock()

			return
		}

		src := s.liveSession(srcName)

		if src == nil {
			continue
		}

		out := make([]byte, 0, n+16)

		ow := &writerAt{buf: &out}

		// Response datagrams are addressed back to the source client. The
		// client resolves them against its own exposed services.
		if err := protocol.EncodeDataHeader(ow, protocol.ProtoUDP, entry.port, srcName, s.snapshot().Server.EffectiveName()); err != nil {
			continue
		}

		out = append(out, buf[:n]...)

		if err := src.wt.SendDatagram(out); err != nil {
			s.log.Printf("send udp response to %s: %v", srcName, err)
		}
	}
}

// readerAt is an io.Reader over a slice with an offset.
type readerAt struct {
	data []byte
	off  int
}

func (r *readerAt) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}

	n := copy(p, r.data[r.off:])

	r.off += n

	return n, nil
}

// writerAt is an io.Writer appending to a slice.
type writerAt struct {
	buf *[]byte
}

func (w *writerAt) Write(p []byte) (int, error) {
	*w.buf = append(*w.buf, p...)

	return len(p), nil
}

// abortStream tears down both directions of a WebTransport stream. Close
// alone only sends FIN on the send side, leaving the receive side open.
func abortStream(str *webtransport.Stream) {
	if str == nil {
		return
	}

	str.CancelRead(0)
	str.CancelWrite(0)
	_ = str.Close()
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
