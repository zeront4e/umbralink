package server

import (
	"context"
	"io"
	"log"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	umbralclient "github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

func TestServiceConfigStatusLiveAnnounceAndAccept(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "configuration.yml")

	cfg := config.NewDefault()
	cfg.Server.Listen = "127.0.0.1:" + strconv.Itoa(freeUDPPort(t))

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	cfg.Clients = []config.ClientConfig{{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now(),
	}}

	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	s, err := New(Options{
		Cfg:         cfg,
		ConfigPath:  cfgPath,
		WebUIListen: "off",
		Logger:      log.New(io.Discard, "", 0),
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Close)

	ctx, cancel := context.WithCancel(context.Background())

	t.Cleanup(cancel)

	go func() { _ = s.Start(ctx) }()

	tlsCfg, err := security.ClientTLSOptionsToConfig(security.ClientTLSOptions{Insecure: true})

	if err != nil {
		t.Fatal(err)
	}

	host, portStr, _ := net.SplitHostPort(cfg.Server.Listen)
	port, _ := strconv.Atoi(portStr)

	statuses := make(chan protocol.ServiceConfigStatus, 16)

	cl := umbralclient.New(umbralclient.Options{
		Host:     host,
		Port:     port,
		Identity: &umbralclient.Identity{Name: "alice", CreatedAt: kp.CreatedAt, PrivKey: kp.PrivateKey, PubKey: kp.PublicKey},
		TLS:      tlsCfg,
		Services: []protocol.Service{{
			Name:  "web",
			HTTP:  true,
			Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}},
		}},
		Logger: log.New(io.Discard, "", 0),
		Callbacks: umbralclient.Callbacks{
			OnServiceConfigStatus: func(st protocol.ServiceConfigStatus) {
				statuses <- st
			},
		},
	})

	deadline := time.Now().Add(10 * time.Second)

	for {
		err := cl.Connect(context.Background())

		if err == nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("Connect: %v", err)
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Cleanup(cl.Close)

	if !cl.ServerSupportsServiceConfigRequests() {
		t.Fatal("server did not advertise service-config-requests capability")
	}

	waitState := func(want string) {
		t.Helper()

		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()

		for {
			select {
			case st := <-statuses:
				for _, svc := range st.Services {
					if svc.Name == "web" && svc.State == want {
						return
					}
				}
			case <-timer.C:
				t.Fatalf("did not receive status %q for web", want)
			}
		}
	}

	waitState(protocol.ServiceConfigPending)

	if !s.serviceRequests.Has("alice", "web") {
		t.Fatal("announcement did not record a service request")
	}

	// Configure the service and reload: the client must receive "allowed" and
	// the pending request must be removed.
	next := *s.snapshot()
	next.Services = append([]config.ServiceConfig(nil), next.Services...)
	next.Services = append(next.Services, config.ServiceConfig{
		Name:   "web",
		Owner:  "alice",
		HTTP:   true,
		Access: config.Access{Clients: []string{"alice"}},
		Ports:  []config.ServicePortConfig{{Port: 8080, Protocol: "tcp"}},
	})

	if err := next.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	s.reload()
	waitState(protocol.ServiceConfigAllowed)

	if s.serviceRequests.Has("alice", "web") {
		t.Fatal("satisfied request still stored after config reload")
	}
}
