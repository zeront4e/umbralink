package server

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

func webuiPostJSON(t *testing.T, s *Server, path string, v any) (int, string) {
	t.Helper()

	body, err := json.Marshal(v)

	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", s.WebUIURL()+path, strings.NewReader(string(body)))

	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webuiCSRFHeader, "umbralink")
	req.SetBasicAuth(testWebUIUser, testWebUIPass)

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}

	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(data)
}

// recordJoinRequest adds a pending request for a fresh key under name and
// returns the keypair and the signed auth.
func recordJoinRequest(t *testing.T, s *Server, name string) (security.KeyPair, protocol.Auth) {
	t.Helper()

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	auth := makeJoinAuth(t, kp, name)

	if s.joinStore.Record(auth, "10.0.0.1:1000", time.Hour) == nil {
		t.Fatalf("record join request for %q", name)
	}

	return kp, auth
}

type joinListRequest struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
}

// getJoinRequests fetches and decodes the pending join request list.
func getJoinRequests(t *testing.T, s *Server) []joinListRequest {
	t.Helper()

	code, body := webuiGet(t, s, "/api/join-requests", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/join-requests: code=%d body=%.200q", code, body)
	}

	var list struct {
		Requests []joinListRequest `json:"join-requests"`
	}

	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode join requests: %v (body %.200q)", err, body)
	}

	return list.Requests
}

func fingerprintOf(reqs []joinListRequest, name string) string {
	for _, r := range reqs {
		if r.Name == name {
			return r.Fingerprint
		}
	}

	return ""
}

func TestWebUIJoinRequestApprove(t *testing.T) {
	dir := t.TempDir()

	s := newWebUITestServer(t, dir, Options{})

	// Record a request; it must show up in the list with its key id.
	kp, auth := recordJoinRequest(t, s, "alice")

	fp := security.PublicKeyFingerprint(kp.PublicKey)

	if got := fingerprintOf(getJoinRequests(t, s), "alice"); got != fp {
		t.Fatalf("alice fingerprint in list = %q, want %q", got, fp)
	}

	code, body := webuiGet(t, s, "/api/join-requests", "", "")

	if !strings.Contains(body, security.ShortKeyID(fp)) || !strings.Contains(body, auth.PublicKey) {
		t.Fatalf("list missing key-id/public key: %.300q", body)
	}

	// Approve with an explicit IP.
	code, body = webuiPostJSON(t, s, "/api/join-requests/approve", map[string]string{
		"fingerprint": fp,
		"ip":          "127.0.42.7",
	})

	if code != http.StatusOK || !strings.Contains(body, "127.0.42.7") {
		t.Fatalf("approve: code=%d body=%.200q", code, body)
	}

	// The config file on disk now contains the client.
	f, err := config.LoadFile(s.opts.ConfigPath)

	if err != nil {
		t.Fatalf("load config after approve: %v", err)
	}

	c := f.ClientByName("alice")

	if c == nil || c.LocalIP != "127.0.42.7" || c.PublicKey != auth.PublicKey {
		t.Fatalf("config after approve: %+v", c)
	}

	// And the live config was reloaded.
	if c := s.snapshot().ClientByName("alice"); c == nil || c.LocalIP != "127.0.42.7" {
		t.Fatalf("active config after approve: %+v", c)
	}

	// The request is gone.
	if got := getJoinRequests(t, s); len(got) != 0 {
		t.Fatalf("list after approve = %+v, want empty", got)
	}

	// A second request without an explicit IP gets the next free IP.
	recordJoinRequest(t, s, "bob")

	bobFP := fingerprintOf(getJoinRequests(t, s), "bob")

	if bobFP == "" {
		t.Fatal("bob not in join request list")
	}

	code, body = webuiPostJSON(t, s, "/api/join-requests/approve", map[string]string{
		"fingerprint": bobFP,
	})

	if code != http.StatusOK || !strings.Contains(body, "127.0.42.2") {
		t.Fatalf("approve bob (auto IP): code=%d body=%.200q", code, body)
	}

	if c := s.snapshot().ClientByName("bob"); c == nil || c.LocalIP != "127.0.42.2" {
		t.Fatalf("bob not registered with auto IP: %+v", c)
	}

	// Rejecting a request removes it without touching the config.
	recordJoinRequest(t, s, "carol")

	carolFP := fingerprintOf(getJoinRequests(t, s), "carol")

	if carolFP == "" {
		t.Fatal("carol not in join request list")
	}

	code, body = webuiPostJSON(t, s, "/api/join-requests/reject", map[string]string{
		"fingerprint": carolFP,
	})

	if code != http.StatusOK {
		t.Fatalf("reject: code=%d body=%.200q", code, body)
	}

	if got := getJoinRequests(t, s); len(got) != 0 {
		t.Fatalf("list after reject = %+v, want empty", got)
	}

	if c := s.snapshot().ClientByName("carol"); c != nil {
		t.Fatalf("rejected client was registered: %+v", c)
	}

	// Approving an unknown fingerprint is a 404.
	code, _ = webuiPostJSON(t, s, "/api/join-requests/approve", map[string]string{
		"fingerprint": strings.Repeat("A", 44),
	})

	if code != http.StatusNotFound {
		t.Fatalf("approve unknown: want 404, got %d", code)
	}
}

func TestWebUIStatusJoinEndpoint(t *testing.T) {
	dir := t.TempDir()

	secretPath := filepath.Join(dir, "secret.txt")

	s := newWebUITestServer(t, dir, Options{WebUISecretPath: secretPath})

	// Unauthenticated: the request is refused and the join path never leaks.
	code, body := webuiGetNoAuth(t, s, "/api/status")

	if code != http.StatusUnauthorized || strings.Contains(body, "join-endpoint") {
		t.Fatalf("unauthenticated status: code=%d body=%.300q", code, body)
	}

	// With a password set, the authenticated status includes the endpoint.
	writeSecretHash(t, secretPath, "s3cr3t")

	code, body = webuiGet(t, s, "/api/status", "alice", "s3cr3t")

	if code != http.StatusOK || !strings.Contains(body, `"join-endpoint":""`) {
		t.Fatalf("authenticated status without join path: code=%d body=%.300q", code, body)
	}

	// Setting join-path exposes the endpoint.
	if code := webuiPostConfig(t, s, "server:\n  name: srv\n  join-path: abcdefgh23456789\n", "alice", "s3cr3t"); code != http.StatusOK {
		t.Fatalf("POST config with join-path: got %d", code)
	}

	code, body = webuiGet(t, s, "/api/status", "alice", "s3cr3t")

	if code != http.StatusOK || !strings.Contains(body, `"join-endpoint":"https://`) ||
		!strings.Contains(body, "/umbralink/abcdefgh23456789") {
		t.Fatalf("status with join path: code=%d body=%.300q", code, body)
	}
}
