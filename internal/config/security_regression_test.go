package config

import (
	"testing"
	"time"
)

func TestParseDurationMultiplicationOverflow(t *testing.T) {
	for _, s := range []string{"213504d", "106752d", "999999999999999w"} {
		if _, err := ParseDuration(s); err == nil {
			t.Fatalf("ParseDuration(%q) succeeded, want range error", s)
		}
	}
}

func TestSecurityValidateLocalIPRejectsIPv4MappedForm(t *testing.T) {
	f := NewDefault()
	f.Server.LocalIP = "127.0.42.1"
	f.Clients = []ClientConfig{{
		Name:      "alice",
		LocalIP:   "::ffff:127.0.42.2",
		PublicKey: "umbralink-key-v1:ed25519+ml-dsa-65:AAAA",
		CreatedAt: time.Now(),
	}}

	if err := f.Validate(); err == nil {
		t.Fatal("IPv4-mapped IPv6 local-ip was accepted")
	}
}

func TestSecurityValidateRejectsDuplicateOwnerPortAcrossServices(t *testing.T) {
	f := NewDefault()
	f.Services = []ServiceConfig{
		{Name: "a", Owner: "server", Ports: []ServicePortConfig{{Port: 8080, Protocol: "tcp"}}},
		{Name: "b", Owner: "server", Ports: []ServicePortConfig{{Port: 8080, Protocol: "tcp"}}},
	}

	if err := f.Validate(); err == nil {
		t.Fatal("duplicate owner/port/proto across services was accepted")
	}
}
