package server

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	umbralclient "github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

type notifyCallback func(protocol.ServiceNotification)

func dialNotificationTestClient(t *testing.T, cfg *config.File, name string, kp security.KeyPair, on notifyCallback) *umbralclient.Client {
	t.Helper()

	tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

	if err != nil {
		t.Fatalf("client tls: %v", err)
	}

	host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)
	port, _ := strconv.Atoi(portStr)

	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Identity: &umbralclient.Identity{Name: name, CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
		Callbacks: umbralclient.Callbacks{
			OnServiceNotification: on,
		},
	})

	deadline := time.Now().Add(10 * time.Second)

	for {
		err := cl.Connect(context.Background())

		if err == nil {
			return cl
		}

		if time.Now().After(deadline) {
			t.Fatalf("Connect %s never succeeded. Last error: %v", name, err)
		}

		time.Sleep(100 * time.Millisecond)
	}
}

func expectNoNotification(t *testing.T, ch <-chan protocol.ServiceNotification, who string) {
	t.Helper()

	select {
	case n := <-ch:
		t.Fatalf("%s unexpectedly received notification: %+v", who, n)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestServiceNotificationLiveAccessRestrictionAndPayload(t *testing.T) {
	sound, err := os.ReadFile(filepath.Join("..", "notify", "testdata", "tone.wav"))

	if err != nil {
		t.Fatalf("read sound fixture: %v", err)
	}

	const iconB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))

	names := []string{"alice", "bob", "carol", "dave"}
	ips := map[string]string{"alice": "127.0.42.2", "bob": "127.0.42.3", "carol": "127.0.42.4", "dave": "127.0.42.5"}
	keys := map[string]security.KeyPair{}

	for _, name := range names {
		kp, err := security.GenerateKeyPair()

		if err != nil {
			t.Fatalf("generate key: %v", err)
		}

		keys[name] = kp
		cfg.Clients = append(cfg.Clients, config.ClientConfig{
			Name:      name,
			LocalIP:   ips[name],
			PublicKey: security.EncodePublicKey(kp.PublicKey),
			CreatedAt: time.Now(),
		})
	}

	soundB64 := base64.StdEncoding.EncodeToString(sound)

	const clickURL = "https://example.com/backup"

	cfg.Services = []config.ServiceConfig{{
		Name:            "service-a",
		Owner:           "alice",
		Icon:            iconB64,
		Sound:           soundB64,
		NotificationURL: clickURL,
		Access:          config.Access{Clients: []string{"bob", "carol"}},
		Ports:           []config.ServicePortConfig{{Port: 8080, Protocol: "tcp"}},
	}}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate config: %v", err)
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

	clients := map[string]*umbralclient.Client{}
	received := map[string]chan protocol.ServiceNotification{}

	for _, name := range names {
		ch := make(chan protocol.ServiceNotification, 8)
		received[name] = ch

		cl := dialNotificationTestClient(t, cfg, name, keys[name], func(n protocol.ServiceNotification) {
			ch <- n
		})

		clients[name] = cl
		t.Cleanup(cl.Close)
	}

	// Wait until the server has published all live sessions before sending.
	deadline := time.Now().Add(5 * time.Second)

	for {
		s.state.mu.RLock()
		live := len(s.state.live)
		s.state.mu.RUnlock()

		if live == len(names) {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("only %d/%d sessions became live", live, len(names))
		}

		time.Sleep(20 * time.Millisecond)
	}

	alice := clients["alice"]

	// Unrestricted broadcast reaches bob + carol (access), not dave (no
	// access) and not alice (the sender).
	if err := alice.SendServiceNotification(context.Background(), protocol.ServiceNotificationRequest{
		Service: "service-a",
		Message: "backup done",
	}); err != nil {
		t.Fatalf("SendServiceNotification: %v", err)
	}

	for _, name := range []string{"bob", "carol"} {
		select {
		case n := <-received[name]:
			if n.Owner != "alice" || n.Service != "service-a" || n.Message != "backup done" ||
				n.Icon != iconB64 || n.Sound != soundB64 || n.NotificationURL != clickURL {
				t.Fatalf("%s got unexpected payload: %+v", name, n)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not receive notification", name)
		}
	}

	expectNoNotification(t, received["dave"], "dave")
	expectNoNotification(t, received["alice"], "alice")

	// Restricted to carol: only carol receives.
	if err := alice.SendServiceNotification(context.Background(), protocol.ServiceNotificationRequest{
		Service:                   "service-a",
		Message:                   "only carol",
		OptionalClientRestriction: []string{"carol"},
	}); err != nil {
		t.Fatalf("restricted SendServiceNotification: %v", err)
	}

	select {
	case n := <-received["carol"]:
		if n.Message != "only carol" {
			t.Fatalf("carol got %q", n.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("carol did not receive restricted notification")
	}

	expectNoNotification(t, received["bob"], "bob")

	// Restricting to a client without access is rejected.
	err = alice.SendServiceNotification(context.Background(), protocol.ServiceNotificationRequest{
		Service:                   "service-a",
		Message:                   "denied",
		OptionalClientRestriction: []string{"dave"},
	})

	var rejected *umbralclient.ServiceNotificationRejectedError

	if !errors.As(err, &rejected) || rejected.Code != protocol.NotificationErrInvalidRestriction {
		t.Fatalf("restriction to unauthorized client: err=%v, want invalid-restriction", err)
	}

	// A service alice does not provide is rejected.
	err = alice.SendServiceNotification(context.Background(), protocol.ServiceNotificationRequest{
		Service: "missing",
		Message: "hello",
	})

	if !errors.As(err, &rejected) || rejected.Code != protocol.NotificationErrServiceNotFound {
		t.Fatalf("unknown service: err=%v, want service-not-found", err)
	}

	// Only alice owns service-a. Bob cannot send a notification for it even
	// though he can access it.
	bob := clients["bob"]
	err = bob.SendServiceNotification(context.Background(), protocol.ServiceNotificationRequest{
		Service: "service-a",
		Message: "spoof",
	})

	if !errors.As(err, &rejected) || rejected.Code != protocol.NotificationErrServiceNotFound {
		t.Fatalf("non-owner send: err=%v, want service-not-found", err)
	}
}
