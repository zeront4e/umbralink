package client

import (
	"strings"
	"testing"
)

func TestTrustStoreCanonicalizesVerifiedKey(t *testing.T) {
	store, err := NewTrustStore(t.TempDir() + "/trust.json")
	if err != nil {
		t.Fatal(err)
	}

	key := newKeyToken(t)
	nonCanonical := "  " + key + "\n"

	if err := store.Verify("vpn.example.com:8443", "bob", nonCanonical); err != nil {
		t.Fatalf("verify non-canonical key: %v", err)
	}

	if got := store.State("vpn.example.com:8443", "bob", key); got != TrustVerified {
		t.Fatalf("state with canonical key = %q, want verified", got)
	}

	if expected, state := store.ExpectedKey("vpn.example.com:8443", "bob", key); state != TrustVerified || expected != key {
		t.Fatalf("expected key/state = %q/%q, want canonical verified", expected, state)
	}

	before := store.Epoch()

	if err := store.Forget("vpn.example.com:8443", "bob"); err != nil {
		t.Fatal(err)
	}

	if store.Epoch() == before {
		t.Fatal("trust epoch did not advance on Forget")
	}
}

func TestRequireVerifiedCanBeChangedLive(t *testing.T) {
	cl := New(Options{})

	if cl.RequireVerified() {
		t.Fatal("strict mode unexpectedly on by default")
	}

	cl.SetRequireVerified(true)

	if !cl.RequireVerified() {
		t.Fatal("SetRequireVerified(true) did not update the live flag")
	}
}

func TestParseServerURLCanonicalHostForms(t *testing.T) {
	host, _, _, err := ParseServerURL("https://VPN.Example.COM.:8443/umbralink")
	if err != nil {
		t.Fatalf("parse trailing-dot host: %v", err)
	}

	if host != "vpn.example.com" {
		t.Fatalf("host = %q, want canonical vpn.example.com", host)
	}

	for _, raw := range []string{"http://127.1:8443", "http://2130706433:8443"} {
		if _, _, _, err := ParseServerURL(raw); err == nil {
			t.Fatalf("numeric shorthand host %q was accepted", raw)
		}
	}
}

func TestSanitizeClientLog(t *testing.T) {
	got := sanitizeClientLog("a\nb\rc\x00d", 64)

	if strings.ContainsAny(got, "\n\r\x00") {
		t.Fatalf("sanitizeClientLog left control characters: %q", got)
	}

	if len(sanitizeClientLog(strings.Repeat("a", 100), 16)) != 16 {
		t.Fatal("sanitizeClientLog did not cap length")
	}
}
