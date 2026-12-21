package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	umbralclient "github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"

	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/webtransport-go"
)

// newDropTestServer starts a live server with a join token and one registered
// client (alice) for the pre-authentication drop tests.
func newDropTestServer(t *testing.T) (*Server, *config.File, security.KeyPair) {
	t.Helper()

	cfg := config.NewDefault()

	token, err := config.NewJoinToken()

	if err != nil {
		t.Fatalf("join token: %v", err)
	}

	cfg.Server.JoinPath = token
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	cfg.Clients = []config.ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now().Add(-time.Hour),
	}}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	s, err := New(Options{
		Cfg:         cfg,
		WebUIListen: "off",
		Logger:      log.New(io.Discard, "", 0),
	})

	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	t.Cleanup(s.Close)

	ctx, cancel := context.WithCancel(context.Background())

	t.Cleanup(cancel)

	go func() { _ = s.Start(ctx) }()

	return s, cfg, kp
}

// probeNoReply asserts that a plain HTTP/3 GET to path gets no HTTP response:
// the connection must be dropped (an error, and a nil response) rather than
// answered with 404 (unknown path) or 400 (real path, non-WT request). A
// fresh transport is used per probe so a dead cached connection cannot
// confuse the result.
func probeNoReply(t *testing.T, addr, path string) {
	t.Helper()

	tr := &http3.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}

	defer func() { _ = tr.Close() }()

	req, err := http.NewRequest(http.MethodGet, "https://"+addr+path, nil)

	if err != nil {
		t.Fatalf("build probe %s: %v", path, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

	defer cancel()

	req = req.WithContext(ctx)

	start := time.Now()

	resp, err := tr.RoundTrip(req)
	elapsed := time.Since(start)

	if resp != nil {
		t.Fatalf("probe %s: got HTTP response %d, want dropped connection", path, resp.StatusCode)
	}

	if err == nil {
		t.Fatalf("probe %s: no error, want dropped connection", path)
	}

	// The drop must be observed promptly, not via the client's idle timeout:
	// the server closes the connection, so the error arrives in milliseconds.
	if elapsed > 3*time.Second {
		t.Fatalf("probe %s: took %s, want the drop to be observed promptly (%v)", path, elapsed, err)
	}
}

// TestUnauthenticatedRequestsDropped is the live regression test for the
// pre-authentication filter: before the drop, unknown paths answered 404 and
// real paths 400, which let an attacker enumerate paths and confirm the join
// token (404 = wrong token, upgrade = right one). Now every probe — plain
// HTTP/3 on an unknown path, the default path, a wrong join token, or even
// the right one — gets no reply at all, no join request is recorded, and the
// server still serves real clients afterwards.
func TestUnauthenticatedRequestsDropped(t *testing.T) {
	s, cfg, kp := newDropTestServer(t)

	for _, p := range []string{"/unknown", protocol.DefaultPath, protocol.DefaultPath + "/wrongtoken", cfg.Server.EffectiveJoinPath()} {
		probeNoReply(t, cfg.Server.Listen, p)
	}

	if reqs := s.joinStore.List(); len(reqs) != 0 {
		t.Fatalf("join requests recorded from probes: %+v", reqs)
	}

	// The server must still serve a registered client after all the drops
	// (the default path upgrades and authenticates as before).
	tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

	if err != nil {
		t.Fatalf("client tls: %v", err)
	}

	host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)

	port, _ := strconv.Atoi(portStr)

	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Identity: &umbralclient.Identity{Name: "alice", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
	})

	defer cl.Close()

	deadline := time.Now().Add(10 * time.Second)

	for {
		err = cl.Connect(context.Background())

		if err == nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("registered client could not connect after the drops: %v", err)
		}

		time.Sleep(100 * time.Millisecond)
	}
}

// TestWebTransportDialUnknownPathDropped asserts that a real WebTransport
// client is likewise dropped (no session is established) when it dials a
// path that is neither the default path nor the join path — the drop happens
// before the upgrade, so no session goroutines start and no join request is
// recorded.
func TestWebTransportDialUnknownPathDropped(t *testing.T) {
	s, cfg, _ := newDropTestServer(t)

	wt := &webtransport.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}

	for _, p := range []string{"/unknown", protocol.DefaultPath + "/wrongtoken"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

		resp, sess, err := wt.Dial(ctx, "https://"+cfg.Server.Listen+p, nil)

		cancel()

		if sess != nil {
			_ = sess.CloseWithError(webtransport.SessionErrorCode(0), "")

			t.Fatalf("dial %s: got a session, want dropped connection", p)
		}

		if resp != nil || err == nil {
			t.Fatalf("dial %s: resp=%v err=%v, want connection error", p, resp, err)
		}
	}

	if reqs := s.joinStore.List(); len(reqs) != 0 {
		t.Fatalf("join requests recorded from dials: %+v", reqs)
	}
}

// TestSilentAuthDropLive asserts the second half of the filter on the live
// path: an unregistered key on the default path is dropped after the upgrade
// without the "unknown client" protocol error (which would confirm the
// endpoint to a full WebTransport client), while the same key on the join
// path still produces the awaiting-approval result.
func TestSilentAuthDropLive(t *testing.T) {
	_, cfg, _ := newDropTestServer(t)

	tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

	if err != nil {
		t.Fatalf("client tls: %v", err)
	}

	host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)

	port, _ := strconv.Atoi(portStr)

	// Unregistered key, default path: the server must close the session
	// without a protocol reply. Connect fails with a transport-level read
	// error (no "authentication failed" / "unknown client" text).
	mallory, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Identity: &umbralclient.Identity{Name: "mallory", CreatedAt: mallory.CreatedAt, PrivKey: mallory.PrivateKey, PubKey: mallory.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
	})

	defer cl.Close()

	err = cl.Connect(context.Background())

	if err == nil {
		t.Fatal("unregistered client on the default path connected, want drop")
	}

	if errors.Is(err, umbralclient.ErrRejected) {
		t.Fatalf("drop must not surface as a protocol rejection: %v", err)
	}

	if err := joinProbeExpectingApproval(cfg, tlsCfg, host, port, mallory); err != nil {
		t.Fatalf("join-path probe: %v", err)
	}
}

// joinProbeExpectingApproval dials the join path with an unregistered key and
// asserts the awaiting-approval result still arrives (the join flow keeps its
// reply).
func joinProbeExpectingApproval(cfg *config.File, tlsCfg *tls.Config, host string, port int, kp security.KeyPair) error {
	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Path:     cfg.Server.EffectiveJoinPath(),
		Identity: &umbralclient.Identity{Name: "mallory", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
	})

	defer cl.Close()

	err := cl.Connect(context.Background())

	if errors.Is(err, umbralclient.ErrAwaitingApproval) {
		return nil
	}

	return err
}
