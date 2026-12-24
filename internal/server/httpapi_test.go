package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/protocol"
)

func TestHTTPAPIStatusServerSnapshot(t *testing.T) {
	cfg := config.NewDefault()

	cfg.Clients = []config.ClientConfig{
		{Name: "alice", LocalIP: "127.0.42.2"},
		{Name: "bob", LocalIP: "127.0.42.3"},
	}

	cfg.Services = []config.ServiceConfig{
		{Name: "web", Owner: "server", HTTP: true, Ports: []config.ServicePortConfig{{Port: 8080, Protocol: "tcp"}}},
		{Name: "ssh", Owner: "alice", Ports: []config.ServicePortConfig{{Port: 22, Protocol: "tcp"}}},
	}

	s := &Server{
		state: state{cfg: cfg, live: map[string]*session{"alice": nil}, announced: map[string][]protocol.Service{}},
	}

	s.statusCache = map[string]serviceStatusEntry{
		"server\x00web": {status: protocol.ServiceStatus{Peer: "server", Service: "web", Reachable: true}, sentAt: time.Now()},
		"alice\x00ssh":  {status: protocol.ServiceStatus{Peer: "alice", Service: "ssh", Reachable: false}, sentAt: time.Now()},
	}

	got, err := s.httpAPIStatus(context.Background())

	if err != nil {
		t.Fatal(err)
	}

	if got.Instance.Kind != httpapi.InstanceServer || got.Server == nil || got.Client != nil {
		t.Fatalf("unexpected role payload: %+v", got)
	}

	if len(got.Server.Clients) != 2 {
		t.Fatalf("clients=%d want=2", len(got.Server.Clients))
	}

	byName := map[string]httpapi.ClientSummary{}

	for _, c := range got.Server.Clients {
		byName[c.Name] = c
	}

	if !byName["alice"].Connected || len(byName["alice"].Services) != 1 || byName["alice"].Services[0].Reachability != httpapi.ReachabilityUnreachable {
		t.Fatalf("alice snapshot wrong: %+v", byName["alice"])
	}

	if byName["bob"].Connected || byName["bob"].Services == nil || len(byName["bob"].Services) != 0 {
		t.Fatalf("bob snapshot wrong: %+v", byName["bob"])
	}

	if len(got.Server.Services) != 1 || got.Server.Services[0].Name != "web" || got.Server.Services[0].Reachability != httpapi.ReachabilityReachable {
		t.Fatalf("server services wrong: %+v", got.Server.Services)
	}

	if got.Server.Services[0].Ports[0].Protocol != httpapi.ProtocolTCP || got.Server.Services[0].Ports[0].Port != 8080 {
		t.Fatalf("ports not mapped: %+v", got.Server.Services[0].Ports)
	}
}

func TestServerInitializesHTTPAPIManagerWithConfigPath(t *testing.T) {
	dir := t.TempDir()

	s := newWebUITestServer(t, dir, Options{})

	if s.httpAPI == nil || s.httpAPIErr != nil {
		t.Fatalf("HTTP API manager not initialized: mgr=%v err=%v", s.httpAPI, s.httpAPIErr)
	}

	if st := s.httpAPI.Status(); st.Settings.Enabled || !st.LoopbackOnly {
		t.Fatalf("default API status wrong: %+v", st)
	}
}

func TestWebUIHTTPAPIManagementEndpoints(t *testing.T) {
	s := newWebUITestServer(t, t.TempDir(), Options{})

	base := s.WebUIURL()

	do := func(method, path, body string, csrf bool) (int, map[string]any) {
		t.Helper()

		req, err := http.NewRequest(method, base+path, bytes.NewBufferString(body))

		if err != nil {
			t.Fatal(err)
		}

		req.SetBasicAuth(testWebUIUser, testWebUIPass)

		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}

		if csrf {
			req.Header.Set(webuiCSRFHeader, "umbralink")
		}

		resp, err := http.DefaultClient.Do(req)

		if err != nil {
			t.Fatal(err)
		}

		defer resp.Body.Close()

		data, _ := io.ReadAll(resp.Body)

		var decoded map[string]any

		_ = json.Unmarshal(data, &decoded)

		return resp.StatusCode, decoded
	}

	code, state := do(http.MethodGet, "/api/http-api", "", false)

	if code != http.StatusOK || state["status"] == nil || state["tokens"] == nil {
		t.Fatalf("GET state: code=%d body=%v", code, state)
	}

	if code, _ := do(http.MethodPost, "/api/http-api/tokens", `{"label":"x"}`, false); code != http.StatusForbidden {
		t.Fatalf("token create without CSRF: code=%d", code)
	}

	code, created := do(http.MethodPost, "/api/http-api/tokens", `{"label":"automation"}`, true)

	if code != http.StatusOK {
		t.Fatalf("token create: code=%d body=%v", code, created)
	}

	tok, _ := created["token"].(map[string]any)

	secret, _ := tok["token"].(string)

	id, _ := tok["id"].(string)

	if secret == "" || id == "" {
		t.Fatalf("token response incomplete: %v", created)
	}

	// The state response inside the creation result must not echo the secret.
	if _, leaked := created["state"].(map[string]any)["token"]; leaked {
		t.Fatal("secret leaked in state")
	}

	code, logData := do(http.MethodGet, "/api/http-api/logs?tokenId="+id, "", false)

	if code != http.StatusOK || logData["entries"] == nil {
		t.Fatalf("logs: code=%d body=%v", code, logData)
	}

	code, revoked := do(http.MethodPost, "/api/http-api/tokens/revoke", `{"id":"`+id+`"}`, true)

	if code != http.StatusOK {
		t.Fatalf("revoke: code=%d body=%v", code, revoked)
	}

	if toks, _ := revoked["tokens"].([]any); len(toks) != 0 {
		t.Fatalf("token still listed after revoke: %v", revoked["tokens"])
	}

	code, _ = do(http.MethodPost, "/api/http-api/settings", `{"enabled":true,"listenAddress":"127.0.0.1","port":0}`, true)

	if code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid settings: code=%d want=422", code)
	}
}
