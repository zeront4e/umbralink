package server

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

func TestVerifyAuthRejectsWrongChannelBinding(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Clients = []config.ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: "",
		CreatedAt: time.Now(),
	}}

	kp, err := security.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	cfg.Clients[0].PublicKey = security.EncodePublicKey(kp.PublicKey)

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	s := newAuthTestServer(t, cfg)
	nonce := makeNonce()
	auth := signedAuth(t, kp, "alice", cfg.Clients[0].CreatedAt, nonce[:])

	wrongBinding := []byte("fedcba9876543210fedcba9876543210")

	// Default path: must be indistinguishable from an unknown name.
	if _, _, err := s.verifyAuth(auth, nonce[:], wrongBinding, cfg, "10.0.0.1:1000", false); !errors.Is(err, errSilentAuthDrop) {
		t.Fatalf("wrong binding on default path = %v, want silent drop", err)
	}

	// Join path: detailed error, still rejected.
	if _, _, err := s.verifyAuth(auth, nonce[:], wrongBinding, cfg, "10.0.0.1:1000", true); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("wrong binding on join path = %v, want authentication failure", err)
	}
}

func TestStatusAllowedFiltersRestrictedServices(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Clients = []config.ClientConfig{
		{Name: "alice", LocalIP: "127.0.42.2", PublicKey: "k1"},
		{Name: "bob", LocalIP: "127.0.42.3", PublicKey: "k2"},
	}
	cfg.Services = []config.ServiceConfig{{
		Name:   "secret",
		Owner:  "server",
		Ports:  []config.ServicePortConfig{{Port: 8080, Protocol: "tcp"}},
		Access: config.Access{Clients: []string{"alice"}},
	}}

	s := newAuthTestServer(t, cfg)

	st := protocolStatus("server", "secret")

	s.state.mu.RLock()
	aliceOK := s.statusAllowedLocked(cfg, "alice", st)
	bobOK := s.statusAllowedLocked(cfg, "bob", st)
	unknownOK := s.statusAllowedLocked(cfg, "alice", protocolStatus("server", "nope"))
	s.state.mu.RUnlock()

	if !aliceOK {
		t.Fatal("allowed client did not see status")
	}

	if bobOK {
		t.Fatal("restricted client saw status of a hidden service")
	}

	if unknownOK {
		t.Fatal("unknown service status was allowed")
	}
}

func protocolStatus(peer, service string) protocol.ServiceStatus {
	return protocol.ServiceStatus{Peer: peer, Service: service, Reachable: true}
}
