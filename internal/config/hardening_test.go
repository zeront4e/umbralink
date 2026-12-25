package config

import (
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

func TestEmptyAccessMeansOwnerOnlyAndNeverRewritesToAll(t *testing.T) {
	if (Access{}).Allows("bob") {
		t.Fatal("zero Access allowed another client")
	}

	f := NewDefault()
	f.Services = []ServiceConfig{{
		Name:  "api",
		Owner: "server",
		Ports: []ServicePortConfig{{Port: 8080, Protocol: "tcp"}},
		// Access intentionally omitted: owner-only.
	}}

	if err := f.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	out, err := f.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if strings.Contains(string(out), "access: all") {
		t.Fatalf("empty access was rewritten to all:\n%s", out)
	}

	loaded, err := Load(out)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if loaded.Services[0].Access.All || loaded.Services[0].Access.Allows("bob") {
		t.Fatal("empty access widened after save/load")
	}
}

func TestValidateRequiresCreatedAt(t *testing.T) {
	kp, err := security.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	f := NewDefault()
	f.Clients = []ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
	}}

	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "created-at") {
		t.Fatalf("missing created-at Validate = %v, want created-at error", err)
	}
}

func TestValidateRejectsDuplicatePublicKeys(t *testing.T) {
	kp, err := security.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	key := security.EncodePublicKey(kp.PublicKey)

	f := NewDefault()
	f.Clients = []ClientConfig{
		{Name: "alice", LocalIP: "127.0.42.2", PublicKey: key, CreatedAt: time.Now()},
		{Name: "bob", LocalIP: "127.0.42.3", PublicKey: key, CreatedAt: time.Now()},
	}

	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate public key Validate = %v, want already-registered error", err)
	}
}

func TestValidateRejectsReservedLocalhostRanges(t *testing.T) {
	for _, tc := range []struct{ subnet, local string }{
		{"127.0.0.0/24", "127.0.0.4"},
		{"127.0.1.0/24", "127.0.1.4"},
		{"127.0.0.0/8", "127.0.0.4"},
	} {
		f := NewDefault()
		f.Server.Subnet = tc.subnet
		f.Server.LocalIP = tc.local

		if err := f.Validate(); err == nil {
			t.Fatalf("subnet %s local-ip %s was accepted", tc.subnet, tc.local)
		}
	}
}

func TestNextFreeLocalIPSkipsBroadcast(t *testing.T) {
	f := NewDefault()
	f.Server.Subnet = "127.9.0.0/30"
	f.Server.LocalIP = "127.9.0.1"
	f.Clients = []ClientConfig{{
		Name:    "a",
		LocalIP: "127.9.0.2",
	}}

	if ip, err := f.NextFreeLocalIP(); err == nil {
		t.Fatalf("NextFreeLocalIP = %q, want error (no usable address left; broadcast must be skipped)", ip)
	}
}

func TestValidateRejectsHalfConfiguredTLS(t *testing.T) {
	f := NewDefault()
	f.Server.TLS.Cert = "/tmp/cert.pem"

	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("half-configured cert/key Validate = %v, want pairing error", err)
	}
}

func TestJoinPathMinimumLength(t *testing.T) {
	f := NewDefault()
	f.Server.JoinPath = "abcdefgh2345678" // 15 chars

	if err := f.Validate(); err == nil {
		t.Fatal("15-character join token was accepted")
	}
}
