package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testRegistry(t *testing.T) *Registry {
	t.Helper()

	reg := NewRegistry()

	RegisterStatusAction(reg, func(context.Context) (GetStatusResponse, error) {
		return GetStatusResponse{
			Instance: InstanceInfo{Kind: InstanceClient, Name: "alice"},
			Version:  VersionInfo{Version: "test"},
			Client: &ClientStatus{
				Connection: ConnectionStatus{State: ConnectionDisconnected},
				Servers:    []ServerSummary{},
				Peers:      []PeerSummary{},
			},
		}, nil
	})

	type echoRequest struct {
		Name string `json:"name"`
	}

	type echoResponse struct {
		Greeting string `json:"greeting"`
	}

	Register(reg, ActionSpec[echoRequest, echoResponse]{
		Name:    "create-echo",
		Summary: "Test action.",
		Handle: func(_ context.Context, req *echoRequest) (*echoResponse, error) {
			if req.Name == "" {
				return nil, Unprocessable("missing_name", "name is required")
			}

			return &echoResponse{Greeting: "hello " + req.Name}, nil
		},
	})

	return reg
}

func newTestManager(t *testing.T, reg *Registry) (*Manager, string) {
	t.Helper()

	dir := t.TempDir()

	mgr, err := OpenManager(ManagerOptions{
		StorePath: filepath.Join(dir, "http-api.json"),
		LogPath:   filepath.Join(dir, "access.jsonl"),
		Registry:  reg,
		Version:   "test",
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(mgr.Close)

	return mgr, dir
}

func request(t *testing.T, client *http.Client, url, token, method, body, contentType string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequest(method, url, strings.NewReader(body))

	if err != nil {
		t.Fatal(err)
	}

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := client.Do(req)

	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)

	return resp, data
}

func TestGetStatusAuthErrorsAndLogs(t *testing.T) {
	mgr, dir := newTestManager(t, testRegistry(t))

	created, err := mgr.AddToken("automation")

	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(mgr.ServeHTTP))

	defer ts.Close()

	statusURL := ts.URL + ActionPath("get-status")

	resp, _ := request(t, ts.Client(), statusURL, "", http.MethodPost, "", "")

	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("missing token: status=%d challenge=%q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	resp, body := request(t, ts.Client(), statusURL, "ulapi_v1_wrong", http.MethodPost, "", "")

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: status=%d body=%s", resp.StatusCode, body)
	}

	resp, body = request(t, ts.Client(), statusURL, created.Token, http.MethodPost, "", "")

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get-status: status=%d body=%s", resp.StatusCode, body)
	}

	var got GetStatusResponse

	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}

	if got.Instance.Kind != InstanceClient || got.Instance.Name != "alice" || got.Client == nil || got.Server != nil {
		t.Fatalf("unexpected status: %+v", got)
	}

	if got.GeneratedAt.IsZero() {
		t.Fatal("generatedAt was not populated")
	}

	// Authenticated unknown action is 404; unauthenticated unknown action is
	// still 401 so callers cannot enumerate actions.
	resp, _ = request(t, ts.Client(), ts.URL+ActionPath("get-nope"), created.Token, http.MethodPost, "", "")

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown action: status=%d", resp.StatusCode)
	}

	resp, _ = request(t, ts.Client(), ts.URL+ActionPath("get-nope"), "", http.MethodPost, "", "")

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated unknown action: status=%d", resp.StatusCode)
	}

	resp, _ = request(t, ts.Client(), statusURL, created.Token, http.MethodGet, "", "")

	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
		t.Fatalf("GET action: status=%d allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}

	entries := mgr.Logs("", 100)

	if len(entries) < 4 {
		t.Fatalf("expected access log entries, got %d", len(entries))
	}

	foundAttributed := false

	for _, e := range entries {
		if e.TokenID == created.ID {
			foundAttributed = true
		}
	}

	if !foundAttributed {
		t.Fatal("access log has no entry attributed to the token")
	}

	if err := mgr.RevokeToken(created.ID); err != nil {
		t.Fatal(err)
	}

	resp, _ = request(t, ts.Client(), statusURL, created.Token, http.MethodPost, "", "")

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token was accepted: status=%d", resp.StatusCode)
	}

	// Neither the state file nor the access log may contain the secret.
	stateFile, _ := os.ReadFile(filepath.Join(dir, "http-api.json"))

	logFile, _ := os.ReadFile(filepath.Join(dir, "access.jsonl"))

	for _, data := range [][]byte{stateFile, logFile} {
		if bytes.Contains(data, []byte(created.Token)) {
			t.Fatal("token secret was persisted in plaintext")
		}
	}
}

func TestTypedActionDecodeValidation(t *testing.T) {
	mgr, _ := newTestManager(t, testRegistry(t))

	created, _ := mgr.AddToken("tests")

	ts := httptest.NewServer(http.HandlerFunc(mgr.ServeHTTP))

	defer ts.Close()

	url := ts.URL + ActionPath("create-echo")

	cases := []struct {
		name        string
		body        string
		contentType string
		status      int
	}{
		{"empty body is required", "", "", http.StatusBadRequest},
		{"unknown field", `{"name":"x","extra":true}`, "application/json", http.StatusBadRequest},
		{"trailing json", `{"name":"x"} {}`, "application/json", http.StatusBadRequest},
		{"wrong content type", `{"name":"x"}`, "text/plain", http.StatusUnsupportedMediaType},
		{"semantic validation", `{"name":""}`, "application/json", http.StatusUnprocessableEntity},
		{"success", `{"name":"x"}`, "application/json; charset=utf-8", http.StatusOK},
	}

	for _, tc := range cases {
		resp, body := request(t, ts.Client(), url, created.Token, http.MethodPost, tc.body, tc.contentType)

		if resp.StatusCode != tc.status {
			t.Errorf("%s: status=%d want=%d body=%s", tc.name, resp.StatusCode, tc.status, body)
		}

		if tc.status >= 400 && resp.Header.Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: content type=%q", tc.name, resp.Header.Get("Content-Type"))
		}
	}
}

func TestDocsAndOpenAPI(t *testing.T) {
	mgr, _ := newTestManager(t, testRegistry(t))

	ts := httptest.NewServer(http.HandlerFunc(mgr.ServeHTTP))

	defer ts.Close()

	resp, body := request(t, ts.Client(), ts.URL+"/api/docs", "", http.MethodGet, "", "")

	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("swagger-ui-bundle.js")) {
		t.Fatalf("docs page: status=%d", resp.StatusCode)
	}

	resp, body = request(t, ts.Client(), ts.URL+"/api/openapi.json", "", http.MethodGet, "", "")

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("openapi: status=%d", resp.StatusCode)
	}

	var doc map[string]any

	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}

	paths := doc["paths"].(map[string]any)

	for _, name := range []string{"get-status", "create-echo"} {
		op, ok := paths[ActionPath(name)].(map[string]any)["post"].(map[string]any)

		if !ok {
			t.Fatalf("missing POST operation for %s", name)
		}

		if strings.TrimSpace(op["summary"].(string)) == "" {
			t.Fatalf("operation %s has no summary", name)
		}
	}

	components := doc["components"].(map[string]any)["schemas"].(map[string]any)

	for _, name := range []string{"GetStatusResponse", "Service", "ServicePort", "Problem", "echoRequest", "echoResponse"} {
		if _, ok := components[name]; !ok {
			t.Errorf("OpenAPI schema %s is missing", name)
		}
	}

	// Swagger assets are embedded and require no network.
	resp, _ = request(t, ts.Client(), ts.URL+"/api/docs/swagger-ui.css", "", http.MethodGet, "", "")

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swagger css: status=%d", resp.StatusCode)
	}
}

func TestStoreRejectsInvalidSettingsAndPersists(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "http-api.json")

	store, err := OpenStore(path)

	if err != nil {
		t.Fatal(err)
	}

	if err := store.SetSettings(Settings{Enabled: true, ListenAddress: "not-an-ip", Port: 8008}); err == nil {
		t.Fatal("invalid interface accepted")
	}

	if err := store.SetSettings(Settings{Enabled: true, ListenAddress: "127.0.0.1", Port: 70000}); err == nil {
		t.Fatal("invalid port accepted")
	}

	if err := store.SetSettings(Settings{Enabled: true, ListenAddress: "127.0.0.1", Port: 8008}); err != nil {
		t.Fatal(err)
	}

	tok, err := store.AddToken("saved")

	if err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenStore(path)

	if err != nil {
		t.Fatal(err)
	}

	if got := reopened.SnapshotSettings(); !got.Enabled || got.Port != 8008 {
		t.Fatalf("settings not persisted: %+v", got)
	}

	if _, ok := reopened.Authenticate(tok.Token); !ok {
		t.Fatal("token did not survive reopen")
	}

	if err := reopened.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}

	if _, ok := reopened.Authenticate(tok.Token); ok {
		t.Fatal("revoked token still authenticates")
	}

	corrupt := filepath.Join(dir, "corrupt.json")

	if err := os.WriteFile(corrupt, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := OpenStore(corrupt); err == nil {
		t.Fatal("corrupt state was accepted instead of failing closed")
	}

	if data, _ := os.ReadFile(corrupt); string(data) != "not json" {
		t.Fatal("corrupt state file was overwritten")
	}
}

func TestManagerAppliesLiveListener(t *testing.T) {
	mgr, _ := newTestManager(t, testRegistry(t))

	created, _ := mgr.AddToken("live")

	ln, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	port := ln.Addr().(*net.TCPAddr).Port

	_ = ln.Close()

	if err := mgr.Apply(Settings{Enabled: true, ListenAddress: "127.0.0.1", Port: port}); err != nil {
		t.Fatal(err)
	}

	st := mgr.Status()

	if !st.Running || st.URL == "" || st.ListenError != "" {
		t.Fatalf("listener did not start: %+v", st)
	}

	resp, body := request(t, http.DefaultClient, st.URL+ActionPath("get-status"), created.Token, http.MethodPost, "", "")

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live API call: status=%d body=%s", resp.StatusCode, body)
	}

	if err := mgr.Apply(Settings{Enabled: false, ListenAddress: "127.0.0.1", Port: port}); err != nil {
		t.Fatal(err)
	}

	if st := mgr.Status(); st.Running {
		t.Fatalf("listener still running after disable: %+v", st)
	}
}

func TestAccessLogIsBoundedAndFiltered(t *testing.T) {
	log := OpenAccessLog("")

	id := "token-a"

	now := time.Now()

	for i := 0; i < accessLogCapacity+10; i++ {
		entry := AccessEntry{Time: now.Add(time.Duration(i) * time.Second), Endpoint: "/x", Status: 200, TokenID: id}

		if i%2 == 0 {
			entry.TokenID = ""
		}

		log.Append(entry)
	}

	if got := len(log.Query("", accessLogCapacity+100)); got != MaxAccessLogLimit {
		t.Fatalf("query limit=%d want=%d", got, MaxAccessLogLimit)
	}

	onlyA := log.Query(id, 10)

	for _, e := range onlyA {
		if e.TokenID != id {
			t.Fatalf("filter leaked entry: %+v", e)
		}
	}
}
