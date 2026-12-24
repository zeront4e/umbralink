package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

func TestWebUIServiceRequestsAcceptRejectAndConflict(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	// Register a client in the config so a request can be accepted.
	cur, _, err := s.readConfigForEdit()

	if err != nil {
		t.Fatal(err)
	}

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	cur.Clients = append(cur.Clients, config.ClientConfig{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now(),
	})

	out, err := cur.Marshal()

	if err != nil {
		t.Fatal(err)
	}

	if err := saveConfigAtomic(s.opts.ConfigPath, out); err != nil {
		t.Fatal(err)
	}

	s.reload()

	cfg := s.snapshot()
	web := protocol.Service{
		Name:        "web",
		Description: "site",
		HTTP:        true,
		Ports:       []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}},
	}

	s.serviceRequests.SyncOwner("alice", []protocol.Service{web}, cfg, time.Now())

	code, body := webuiGet(t, s, "/api/service-requests", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET service-requests: %d %s", code, body)
	}

	var list struct {
		Requests []struct {
			Owner    string `json:"owner"`
			Service  string `json:"service"`
			Conflict string `json:"conflict"`
		} `json:"service-requests"`
	}

	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}

	if len(list.Requests) != 1 || list.Requests[0].Owner != "alice" ||
		list.Requests[0].Service != "web" || list.Requests[0].Conflict != "" {
		t.Fatalf("unexpected service requests: %s", body)
	}

	code, body = webuiPostJSON(t, s, "/api/service-requests/accept", map[string]any{
		"owner": "alice", "service": "web",
	})

	if code != http.StatusOK {
		t.Fatalf("accept: %d %s", code, body)
	}

	got := s.snapshot().ServicesForOwner("alice")

	if len(got) != 1 {
		t.Fatalf("accepted services = %+v", got)
	}

	sc := got[0]

	if sc.Name != "web" || !sc.HTTP || sc.Description != "site" || len(sc.Ports) != 1 ||
		sc.Ports[0].Port != 8080 || sc.Sound != "" || sc.NotificationURL != "" ||
		len(sc.Access.Clients) != 1 || sc.Access.Clients[0] != "alice" {
		t.Fatalf("accepted service config = %+v", sc)
	}

	if s.serviceRequests.Has("alice", "web") {
		t.Fatal("accepted request still stored")
	}

	// A new service on an already assigned port conflicts and cannot be accepted.
	other := protocol.Service{Name: "other", Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}}}
	s.serviceRequests.SyncOwner("alice", []protocol.Service{other}, s.snapshot(), time.Now())

	code, body = webuiGet(t, s, "/api/service-requests", "", "")

	if code != http.StatusOK || !strings.Contains(body, "conflict") {
		t.Fatalf("GET conflicting requests: %d %s", code, body)
	}

	code, body = webuiPostJSON(t, s, "/api/service-requests/accept", map[string]any{
		"owner": "alice", "service": "other",
	})

	if code != http.StatusConflict {
		t.Fatalf("conflicting accept: want 409, got %d %s", code, body)
	}

	if !s.serviceRequests.Has("alice", "other") {
		t.Fatal("conflicting request was dropped on refused accept")
	}

	code, body = webuiPostJSON(t, s, "/api/service-requests/reject", map[string]any{
		"owner": "alice", "service": "other",
	})

	if code != http.StatusOK {
		t.Fatalf("reject: %d %s", code, body)
	}

	if s.serviceRequests.Has("alice", "other") {
		t.Fatal("rejected request still stored")
	}
}
