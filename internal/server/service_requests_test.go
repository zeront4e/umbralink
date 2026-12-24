package server

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

func TestServiceRequestStoreSyncStatusAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ServiceRequestFileName)

	cfg := config.NewDefault()
	cfg.Clients = []config.ClientConfig{{Name: "alice", LocalIP: "127.0.42.2"}}
	cfg.Services = []config.ServiceConfig{{
		Name:  "existing",
		Owner: "alice",
		Ports: []config.ServicePortConfig{{Port: 4200, Protocol: "tcp"}},
	}}

	store := newServiceRequestStore(path, nil)
	now := time.Now()

	services := []protocol.Service{
		{Name: "existing", Ports: []protocol.ServicePort{{Port: 4200, Protocol: "tcp"}}},
		{Name: "web", Description: "site", HTTP: true, Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}}},
		{Name: "conflict", Ports: []protocol.ServicePort{{Port: 4200, Protocol: "tcp"}}},
	}

	store.SyncOwner("alice", services, cfg, now)

	if store.Has("alice", "existing") {
		t.Fatal("already configured service was stored as a request")
	}

	req, ok := store.Get("alice", "web")

	if !ok || req.Description != "site" || !req.HTTP || len(req.Ports) != 1 || req.Ports[0].Port != 8080 {
		t.Fatalf("web request = %+v, ok=%v", req, ok)
	}

	if !store.Has("alice", "conflict") {
		t.Fatal("conflicting announcement was not stored")
	}

	s := &Server{serviceRequests: store}
	states := s.serviceConfigStates("alice", services, cfg)

	want := map[string]string{
		"existing": protocol.ServiceConfigAllowed,
		"web":      protocol.ServiceConfigPending,
		"conflict": protocol.ServiceConfigConflict,
	}

	for _, st := range states {
		if want[st.Name] != st.State {
			t.Fatalf("state %q = %q, want %q", st.Name, st.State, want[st.Name])
		}

		if st.Name == "conflict" && !strings.Contains(st.Detail, "4200/tcp") {
			t.Fatalf("conflict detail = %q, want port mentioned", st.Detail)
		}
	}

	if reason := servicePortConflict(cfg, "alice", "conflict", services[2].Ports); !strings.Contains(reason, "4200/tcp") {
		t.Fatalf("servicePortConflict = %q", reason)
	}

	store.Flush()

	loaded := newServiceRequestStore(path, nil)

	if !loaded.Has("alice", "web") || !loaded.Has("alice", "conflict") || loaded.Has("alice", "existing") {
		t.Fatalf("persisted requests wrong: %+v", loaded.List())
	}

	loaded.Remove("alice", "web")

	if loaded.Has("alice", "web") {
		t.Fatal("removed request still present")
	}

	// A new announcement recreates the request after rejection.
	loaded.SyncOwner("alice", services, cfg, now.Add(time.Minute))

	if !loaded.Has("alice", "web") {
		t.Fatal("re-announcement did not recreate the request")
	}

	// Configuring the service satisfies the request.
	cfg.Services = append(cfg.Services, config.ServiceConfig{
		Name:  "web",
		Owner: "alice",
		HTTP:  true,
		Ports: []config.ServicePortConfig{{Port: 8080, Protocol: "tcp"}},
	})

	if !loaded.RemoveSatisfied(cfg) {
		t.Fatal("RemoveSatisfied reported no change")
	}

	if loaded.Has("alice", "web") {
		t.Fatal("satisfied request was not removed")
	}
}
