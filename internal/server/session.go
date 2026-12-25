package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/webtransport-go"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
	"github.com/zeront4e/umbralink/internal/version"
)

// errSilentAuthDrop marks an auth rejection that must end the session
// without any protocol reply (see verifyAuth): the requester is not
// authenticated and carries no pre-authentication data, so replying - even
// with an error - would reveal the endpoint. handleSession closes the
// session directly when it sees this error.
var errSilentAuthDrop = errors.New("silent auth drop")

// sanitizeLog prepares attacker-influenced text for logging. The web UI serves
// the server's recent log lines to the admin, and the ring is line-based with
// no per-line length cap, so a peer that controls this string could otherwise
// plant fake log lines (newlines), erase the admin's visible history (a
// multi-megabyte payload of newlines overwrites the whole ring), or pin large
// amounts of memory. The text is capped at maxBytes and every newline,
// carriage return and other control character is replaced with '?'.
func sanitizeLog(s string, maxBytes int) string {
	if len(s) > maxBytes {
		s = s[:maxBytes]
	}

	if s == "" {
		return ""
	}

	needs := false

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			needs = true
			break
		}
	}

	if !needs {
		return s
	}

	out := make([]byte, len(s))

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			out[i] = '?'
		} else {
			out[i] = c
		}
	}

	return string(out)
}

// session is one authenticated (or in-progress) client connection.
type session struct {
	name string
	wt   *webtransport.Session
	ctrl *webtransport.Stream

	writeMx   sync.Mutex
	closeOnce sync.Once
	closed    chan struct{}

	// openStreams is the number of data streams currently open for this
	// session (accounted atomically by the server's stream accept loop).
	openStreams int64

	// serviceNotifications records that the client advertised the
	// service-notification capability in its Hello. Set during the handshake
	// before the session is published in Server.state.live.
	serviceNotifications bool

	// serviceConfigRequests records that the client advertised the
	// service-config-requests capability in its Hello (it understands
	// TypeServiceConfigStatus).
	serviceConfigRequests bool

	// Per-session control-plane rate limiting. The control loop is the only
	// caller, but the mutex keeps the helpers safe if more loops are added.
	rateMu        sync.Mutex
	announceTimes []time.Time
	notifyTimes   []time.Time
	logTimes      []time.Time

	expiryMu    sync.Mutex
	expiryTimer *time.Timer

	log *log.Logger
}

// stopExpiryTimer cancels the key-expiry timer (on session teardown).
func (s *session) stopExpiryTimer() {
	s.expiryMu.Lock()

	if s.expiryTimer != nil {
		s.expiryTimer.Stop()
		s.expiryTimer = nil
	}

	s.expiryMu.Unlock()
}

// allowSliding records one event in a bounded sliding window, returning false
// when limit events already occurred within window.
func allowSliding(times *[]time.Time, now time.Time, limit int, window time.Duration) bool {
	cutoff := now.Add(-window)
	kept := (*times)[:0]

	for _, ts := range *times {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}

	if len(kept) >= limit {
		*times = kept

		return false
	}

	*times = append(kept, now)

	return true
}

const (
	announceRateLimit  = 10
	announceRateWindow = 10 * time.Second
	notifyRateLimit    = 10
	notifyRateWindow   = time.Minute
)

// allowAnnounce bounds service announcements per session.
func (s *session) allowAnnounce(now time.Time) bool {
	s.rateMu.Lock()

	defer s.rateMu.Unlock()

	return allowSliding(&s.announceTimes, now, announceRateLimit, announceRateWindow)
}

// allowNotify bounds service-notification fan-out per session.
func (s *session) allowNotify(now time.Time) bool {
	s.rateMu.Lock()

	defer s.rateMu.Unlock()

	return allowSliding(&s.notifyTimes, now, notifyRateLimit, notifyRateWindow)
}

// logRateLimited writes peer-triggered diagnostics at a bounded rate so a
// client cannot erase the 1000-line admin log ring by flooding protocol
// errors.
func (s *session) logRateLimited(format string, args ...any) {
	s.rateMu.Lock()

	ok := allowSliding(&s.logTimes, time.Now(), 20, time.Second)

	s.rateMu.Unlock()

	if ok {
		s.log.Printf(format, args...)
	}
}

// incStreams records a newly opened data stream and returns the running count.
func (s *session) incStreams() int64 { return atomic.AddInt64(&s.openStreams, 1) }

// decStreams releases an account of a data stream that has been closed.
func (s *session) decStreams() { atomic.AddInt64(&s.openStreams, -1) }

func newSession(wt *webtransport.Session, ctrl *webtransport.Stream, log *log.Logger) *session {
	return &session{
		wt:     wt,
		ctrl:   ctrl,
		closed: make(chan struct{}),
		log:    log,
	}
}

// Done is closed when the session ends.
func (s *session) Done() <-chan struct{} { return s.closed }

// controlWriteTimeout bounds a control-stream write so a peer that stops
// reading (fills its flow-control window) cannot pin the session or block a
// broadcast indefinitely.
const controlWriteTimeout = 10 * time.Second

// send writes one control message with a bounded write deadline. A failed or
// timed-out write tears the session down.
func (s *session) send(t protocol.Type, data []byte) error {
	s.writeMx.Lock()

	defer s.writeMx.Unlock()

	_ = s.ctrl.SetWriteDeadline(time.Now().Add(controlWriteTimeout))

	err := protocol.Encode(s.ctrl, t, data)

	_ = s.ctrl.SetWriteDeadline(time.Time{})

	if err != nil {
		s.close()
	}

	return err
}

// sendJSON writes one JSON control message.
func (s *session) sendJSON(t protocol.Type, v any) error {
	data, err := protocol.EncodeJSON(v)

	if err != nil {
		return err
	}

	return s.send(t, data)
}

// sendErr sends a protocol error message.
func (s *session) sendErr(msg string) {
	_ = s.send(protocol.TypeErr, []byte(msg))
}

// close tears the session down (idempotent).
func (s *session) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.ctrl.Close()
		_ = s.wt.CloseWithError(webtransport.SessionErrorCode(0), "session closed")
	})
}

// finishControl sends a FIN on the control stream so the last message written
// to it is delivered in full before the session ends. Unlike close it does not
// send a session close capsule: the capsule resets the peer's open streams,
// which would make the client's read fail before it can return the queued
// message. The client closes the session itself once it has handled the final
// message (an idle timeout is the fallback).
func (s *session) finishControl() {
	_ = s.ctrl.Close()
}

// handshake performs Hello/HelloAck/Auth/AuthResult on the control stream.
// On success it returns the authenticated client config. When the client's
// signature is valid but the client is not (yet) registered, it returns the
// recorded join request (non-nil) for admin approval.
func (s *Server) handshake(sess *session, remote string, isJoinPath bool, channelBinding []byte) (*clientAuth, *JoinRequest, error) {
	timeout := s.snapshot().Server.EffectiveAuthTimeout()

	_ = sess.ctrl.SetReadDeadline(time.Now().Add(timeout))

	env, err := protocol.DecodeLimited(sess.ctrl, protocol.MaxAuthPayload)

	if err != nil {
		return nil, nil, fmt.Errorf("read hello: %w", err)
	}

	if env.Type != protocol.TypeHello {
		return nil, nil, fmt.Errorf("expected hello, got type %d", env.Type)
	}

	var hello protocol.Hello

	if err := protocol.DecodeJSON(env.Data, &hello); err != nil {
		return nil, nil, fmt.Errorf("decode hello: %w", err)
	}

	// The hello fields arrive before any authentication and are bounded only
	// by the frame limit. Sanitize them before they reach the log ring.
	sess.logRateLimited("hello from client: app=%s version=%s", sanitizeLog(hello.AppName, 128), sanitizeLog(hello.Version, 128))

	for _, capability := range hello.Capabilities {
		switch capability {
		case protocol.CapabilityServiceNotification:
			sess.serviceNotifications = true
		case protocol.CapabilityServiceConfigRequests:
			sess.serviceConfigRequests = true
		}
	}

	nonce, err := newNonce()

	if err != nil {
		return nil, nil, fmt.Errorf("generate auth nonce: %w", err)
	}

	ack, _ := protocol.EncodeJSON(&protocol.Hello{
		AppName: version.Name,
		Version: version.Version,
		Nonce:   nonce,
		Capabilities: []string{
			protocol.CapabilityServiceNotification,
			protocol.CapabilityServiceConfigRequests,
		},
	})

	if err := sess.send(protocol.TypeHelloAck, ack); err != nil {
		return nil, nil, fmt.Errorf("send hello-ack: %w", err)
	}

	// The client must now authenticate within the timeout.
	authEnv, err := protocol.DecodeLimited(sess.ctrl, protocol.MaxAuthPayload)

	if err != nil {
		return nil, nil, fmt.Errorf("read auth (timeout=%v): %w", timeout, err)
	}

	if authEnv.Type != protocol.TypeAuth {
		return nil, nil, fmt.Errorf("expected auth message, got type %d", authEnv.Type)
	}

	var auth protocol.Auth

	if err := protocol.DecodeJSON(authEnv.Data, &auth); err != nil {
		return nil, nil, fmt.Errorf("decode auth: %w", err)
	}

	if len(auth.ClientName) > protocol.MaxNameLen {
		return nil, nil, fmt.Errorf("decode auth: client name too long (%d bytes)", len(auth.ClientName))
	}

	cfg := s.snapshot()

	c, pending, err := s.verifyAuth(auth, nonce[:], channelBinding, cfg, remote, isJoinPath)

	if err != nil {
		return nil, nil, err
	}

	if pending != nil {
		return nil, pending, nil
	}

	_ = sess.ctrl.SetReadDeadline(time.Time{}) // clear deadline

	return &clientAuth{client: c, auth: auth}, nil, nil
}

// clientAuth is the result of a verified handshake.
type clientAuth struct {
	client *config.ClientConfig
	auth   protocol.Auth
}

// verifyAuth classifies the auth message in three stages:
//
//  1. The signature must be valid against the public key the client actually
//     sent. A request that cannot sign is rejected outright (unregistered
//     clients are not recorded without a valid signature).
//  2. If the client name is registered with exactly that key and the key
//     passes the age checks, the client is authenticated.
//  3. Otherwise the request is recorded in the join store for admin approval
//     (unless the claimed name could never be a valid config entry).
//
// It returns the client config on success, a recorded join request when the
// client is awaiting approval, or an error for a hard rejection. Rejections
// of unknown names on the default path are returned as errSilentAuthDrop:
// the session is closed without a protocol reply, so the endpoint cannot be
// probed (see silentRejection).
func (s *Server) verifyAuth(auth protocol.Auth, nonce, channelBinding []byte, cfg *config.File, remote string, isJoinPath bool) (*config.ClientConfig, *JoinRequest, error) {
	// The default path carries no pre-authentication secret, so failures must
	// not reveal whether a claimed name is registered. Only after the
	// requester has proven possession of the registered client's private key
	// (signature verified against the configured key) do detailed errors go
	// back on the default path; everything else is dropped silently. On the
	// join path, possession of the token is the pre-authentication, so
	// protocol replies stay there.
	dropOr := func(err error) error {
		if !isJoinPath {
			return errSilentAuthDrop
		}

		return err
	}

	if len(channelBinding) == 0 {
		return nil, nil, dropOr(errors.New("missing TLS channel binding"))
	}

	pub, err := security.ParsePublicKey(auth.PublicKey)

	if err != nil {
		return nil, nil, dropOr(fmt.Errorf("invalid public key: %w", err))
	}

	payload := auth.SignPayload(nonce, channelBinding)

	if payload == nil {
		return nil, nil, dropOr(errors.New("authentication payload field too long"))
	}

	if err := security.VerifySignature(pub, payload, auth.Signature); err != nil {
		return nil, nil, dropOr(fmt.Errorf("authentication failed: %w", err))
	}

	// The client's claimed creation time is signed, so it is authentic but
	// not trustworthy: the client chooses it and could always claim "now".
	// It is used only as a sanity bound for unregistered keys and as the
	// fallback for legacy config entries that predate server-side timestamps.
	claimed := time.Unix(auth.CreatedAt, 0)

	now := time.Now()

	const skew = 5 * time.Minute

	if c := cfg.ClientByName(auth.ClientName); c != nil {
		cfgPub, err := security.ParsePublicKey(c.PublicKey)

		if err != nil {
			return nil, nil, fmt.Errorf("misconfigured client key: %w", err)
		}

		if security.EncodePublicKey(cfgPub) != security.EncodePublicKey(pub) {
			return nil, nil, dropOr(errors.New("public key does not match configuration"))
		}

		// The signature has now been verified against the registered key, so
		// the requester is authenticated as this client. Detailed diagnostics
		// are safe even on the default path.
		if claimed.After(now.Add(skew)) {
			return nil, nil, fmt.Errorf("key creation time is in the future")
		}

		// Expiry is measured from the server-recorded registration time so a
		// stolen key cannot extend its own life by claiming a fresh date.
		// Fail closed when the server timestamp is missing: trusting the
		// client-signed claim here would let a stolen legacy key live forever.
		if c.CreatedAt.IsZero() {
			return nil, nil, errors.New("client has no server-recorded created-at. Re-add the client to restore key expiry")
		}

		if now.Sub(c.CreatedAt) > cfg.Server.EffectiveKeyExpiry() {
			return nil, nil, fmt.Errorf("client key is expired (older than %v)", cfg.Server.EffectiveKeyExpiry())
		}

		return c, nil, nil
	}

	// Not registered: the claimed name is not a config entry, so on the
	// default path the request carries no pre-authentication data and is
	// dropped without a reply (and never recorded). On a join path (or when
	// no join token is set, back-compat) keys whose signed creation time is
	// already past the expiry are rejected, then a join request is recorded
	// for admin approval - but only if the claimed name could be a valid
	// config entry.
	if !isJoinPath {
		return nil, nil, errSilentAuthDrop
	}

	if claimed.After(now.Add(skew)) {
		return nil, nil, fmt.Errorf("key creation time is in the future")
	}

	if now.Sub(claimed) > cfg.Server.EffectiveKeyExpiry() {
		return nil, nil, fmt.Errorf("client key is expired (older than %v)", cfg.Server.EffectiveKeyExpiry())
	}

	if err := config.ValidateName(auth.ClientName); err != nil {
		return nil, nil, fmt.Errorf("unknown client: %w", err)
	}

	if auth.ClientName == cfg.Server.EffectiveName() {
		return nil, nil, fmt.Errorf("client name equals the server name")
	}

	if s.joinStore == nil {
		return nil, nil, fmt.Errorf("unknown client %q", auth.ClientName)
	}

	req := s.joinStore.Record(auth, remote, cfg.Server.EffectiveJoinRequestExpiry())

	if req == nil {
		return nil, nil, fmt.Errorf("unknown client %q", auth.ClientName)
	}

	return nil, req, nil
}

// controlLoop reads control messages until the session ends.
func (s *Server) controlLoop(sess *session) {
	var lastStatus time.Time
	for {
		env, err := protocol.Decode(sess.ctrl)

		if err != nil {
			if !errors.Is(err, io.EOF) {
				sess.log.Printf("control stream read: %v", err)
			}
			return
		}

		// Enforce config removals and key expiry on long-lived sessions too:
		// reload closes known sessions immediately, but this catches an expiry
		// that passes while the session is connected (the client's periodic
		// pings bound the detection delay).
		if s.sessionKeyInvalid(sess.name) {
			sess.log.Printf("closing session for %q: client removed from config or key expired", sess.name)
			return
		}

		switch env.Type {
		case protocol.TypeServiceAnnounce:
			if !sess.allowAnnounce(time.Now()) {
				sess.sendErr("service announce rate limit exceeded")
				continue
			}

			var ann protocol.ServiceAnnounce
			if err := protocol.DecodeJSON(env.Data, &ann); err != nil {
				sess.sendErr("malformed service announce")
				continue
			}

			// Cheap structural limits first: icon normalization decodes and
			// rescales images, so it must never run on an unbounded list.
			if err := validateAnnounceShape(sess.name, ann.Services); err != nil {
				msg := sanitizeLog(err.Error(), 512)
				sess.logRateLimited("rejected service announcement from %s: %s", sess.name, msg)
				sess.sendErr("invalid service announcement: " + msg)
				continue
			}

			normalized, err := normalizeAnnounceIcons(ann.Services)

			if err != nil {
				msg := sanitizeLog(err.Error(), 512)
				sess.logRateLimited("rejected service announcement from %s: %s", sess.name, msg)
				sess.sendErr("invalid service announcement: " + msg)
				continue
			}

			if err := validateAnnounce(sess.name, normalized); err != nil {
				msg := sanitizeLog(err.Error(), 512)
				sess.logRateLimited("rejected service announcement from %s: %s", sess.name, msg)
				sess.sendErr("invalid service announcement: " + msg)
				continue
			}

			if !s.setAnnounced(sess, normalized) {
				// The per-client cap keeps one client in check. The fleet
				// cap keeps a fleet of cooperating clients from inflating
				// every topology broadcast (and the memory behind it).
				sess.log.Printf("rejected service announcement from %s: fleet icon budget of %d bytes exceeded or session superseded", sess.name, maxFleetIconBytes)
				sess.sendErr("invalid service announcement: fleet icon budget exceeded")
				continue
			}

			s.syncServiceRequests(sess.name, normalized)
			s.sendServiceConfigStatusToOwner(sess.name)
		case protocol.TypeServiceStatus:
			var st protocol.ServiceStatus
			if err := protocol.DecodeJSON(env.Data, &st); err == nil {
				// The status is broadcast to every other peer verbatim, so an
				// unchecked report would let any client spoof another peer's
				// service reachability in every UI: only the peer itself (its
				// probe loop reports its own services) or the owner of the
				// service may report it.
				if !s.canReportStatus(sess.name, st) {
					sess.logRateLimited("dropping service status from %s for %q/%q (invalid, or sender is neither the peer nor the owner)",
						sess.name, sanitizeLog(st.Peer, 128), sanitizeLog(st.Service, 128))
					continue
				}

				// Rate-limit per sender so toggling Reachable cannot turn
				// every control message into a broadcast to every peer.
				now := time.Now()

				if !lastStatus.IsZero() && now.Sub(lastStatus) < 100*time.Millisecond {
					continue
				}

				lastStatus = now

				// Include the sender so the owner's own UI shows its status;
				// throttled so an idle fleet is not woken every few seconds.
				s.publishServiceStatus(st)
			}
		case protocol.TypeServiceNotify:
			var req protocol.ServiceNotificationRequest
			if err := protocol.DecodeJSON(env.Data, &req); err != nil {
				sess.sendJSON(protocol.TypeServiceNotifyResult, &protocol.ServiceNotificationResult{
					OK:        false,
					ErrorCode: protocol.NotificationErrInvalidRequest,
					Error:     "malformed service notification request",
				})
				continue
			}

			s.handleServiceNotification(sess, req)
		case protocol.TypePing:
			_ = sess.send(protocol.TypePong, env.Data)
		case protocol.TypeErr:
			// The error payload is peer-controlled (up to the frame limit);
			// cap it before it reaches the log ring.
			sess.logRateLimited("client error: %s", sanitizeLog(string(env.Data), 512))
		default:
			sess.logRateLimited("unexpected control message type %d", env.Type)
		}
	}
}

func newNonce() ([16]byte, error) {
	var n [16]byte

	if _, err := rand.Read(n[:]); err != nil {
		return n, err
	}

	return n, nil
}

// makeNonce is the test helper form. Production handshakes use newNonce and
// propagate a crypto/rand failure instead of continuing with a zero nonce.
func makeNonce() [16]byte {
	n, err := newNonce()

	if err != nil {
		panic(err)
	}

	return n
}
