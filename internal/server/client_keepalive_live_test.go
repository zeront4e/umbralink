package server

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strconv"
	"testing"
	"time"

	umbralclient "github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/security"
)

// startKeepAliveTestServer starts a live server with one registered client
// ("alice") and returns everything needed to dial it.
func startKeepAliveTestServer(t *testing.T) (*Server, *config.File, security.KeyPair) {
	t.Helper()

	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatalf("generate key: %v", err)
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

	return s, cfg, kp
}

// dialKeepAliveClient connects alice to the live test server, retrying while
// the server goroutine is still binding.
func dialKeepAliveClient(t *testing.T, cfg *config.File, kp security.KeyPair, idle time.Duration) *umbralclient.Client {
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
		Identity: &umbralclient.Identity{Name: "alice", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
		// The idle watchdog starts with the session.
		IdleTimeout: idle,
	})

	deadline := time.Now().Add(10 * time.Second)

	for {
		err := cl.Connect(context.Background())

		if err == nil {
			return cl
		}

		if time.Now().After(deadline) {
			t.Fatalf("Connect never succeeded; last error: %v", err)
		}

		time.Sleep(100 * time.Millisecond)
	}
}

// dropAliceSession closes alice's server-side session, simulating a network
// drop (the client sees the session end).
func dropAliceSession(t *testing.T, s *Server) {
	t.Helper()

	s.state.mu.RLock()

	sess := s.state.live["alice"]

	s.state.mu.RUnlock()

	if sess == nil {
		t.Fatal("alice has no live session to drop")
	}

	sess.close()
}

// TestClientIdleDisconnectLive proves the idle watchdog closes a real session
// (the server sees the client go away), with the idle reason recorded.
func TestClientIdleDisconnectLive(t *testing.T) {
	s, cfg, kp := startKeepAliveTestServer(t)

	cl := dialKeepAliveClient(t, cfg, kp, 250*time.Millisecond)

	t.Cleanup(cl.Close)

	select {
	case <-cl.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("idle session was never closed")
	}

	if !errors.Is(cl.CloseError(), umbralclient.ErrIdleTimeout) {
		t.Fatalf("CloseError = %v, want ErrIdleTimeout", cl.CloseError())
	}

	// The server must have released the session.
	deadline := time.Now().Add(5 * time.Second)

	for {
		s.state.mu.RLock()

		_, live := s.state.live["alice"]

		s.state.mu.RUnlock()

		if !live {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("server still has the idle client's session")
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// TestKeeperReconnectsLive is the end-to-end keep-alive test: the server drops
// the session (as a mobile network change would), and the keeper reconnects
// without the user doing anything.
func TestKeeperReconnectsLive(t *testing.T) {
	s, cfg, kp := startKeepAliveTestServer(t)

	initial := dialKeepAliveClient(t, cfg, kp, 0)

	t.Cleanup(initial.Close)

	connected := make(chan *umbralclient.Client, 4)

	k := umbralclient.NewKeeper(umbralclient.KeeperOptions{
		Dial: func(ctx context.Context) (*umbralclient.Client, error) {
			tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

			if err != nil {
				return nil, err
			}

			host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)

			port, _ := strconv.Atoi(portStr)

			cl := umbralclient.New(umbralclient.Options{
				Host:     host,
				Port:     port,
				Identity: &umbralclient.Identity{Name: "alice", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
				TLS:      tlsCfg,
				Logger:   log.New(io.Discard, "", 0),
			})

			if err := cl.Connect(ctx); err != nil {
				return nil, err
			}

			return cl, nil
		},
		KeepAlive:     func() bool { return true },
		IdleTimeout:   func() time.Duration { return 0 },
		MaxRetryDelay: func() time.Duration { return time.Second },
		Callbacks: umbralclient.KeeperCallbacks{
			OnConnected: func(cl *umbralclient.Client) { connected <- cl },
		},
		Logger: log.New(io.Discard, "", 0),
	})

	t.Cleanup(k.Stop)

	k.Attach(initial)

	dropAliceSession(t, s)

	select {
	case cl := <-connected:
		if cl == nil {
			t.Fatal("reconnect returned nil client")
		}

		t.Cleanup(cl.Close)
	case <-time.After(15 * time.Second):
		t.Fatal("keeper never reconnected after the server dropped the session")
	}

	// The reconnected session is registered on the server again.
	deadline := time.Now().Add(5 * time.Second)

	for {
		s.state.mu.RLock()

		sess := s.state.live["alice"]

		s.state.mu.RUnlock()

		if sess != nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("server did not register the reconnected session")
		}

		time.Sleep(50 * time.Millisecond)
	}
}
