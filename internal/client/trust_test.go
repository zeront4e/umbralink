package client

import (
	"path/filepath"
	"testing"

	"github.com/zeront4e/umbralink/internal/security"
)

func newKeyToken(t *testing.T) string {
	t.Helper()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	return security.EncodePublicKey(kp.PublicKey)
}

func TestTrustStoreStateTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")

	ts, err := NewTrustStore(path)

	if err != nil {
		t.Fatal(err)
	}

	keyA := newKeyToken(t)
	keyB := newKeyToken(t)

	const server = "vpn.example.com:8443"

	// Unknown peer: unverified, pinned key absent.
	if got := ts.State(server, "alice", keyA); got != TrustUnverified {
		t.Fatalf("unknown peer state = %q, want unverified", got)
	}

	if _, ok := ts.PinnedKey(server, "alice"); ok {
		t.Fatal("unknown peer must not have a pinned key")
	}

	// The advertised key is used until the user verifies.
	exp, state := ts.ExpectedKey(server, "alice", keyA)

	if exp != keyA || state != TrustUnverified {
		t.Fatalf("ExpectedKey = (%v,%q), want (advertised, unverified)", exp != keyA, state)
	}

	// Verify pins keyA.
	if err := ts.Verify(server, "alice", keyA); err != nil {
		t.Fatal(err)
	}

	if got := ts.State(server, "alice", keyA); got != TrustVerified {
		t.Fatalf("state = %q, want verified", got)
	}

	// A different advertised key is flagged, and the pinned key still wins.
	exp, state = ts.ExpectedKey(server, "alice", keyB)

	if exp != keyA || state != TrustChanged {
		t.Fatalf("ExpectedKey after change = (%v,%q), want (pinned, changed)", exp != keyA, state)
	}

	if got := ts.State(server, "alice", keyB); got != TrustChanged {
		t.Fatalf("state = %q, want changed", got)
	}

	// Verifying the new key updates the pin.
	if err := ts.Verify(server, "alice", keyB); err != nil {
		t.Fatal(err)
	}

	exp, state = ts.ExpectedKey(server, "alice", keyB)

	if exp != keyB || state != TrustVerified {
		t.Fatalf("ExpectedKey after re-verify = (%v,%q), want (new, verified)", exp != keyB, state)
	}

	// Forget removes the decision.
	if err := ts.Forget(server, "alice"); err != nil {
		t.Fatal(err)
	}

	if got := ts.State(server, "alice", keyB); got != TrustUnverified {
		t.Fatalf("state after forget = %q, want unverified", got)
	}
}

func TestTrustStorePersistsPerServerScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")

	ts, err := NewTrustStore(path)

	if err != nil {
		t.Fatal(err)
	}

	key := newKeyToken(t)

	if err := ts.Verify("server-a:8443", "alice", key); err != nil {
		t.Fatal(err)
	}

	// The same peer name on another server is a different identity, so it
	// stays unverified.
	if got := ts.State("server-b:8443", "alice", key); got != TrustUnverified {
		t.Fatalf("state on other server = %q, want unverified", got)
	}

	// Reload from disk: the decision survives.
	ts2, err := NewTrustStore(path)

	if err != nil {
		t.Fatal(err)
	}

	if got := ts2.State("server-a:8443", "alice", key); got != TrustVerified {
		t.Fatalf("state after reload = %q, want verified", got)
	}
}

func TestTrustStoreRecordSeenUpdatesUnverifiedOnly(t *testing.T) {
	ts, err := NewTrustStore(filepath.Join(t.TempDir(), "trust.json"))

	if err != nil {
		t.Fatal(err)
	}

	const server = "s:8443"

	keyA := newKeyToken(t)
	keyB := newKeyToken(t)

	ts.RecordSeen(server, "alice", keyA)

	if got := ts.State(server, "alice", keyA); got != TrustUnverified {
		t.Fatalf("state = %q, want unverified", got)
	}

	// An unverified record tracks the advertised key.
	ts.RecordSeen(server, "alice", keyB)

	pinned, _ := ts.PinnedKey(server, "alice")

	if pinned != "" {
		t.Fatalf("unverified peer must not pin a key, got %q", pinned)
	}

	// After verifying keyB, RecordSeen must not overwrite the pin with a
	// different advertised key.
	if err := ts.Verify(server, "alice", keyB); err != nil {
		t.Fatal(err)
	}

	ts.RecordSeen(server, "alice", keyA)

	pinned, ok := ts.PinnedKey(server, "alice")

	if !ok || pinned != keyB {
		t.Fatalf("pinned key = %q (ok=%v), want the verified keyB", pinned, ok)
	}
}

func TestTrustStoreRejectsInvalidKey(t *testing.T) {
	ts, err := NewTrustStore(filepath.Join(t.TempDir(), "trust.json"))

	if err != nil {
		t.Fatal(err)
	}

	if err := ts.Verify("s:8443", "alice", "not-a-key"); err == nil {
		t.Fatal("Verify accepted an invalid key token")
	}
}
