package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// makeJoinAuth builds a validly signed Auth for the given keypair and name.
func makeJoinAuth(t *testing.T, kp security.KeyPair, name string) protocol.Auth {
	t.Helper()

	createdAt := time.Now().Add(-1 * time.Hour).Unix()

	nonce := makeNonce()

	auth := protocol.Auth{
		ClientName: name,
		PublicKey:  security.EncodePublicKey(kp.PublicKey),
		CreatedAt:  createdAt,
	}

	sig, err := security.Sign(kp.PrivateKey, auth.SignPayload(nonce[:], testAuthBinding))

	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	auth.Signature = sig

	return auth
}

func TestJoinStoreRecordAndDedupe(t *testing.T) {
	st := newJoinStore("")
	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	auth := makeJoinAuth(t, kp, "alice")

	first := st.Record(auth, "10.0.0.1:1000", 30*24*time.Hour)

	if first == nil {
		t.Fatal("Record returned nil")
	}

	if first.Attempts != 1 || first.Name != "alice" {
		t.Fatalf("first record: %+v", first)
	}

	fp := security.PublicKeyFingerprint(kp.PublicKey)

	if first.Fingerprint != fp || first.ShortID() != security.ShortKeyID(fp) {
		t.Fatalf("fingerprint/short id mismatch: %q %q", first.Fingerprint, first.ShortID())
	}

	second := st.Record(auth, "10.0.0.2:2000", 30*24*time.Hour)

	if second.Attempts != 2 || second.Source != "10.0.0.2:2000" {
		t.Fatalf("dedupe failed: %+v", second)
	}

	if got := st.List(); len(got) != 1 {
		t.Fatalf("List = %d entries, want 1", len(got))
	}

	if _, ok := st.Get(fp); !ok {
		t.Fatal("Get(fingerprint) not found")
	}

	st.Remove(fp)

	if _, ok := st.Get(fp); ok {
		t.Fatal("Get after Remove still found")
	}

	if got := st.List(); len(got) != 0 {
		t.Fatalf("List after Remove = %d entries, want 0", len(got))
	}
}

func TestJoinStorePersistence(t *testing.T) {
	path := t.TempDir() + "/" + JoinRequestFileName

	st := newJoinStore(path)

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	st.Record(makeJoinAuth(t, kp, "bob"), "10.0.0.1:1000", time.Hour)

	st.Flush() // persistence is debounced. Force it before reloading

	// A fresh store at the same path must see the recorded request.
	st2 := newJoinStore(path)

	got, ok := st2.Get(security.PublicKeyFingerprint(kp.PublicKey))

	if !ok {
		t.Fatal("persisted request not loaded")
	}

	if got.Name != "bob" || got.Attempts != 1 {
		t.Fatalf("loaded request: %+v", got)
	}

	// Removing must persist the removal.
	st2.Remove(got.Fingerprint)

	st3 := newJoinStore(path)

	if _, ok := st3.Get(got.Fingerprint); ok {
		t.Fatal("removed request survived a reload")
	}
}

func TestJoinStorePrunesExpired(t *testing.T) {
	st := newJoinStore("")

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	st.Record(makeJoinAuth(t, kp, "carol"), "10.0.0.1:1000", time.Hour)

	fp := security.PublicKeyFingerprint(kp.PublicKey)

	// Age the request past the expiry.
	st.mu.Lock()

	req := st.reqs[fp]
	req.LastSeen = time.Now().Add(-2 * time.Hour)

	st.reqs[fp] = req
	st.mu.Unlock()

	kp2, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	st.Record(makeJoinAuth(t, kp2, "dave"), "10.0.0.1:1000", time.Hour)

	if _, ok := st.Get(fp); ok {
		t.Fatal("expired request was not pruned")
	}

	if got := st.List(); len(got) != 1 || got[0].Name != "dave" {
		t.Fatalf("List after prune = %+v", got)
	}
}

func TestJoinStoreCap(t *testing.T) {
	st := newJoinStore("")

	for i := 0; i < joinRequestCap; i++ {
		kp, err := security.GenerateKeyPair()

		if err != nil {
			t.Fatal(err)
		}

		// A distinct source IP per key so the per-IP new-key budget is not hit.
		source := fmt.Sprintf("10.0.%d.%d:1000", i/256, i%256)

		if st.Record(makeJoinAuth(t, kp, "user"), source, time.Hour) == nil {
			t.Fatalf("Record %d returned nil", i)
		}
	}

	if got := len(st.List()); got != joinRequestCap {
		t.Fatalf("List = %d, want %d", got, joinRequestCap)
	}

	// A further record (from a fresh IP) is refused rather than evicting an
	// existing pending request: a flood must not erase legitimate ones.
	kpNew, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	if latest := st.Record(makeJoinAuth(t, kpNew, "newest"), "10.9.9.9:1000", time.Hour); latest != nil {
		t.Fatalf("Record over the cap = %+v, want nil", latest)
	}

	if got := len(st.List()); got != joinRequestCap {
		t.Fatalf("List after overflow = %d, want %d", got, joinRequestCap)
	}
}

func TestJoinStoreRateLimitsNewKeysPerIP(t *testing.T) {
	st := newJoinStore("")
	source := "10.0.0.1:1000"

	var budgetKP security.KeyPair

	for i := 0; i < joinIPBudget; i++ {
		kp, err := security.GenerateKeyPair()

		if err != nil {
			t.Fatal(err)
		}

		if i == joinIPBudget-1 {
			budgetKP = kp
		}

		if st.Record(makeJoinAuth(t, kp, "user"), source, time.Hour) == nil {
			t.Fatalf("Record %d returned nil, want within budget", i)
		}
	}

	// The next brand-new key from the same IP is dropped (even with a
	// different port on the same address).
	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	if req := st.Record(makeJoinAuth(t, kp, "over"), "10.0.0.1:9999", time.Hour); req != nil {
		t.Fatalf("Record over budget = %+v, want nil", req)
	}

	// A different IP is unaffected.
	if req := st.Record(makeJoinAuth(t, kp, "over"), "10.0.0.2:1000", time.Hour); req == nil {
		t.Fatal("Record from a different IP returned nil, want recorded")
	}

	// An existing key from the throttled IP is still updated, not dropped.
	if req := st.Record(makeJoinAuth(t, budgetKP, "user"), source, time.Hour); req == nil {
		t.Fatal("Record of an existing key returned nil, want updated")
	}

	if got := st.List(); len(got) != joinIPBudget+1 {
		t.Fatalf("List = %d, want %d", len(got), joinIPBudget+1)
	}
}

func TestJoinStoreRejectsBadKey(t *testing.T) {
	st := newJoinStore("")
	kp, _ := security.GenerateKeyPair()

	auth := makeJoinAuth(t, kp, "eve")
	auth.PublicKey = "not-a-key"

	if req := st.Record(auth, "10.0.0.1:1000", time.Hour); req != nil {
		t.Fatalf("Record with unparseable key = %+v, want nil", req)
	}
}
