package server

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	umbralclient "github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/security"
)

// freeUDPPort returns a localhost UDP port that is very likely free.
func freeUDPPort(t *testing.T) int {
	t.Helper()

	ln, err := net.ListenPacket("udp", "127.0.0.1:0")

	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}

	defer ln.Close()

	return ln.LocalAddr().(*net.UDPAddr).Port
}

// TestPendingApprovalResultDelivered dials a live server with an
// unregistered key and asserts the client receives the AwaitingApproval
// auth result (rather than losing it to the session teardown). Regression
// test: closing the WebTransport session with an error before the client
// read the result made Connect fail with "read auth result: session closed".
func TestPendingApprovalResultDelivered(t *testing.T) {
	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))

	token, err := config.NewJoinToken()
	if err != nil {
		t.Fatalf("join token: %v", err)
	}

	cfg.Server.JoinPath = token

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

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)

	port, _ := strconv.Atoi(portStr)

	tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

	if err != nil {
		t.Fatalf("client tls: %v", err)
	}

	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Path:     cfg.Server.EffectiveJoinPath(),
		Identity: &umbralclient.Identity{Name: "alice", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Logger:   log.New(io.Discard, "", 0),
	})

	// Retry: the server goroutine may still be binding when the first dial
	// lands.
	err = nil

	deadline := time.Now().Add(10 * time.Second)

	for {
		err = cl.Connect(context.Background())

		if errors.Is(err, umbralclient.ErrAwaitingApproval) {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("Connect never returned ErrAwaitingApproval. Last error: %v", err)
		}

		time.Sleep(100 * time.Millisecond)
	}

	fp := security.PublicKeyFingerprint(kp.PublicKey)
	kid := security.ShortKeyID(fp)

	if !strings.Contains(err.Error(), "key-id "+kid) {
		t.Fatalf("Connect error %q does not contain %q", err, "key-id "+kid)
	}

	req, ok := s.joinStore.Get(fp)

	if !ok {
		t.Fatalf("join request not recorded for %s", kid)
	}

	if req.Name != "alice" {
		t.Fatalf("join request name = %q, want alice", req.Name)
	}
}
