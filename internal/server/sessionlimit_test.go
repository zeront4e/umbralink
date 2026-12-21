package server

import (
	"testing"

	"github.com/zeront4e/umbralink/internal/config"
)

// TestTryBeginSessionPerIPLimit covers the per-source-IP cap: one address
// cannot occupy every session slot, and releasing a slot frees it again.
func TestTryBeginSessionPerIPLimit(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.MaxSessionsPerIP = 2
	cfg.Server.MaxSessions = 10

	s := newAuthTestServer(t, cfg)

	for i := 0; i < 2; i++ {
		if ok, reason := s.tryBeginSession("10.0.0.1"); !ok {
			t.Fatalf("attempt %d refused: %s", i, reason)
		}
	}

	if ok, reason := s.tryBeginSession("10.0.0.1"); ok || reason == "" {
		t.Fatalf("third session from the same IP: ok=%v reason=%q, want refusal", ok, reason)
	}

	// Another address is unaffected.
	if ok, reason := s.tryBeginSession("10.0.0.2"); !ok {
		t.Fatalf("different IP refused: %s", reason)
	}

	// Releasing one slot allows the first IP again.
	s.releaseSession("10.0.0.1")

	if ok, reason := s.tryBeginSession("10.0.0.1"); !ok {
		t.Fatalf("after release refused: %s", reason)
	}
}

// TestTryBeginSessionGlobalLimit checks the global cap still applies across
// distinct source addresses.
func TestTryBeginSessionGlobalLimit(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.MaxSessions = 2
	cfg.Server.MaxSessionsPerIP = 2

	s := newAuthTestServer(t, cfg)

	if ok, _ := s.tryBeginSession("10.0.0.1"); !ok {
		t.Fatal("first session refused")
	}

	if ok, _ := s.tryBeginSession("10.0.0.1"); !ok {
		t.Fatal("second session refused")
	}

	if ok, reason := s.tryBeginSession("10.0.0.2"); ok || reason == "" {
		t.Fatalf("global cap not enforced: ok=%v reason=%q", ok, reason)
	}
}
