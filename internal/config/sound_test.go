package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

func TestValidateSound(t *testing.T) {
	if err := ValidateSound(""); err != nil {
		t.Fatalf("empty sound should be valid: %v", err)
	}

	if err := ValidateSound("not base64!"); err == nil {
		t.Fatal("invalid base64 accepted")
	}

	if err := ValidateSound(base64.StdEncoding.EncodeToString([]byte("not a sound"))); err == nil {
		t.Fatal("invalid sound accepted")
	}

	for _, name := range []string{"tone.wav", "tone.ogg", "tone.mp3"} {
		data, err := os.ReadFile(filepath.Join("..", "notify", "testdata", name))

		if err != nil {
			t.Fatal(err)
		}

		if err := ValidateSound(base64.StdEncoding.EncodeToString(data)); err != nil {
			t.Fatalf("%s rejected: %v", name, err)
		}
	}
}

func TestServiceConfigRejectsInvalidSound(t *testing.T) {
	f := NewDefault()
	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	f.Clients = []ClientConfig{{Name: "alice", LocalIP: "127.0.42.2", PublicKey: security.EncodePublicKey(kp.PublicKey), CreatedAt: time.Now()}}
	f.Services = []ServiceConfig{{
		Name:   "svc",
		Owner:  "alice",
		Sound:  base64.StdEncoding.EncodeToString([]byte("bad")),
		Ports:  []ServicePortConfig{{Port: 80, Protocol: "tcp"}},
		Access: Access{All: true},
	}}

	if err := f.Validate(); err == nil {
		t.Fatal("service with invalid sound accepted")
	}
}
