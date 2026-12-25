package server

import (
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// testAuthBinding is the per-connection TLS channel binding used by the auth
// unit tests (the real value is derived from the TLS exporter).
var testAuthBinding = []byte("0123456789abcdef0123456789abcdef")

// newAuthTestServer builds a Server (not listening) over a starter config so
// verifyAuth can be exercised directly.
func newAuthTestServer(t *testing.T, cfg *config.File) *Server {
	t.Helper()

	s, err := New(Options{Cfg: cfg, Logger: log.New(io.Discard, "", 0)})

	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	t.Cleanup(s.Close)

	return s
}

// signedAuth builds a validly signed Auth for kp under name over nonce.
func signedAuth(t *testing.T, kp security.KeyPair, name string, createdAt time.Time, nonce []byte) protocol.Auth {
	t.Helper()

	auth := protocol.Auth{
		ClientName: name,
		PublicKey:  security.EncodePublicKey(kp.PublicKey),
		CreatedAt:  createdAt.Unix(),
	}

	sig, err := security.Sign(kp.PrivateKey, auth.SignPayload(nonce, testAuthBinding))

	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	auth.Signature = sig

	return auth
}

func TestVerifyAuthUnknownValidKeyRecordsJoinRequest(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	auth := signedAuth(t, kp, "alice", time.Now().Add(-time.Hour), nonce[:])

	c, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", true)

	if err != nil {
		t.Fatalf("verifyAuth: %v", err)
	}

	if c != nil {
		t.Fatalf("client config = %+v, want nil", c)
	}

	if req == nil {
		t.Fatal("join request = nil, want recorded")
	}

	if req.Name != "alice" || req.PublicKey != auth.PublicKey {
		t.Fatalf("join request: %+v", req)
	}

	if _, ok := s.joinStore.Get(req.Fingerprint); !ok {
		t.Fatal("join request not in store")
	}
}

func TestVerifyAuthUnknownValidKeyOnDefaultPathNotRecorded(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	auth := signedAuth(t, kp, "alice", time.Now().Add(-time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want rejection on non-join path", req)
	} else if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop on non-join path", err)
	}

	if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthBadSignatureRejected(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	other, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	// Sign with one key, present another: the signature cannot verify. The
	// claimed name is unregistered, so the default path drops it without a
	// reply.
	auth := signedAuth(t, other, "mallory", time.Now().Add(-time.Hour), nonce[:])

	auth.PublicKey = security.EncodePublicKey(kp.PublicKey)

	c, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false)

	if err == nil {
		t.Fatalf("verifyAuth succeeded (c=%+v req=%+v), want signature error", c, req)
	}

	if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop for the unknown name", err)
	}

	if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthBadSignatureRegisteredNameRejected(t *testing.T) {
	cfg := config.NewDefault()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	other, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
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

	s := newAuthTestServer(t, cfg)

	nonce := makeNonce()

	// Alice's name with the registered key, but signed by a different key:
	// the signature cannot verify. Because the requester has not proven
	// possession of the registered key, the default path must drop silently
	// (a reply would reveal that the name is registered).
	auth := signedAuth(t, other, "alice", time.Now().Add(-time.Hour), nonce[:])

	auth.PublicKey = security.EncodePublicKey(kp.PublicKey)

	c, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false)

	if err == nil {
		t.Fatalf("verifyAuth succeeded (c=%+v req=%+v), want signature error", c, req)
	}

	if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("bad signature for a registered name must be dropped silently: %v", err)
	}

	if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthRegisteredKeyMatchOK(t *testing.T) {
	cfg := config.NewDefault()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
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

	s := newAuthTestServer(t, cfg)
	nonce := makeNonce()
	auth := signedAuth(t, kp, "alice", cfg.Clients[0].CreatedAt, nonce[:])

	c, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false)

	if err != nil {
		t.Fatalf("verifyAuth: %v", err)
	}

	if c == nil || c.Name != "alice" {
		t.Fatalf("client config = %+v, want alice", c)
	}

	if req != nil {
		t.Fatalf("join request = %+v, want nil", req)
	}
}

func TestVerifyAuthRegisteredKeyMismatchRejected(t *testing.T) {
	cfg := config.NewDefault()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	other, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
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

	s := newAuthTestServer(t, cfg)

	nonce := makeNonce()

	// Alice's name, but a different (validly signed) key. The default path
	// must drop this silently so it cannot be used to enumerate names.
	auth := signedAuth(t, other, "alice", time.Now().Add(-time.Hour), nonce[:])

	c, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false)

	if err == nil {
		t.Fatalf("verifyAuth succeeded (c=%+v req=%+v), want key mismatch error", c, req)
	}

	if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("key mismatch for a registered name must be dropped silently: %v", err)
	}

	if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthInvalidNameNotRecorded(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	auth := signedAuth(t, kp, "Bad Name!", time.Now().Add(-time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want name error", req)
	} else if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop for the invalid name", err)
	} else if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthServerNameRejected(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	auth := signedAuth(t, kp, cfg.Server.EffectiveName(), time.Now().Add(-time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want server-name error", req)
	} else if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop for the server name", err)
	} else if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthExpiredKeyRejected(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.KeyExpiry = config.Duration(time.Hour)

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	// Key created two hours ago. Expiry is one hour. The name is
	// unregistered, so the default path drops it without a reply.
	auth := signedAuth(t, kp, "olivia", time.Now().Add(-2*time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want expiry error", req)
	} else if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop for the expired unknown key", err)
	}
}

func TestVerifyAuthExpiryUsesServerRegistrationTime(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.KeyExpiry = config.Duration(time.Hour)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	// Registered two hours ago, expiry is one hour.
	cfg.Clients = []config.ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now().Add(-2 * time.Hour),
	}}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	s := newAuthTestServer(t, cfg)
	nonce := makeNonce()

	// The client claims it was created just now. That claim must not extend
	// the server-recorded registration time.
	auth := signedAuth(t, kp, "alice", time.Now(), nonce[:])

	if _, _, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatal("verifyAuth accepted an expired registration with a fresh client-claimed time")
	} else if !strings.Contains(err.Error(), "expired") {
		t.Fatalf("error = %v, want expiry", err)
	}
}

func TestVerifyAuthFreshRegistrationAcceptsOldClaim(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.KeyExpiry = config.Duration(time.Hour)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	cfg.Clients = []config.ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now(),
	}}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	s := newAuthTestServer(t, cfg)
	nonce := makeNonce()

	// A stale client clock must not lock out a freshly registered key.
	auth := signedAuth(t, kp, "alice", time.Now().Add(-2*time.Hour), nonce[:])

	if c, _, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err != nil {
		t.Fatalf("verifyAuth rejected a fresh registration: %v", err)
	} else if c == nil || c.Name != "alice" {
		t.Fatalf("client config = %+v, want alice", c)
	}
}

func TestVerifyAuthUnknownExpiredKeyOnJoinPathKeepsError(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.KeyExpiry = config.Duration(time.Hour)

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	// Same expired unknown key as on the default path, but on the join
	// path: possession of the token is the pre-authentication, so the
	// protocol error stays (no silent drop).
	auth := signedAuth(t, kp, "olivia", time.Now().Add(-2*time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", true); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want expiry error", req)
	} else if errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("the join path must not drop silently: %v", err)
	} else if !strings.Contains(err.Error(), "expired") {
		t.Fatalf("error = %v, want expiry", err)
	}

	if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}

func TestVerifyAuthFutureKeyRejected(t *testing.T) {
	cfg := config.NewDefault()

	s := newAuthTestServer(t, cfg)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	nonce := makeNonce()

	auth := signedAuth(t, kp, "future", time.Now().Add(2*time.Hour), nonce[:])

	if _, req, err := s.verifyAuth(auth, nonce[:], testAuthBinding, cfg, "10.0.0.1:1000", false); err == nil {
		t.Fatalf("verifyAuth succeeded (req=%+v), want future error", req)
	} else if !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("error = %v, want silent drop for the unknown name", err)
	} else if len(s.joinStore.List()) != 0 {
		t.Fatalf("join requests recorded: %+v", s.joinStore.List())
	}
}
