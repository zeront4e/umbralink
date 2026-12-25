package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/security"
)

// The web UI is fail-closed: it only starts when a password file exists.
// Tests therefore run with a fixed admin password unless they explicitly test
// the disabled/no-secret path.
const (
	testWebUIUser = "admin"
	testWebUIPass = "test-webui-password"
)

// newWebUITestServer builds a server with a config file in dir and starts the
// web UI on a random loopback port (the main QUIC listener is not started).
func newWebUITestServer(t *testing.T, dir string, extra Options) *Server {
	t.Helper()

	s := newWebUITestServerOpts(t, dir, extra, "127.0.0.1:0", true)

	if s.WebUIURL() == "" {
		t.Fatal("web UI did not start")
	}

	return s
}

// newWebUITestServerOpts is the low-level helper: withSecret writes the
// default test password file before startWebUI (the UI refuses to start
// without one).
func newWebUITestServerOpts(t *testing.T, dir string, extra Options, listen string, withSecret bool) *Server {
	t.Helper()

	cfgPath := filepath.Join(dir, "configuration.yml")

	cfg := config.NewDefault()

	if err := cfg.Save(cfgPath); err != nil {
		t.Fatalf("save config: %v", err)
	}

	f, err := config.LoadFile(cfgPath)

	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	secretPath := extra.WebUISecretPath

	if secretPath == "" {
		secretPath = filepath.Join(dir, WebuiSecretFileName)
	}

	if withSecret {
		// Respect a password file a test wrote before calling the helper.
		if _, err := os.Stat(secretPath); err != nil {
			writeSecretHash(t, secretPath, testWebUIPass)
		}
	}

	opts := Options{
		Cfg:             f,
		ConfigPath:      cfgPath,
		WebUIListen:     listen,
		WebUISecretPath: secretPath,
		Logger:          log.New(io.Discard, "", 0),
	}

	s, err := New(opts)

	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	t.Cleanup(s.Close)

	s.startWebUI()

	return s
}

// webuiGet performs an authenticated GET as the test admin.
func webuiGet(t *testing.T, s *Server, path string, user, pass string) (int, string) {
	t.Helper()

	if user == "" && pass == "" {
		user, pass = testWebUIUser, testWebUIPass
	}

	return webuiGetOn(t, s.WebUIURL(), path, user, pass)
}

// webuiGetNoAuth performs a GET without credentials.
func webuiGetNoAuth(t *testing.T, s *Server, path string) (int, string) {
	t.Helper()

	return webuiGetOn(t, s.WebUIURL(), path, "", "")
}

// webuiGetOn performs a GET against an explicit base URL.
func webuiGetOn(t *testing.T, base, path, user, pass string) (int, string) {
	t.Helper()

	req, err := http.NewRequest("GET", base+path, nil)

	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if user != "" {
		req.SetBasicAuth(user, pass)
	}

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}

func webuiPostConfig(t *testing.T, s *Server, yaml string, user, pass string) int {
	t.Helper()

	if user == "" && pass == "" {
		user, pass = testWebUIUser, testWebUIPass
	}

	revision := ""

	if code, raw := webuiGet(t, s, "/api/config", user, pass); code == http.StatusOK {
		var got struct {
			Revision string `json:"revision"`
		}

		if json.Unmarshal([]byte(raw), &got) == nil {
			revision = got.Revision
		}
	}

	body, err := json.Marshal(map[string]string{"yaml": yaml, "revision": revision})

	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req, err := http.NewRequest("POST", s.WebUIURL()+"/api/config", strings.NewReader(string(body)))

	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webuiCSRFHeader, "umbralink")

	if user != "" {
		req.SetBasicAuth(user, pass)
	}

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatalf("post config: %v", err)
	}

	defer resp.Body.Close()

	io.Copy(io.Discard, resp.Body)

	return resp.StatusCode
}

// writeSecretHash writes the hex SHA-256 of pass to path (0600), the same
// content "umbralink server webui-secret" produces.
func writeSecretHash(t *testing.T, path, pass string) {
	t.Helper()

	sum := sha256.Sum256([]byte(pass))

	if err := os.WriteFile(path, append([]byte(hex.EncodeToString(sum[:])), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWebUIPageAndConfig(t *testing.T) {
	dir := t.TempDir()

	s := newWebUITestServer(t, dir, Options{})

	// Page is served unauthenticated by default.
	code, body := webuiGet(t, s, "/", "", "")

	if code != http.StatusOK || !strings.Contains(body, "umbralink") {
		t.Fatalf("GET /: code=%d, body=%.80q", code, body)
	}

	code, _ = webuiGet(t, s, "/nope", "", "")

	if code != http.StatusNotFound {
		t.Fatalf("GET /nope: want 404, got %d", code)
	}

	// GET /api/config returns the file contents.
	code, body = webuiGet(t, s, "/api/config", "", "")

	if code != http.StatusOK || !strings.Contains(body, "name: server") {
		t.Fatalf("GET /api/config: code=%d, body=%.80q", code, body)
	}

	// Valid POST updates the file and the active config.
	code = webuiPostConfig(t, s, "server:\n  name: srv2\n  local-ip: 127.0.42.9\n", "", "")

	if code != http.StatusOK {
		t.Fatalf("POST valid config: want 200, got %d", code)
	}

	if s.snapshot().Server.EffectiveName() != "srv2" {
		t.Fatalf("active config not reloaded: name=%q", s.snapshot().Server.EffectiveName())
	}

	data, err := os.ReadFile(s.opts.ConfigPath)

	if err != nil || !strings.Contains(string(data), "srv2") {
		t.Fatalf("config file not updated: %v %q", err, data)
	}

	// Invalid POST is rejected and the file is left untouched.
	before, _ := os.ReadFile(s.opts.ConfigPath)

	code = webuiPostConfig(t, s, "server:\n  local-ip: 8.8.8.8\n", "", "")

	if code != http.StatusUnprocessableEntity {
		t.Fatalf("POST invalid config: want 422, got %d", code)
	}

	after, _ := os.ReadFile(s.opts.ConfigPath)

	if string(before) != string(after) {
		t.Fatal("invalid config still modified the file")
	}

	if s.snapshot().Server.EffectiveName() != "srv2" {
		t.Fatal("invalid config still replaced the active config")
	}

	// Status endpoint reports the server and peers.
	code, body = webuiGet(t, s, "/api/status", "", "")

	if code != http.StatusOK || !strings.Contains(body, "srv2") || !strings.Contains(body, `"peers"`) {
		t.Fatalf("GET /api/status: code=%d, body=%.120q", code, body)
	}
}

func TestWebUISecretRequired(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServerOpts(t, dir, Options{}, "127.0.0.1:0", false)

	// Without a password file the web UI does not listen at all: the admin
	// API is never served unauthenticated.
	if url := s.WebUIURL(); url != "" {
		t.Fatalf("web UI started without a password file: %s", url)
	}
}

func TestWebUIPasswordFile(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret.txt")
	s := newWebUITestServer(t, dir, Options{WebUISecretPath: secretPath})

	// The password is required from the start.
	if code, _ := webuiGetNoAuth(t, s, "/api/status"); code != http.StatusUnauthorized {
		t.Fatalf("no auth: want 401, got %d", code)
	}

	if code, _ := webuiGet(t, s, "/api/status", "alice", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong password: want 401, got %d", code)
	}

	code, _ := webuiGet(t, s, "/api/status", "alice", testWebUIPass)

	if code != http.StatusOK {
		t.Fatalf("correct password: want 200, got %d", code)
	}

	code = webuiPostConfig(t, s, "server:\n  name: srv3\n", "alice", testWebUIPass)

	if code != http.StatusOK {
		t.Fatalf("POST with auth: want 200, got %d", code)
	}

	// Deleting the file fails closed (503), it does not open the UI.
	if err := os.Remove(secretPath); err != nil {
		t.Fatal(err)
	}

	if code, _ := webuiGetNoAuth(t, s, "/api/status"); code != http.StatusServiceUnavailable {
		t.Fatalf("after secret removal: want 503, got %d", code)
	}

	// Restoring a password re-enables the UI without a restart.
	writeSecretHash(t, secretPath, "s3cr3t")

	if code, _ := webuiGet(t, s, "/api/status", "alice", "s3cr3t"); code != http.StatusOK {
		t.Fatalf("after secret restore: want 200, got %d", code)
	}
}

func TestWebUIRefusesNonLoopbackBind(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServerOpts(t, dir, Options{}, "0.0.0.0:0", true)

	// The web UI has no TLS, so a non-loopback bind is refused outright.
	if url := s.WebUIURL(); url != "" {
		t.Fatalf("web UI started on a non-loopback bind: %s", url)
	}
}

func TestWebUIHostAndOriginValidation(t *testing.T) {
	s := newWebUITestServer(t, t.TempDir(), Options{})

	// A DNS-rebinding style Host header (the listener is loopback, the Host
	// is an attacker name) is refused before any handler runs.
	req, err := http.NewRequest("GET", s.WebUIURL()+"/api/status", nil)

	if err != nil {
		t.Fatal(err)
	}

	req.Host = "evil.example:7243"
	req.SetBasicAuth(testWebUIUser, testWebUIPass)

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("rebound Host: want 421, got %d", resp.StatusCode)
	}

	// A loopback host name is accepted.
	req, err = http.NewRequest("GET", s.WebUIURL()+"/api/status", nil)

	if err != nil {
		t.Fatal(err)
	}

	req.Host = "localhost:7243"
	req.SetBasicAuth(testWebUIUser, testWebUIPass)

	resp, err = http.DefaultClient.Do(req)

	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback Host: want 200, got %d", resp.StatusCode)
	}

	// A cross-origin request is refused even with valid credentials and the
	// CSRF header.
	body, _ := json.Marshal(map[string]string{"yaml": "server:\n  name: srv2\n"})

	req, err = http.NewRequest("POST", s.WebUIURL()+"/api/config", strings.NewReader(string(body)))

	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webuiCSRFHeader, "umbralink")
	req.Header.Set("Origin", "http://evil.example")
	req.SetBasicAuth(testWebUIUser, testWebUIPass)

	resp, err = http.DefaultClient.Do(req)

	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST: want 403, got %d", resp.StatusCode)
	}

	if s.snapshot().Server.EffectiveName() != "server" {
		t.Fatal("cross-origin POST changed the config")
	}
}

func TestWebuiSecretMatches(t *testing.T) {
	sum := sha256.Sum256([]byte("hunter2"))
	hash := hex.EncodeToString(sum[:])

	if !webuiSecretMatches([]byte(hash+"\n"), "hunter2") {
		t.Fatal("hashed secret: right password should match")
	}

	if !webuiSecretMatches([]byte(strings.ToUpper(hash)), "hunter2") {
		t.Fatal("hashed secret: uppercase hex should match")
	}

	if webuiSecretMatches([]byte(hash), "other") {
		t.Fatal("hashed secret: different password must not match")
	}

	// Content that is not a valid 64-hex-digit hash matches no password
	// (the web UI stays locked, fail closed).
	if webuiSecretMatches([]byte("s3cr3t\n"), "s3cr3t") {
		t.Fatal("non-hash secret: must not match the literal content")
	}

	if webuiSecretMatches([]byte("s3cr3t\n"), "s3cr3t2") {
		t.Fatal("non-hash secret: must not match anything")
	}

	long := strings.Repeat("g", 64)

	if webuiSecretMatches([]byte(long), long) {
		t.Fatal("non-hex 64-char secret: must not match the literal content")
	}
}

func TestWebUIHashedSecretFile(t *testing.T) {
	dir := t.TempDir()

	secretPath := filepath.Join(dir, "secret.txt")

	writeSecretHash(t, secretPath, "hashed-pass")

	s := newWebUITestServer(t, dir, Options{WebUISecretPath: secretPath})

	if code, _ := webuiGetNoAuth(t, s, "/api/status"); code != http.StatusUnauthorized {
		t.Fatalf("no auth: want 401, got %d", code)
	}

	if code, _ := webuiGet(t, s, "/api/status", "alice", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong password: want 401, got %d", code)
	}

	if code, _ := webuiGet(t, s, "/api/status", "alice", "hashed-pass"); code != http.StatusOK {
		t.Fatalf("correct password: want 200, got %d", code)
	}

	code := webuiPostConfig(t, s, "server:\n  name: srv4\n", "alice", "hashed-pass")

	if code != http.StatusOK {
		t.Fatalf("POST with hashed-secret auth: want 200, got %d", code)
	}
}

func TestDefaultWebuiSecretPathCWD(t *testing.T) {
	dir := t.TempDir()

	t.Chdir(dir)

	if err := os.WriteFile(WebuiSecretFileName, []byte("cwd-password"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := defaultWebuiSecretPath(); !strings.HasSuffix(got, WebuiSecretFileName) || !fileExists(got) {
		t.Fatalf("defaultWebuiSecretPath = %q, want the CWD file", got)
	}
}

// structuredConfig is the decoded /api/config/structured response.
type structuredConfig struct {
	Config   configJSON `json:"config"`
	Revision string     `json:"revision"`
	Path     string     `json:"path"`
}

func getStructured(t *testing.T, s *Server) structuredConfig {
	t.Helper()

	code, body := webuiGet(t, s, "/api/config/structured", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/config/structured: code=%d body=%.200q", code, body)
	}

	var out structuredConfig

	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode structured config: %v", err)
	}

	return out
}

func TestWebUIStructuredConfig(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	got := getStructured(t, s)

	if got.Revision == "" {
		t.Fatal("structured GET returned an empty revision")
	}

	if got.Config.Server.Name != "server" {
		t.Fatalf("structured server name = %q, want %q", got.Config.Server.Name, "server")
	}

	// Change the name and listen address, add a client and a service.
	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	next := got.Config
	next.Server.Name = "srv2"
	next.Server.Listen = "0.0.0.0:9443"

	next.Clients = append(next.Clients, clientJSON{
		Name:      "alice",
		LocalIP:   "127.0.42.2",
		PublicKey: security.EncodePublicKey(kp.PublicKey),
		CreatedAt: time.Now().Format(time.RFC3339),
	})

	next.Services = append(next.Services, serviceJSON{
		Name:            "web",
		Owner:           "srv2",
		NotificationURL: "https://example.com/notify",
		Ports:           []portJSON{{Port: 80, Protocol: "tcp"}},
		AccessAll:       true,
	})

	code, body := webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"revision": got.Revision, "config": next,
	})

	if code != http.StatusOK {
		t.Fatalf("POST structured: want 200, got %d: %s", code, body)
	}

	var postRes struct {
		Revision        string   `json:"revision"`
		RestartRequired bool     `json:"restart-required"`
		RestartFields   []string `json:"restart-fields"`
	}

	if err := json.Unmarshal([]byte(body), &postRes); err != nil {
		t.Fatalf("decode POST response: %v", err)
	}

	if !postRes.RestartRequired || len(postRes.RestartFields) == 0 {
		t.Fatalf("listen change should require a restart: %s", body)
	}

	if postRes.Revision == "" || postRes.Revision == got.Revision {
		t.Fatalf("POST did not return a fresh revision: %s", body)
	}

	snap := s.snapshot()

	if snap.Server.EffectiveName() != "srv2" {
		t.Fatalf("active config not reloaded: name=%q", snap.Server.EffectiveName())
	}

	if snap.ClientByName("alice") == nil {
		t.Fatal("added client not present in active config")
	}

	if len(snap.ServicesForOwner("srv2")) != 1 {
		t.Fatalf("added service not present: %+v", snap.ServicesForOwner("srv2"))
	}

	if got := snap.ServicesForOwner("srv2")[0].NotificationURL; got != "https://example.com/notify" {
		t.Fatalf("notification-url not preserved: %q", got)
	}

	onDisk, err := os.ReadFile(s.opts.ConfigPath)

	if err != nil || !strings.Contains(string(onDisk), "alice") {
		t.Fatalf("config file not updated: %v %q", err, onDisk)
	}

	// A save built on the stale revision is rejected with 409.
	code, _ = webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"revision": got.Revision, "config": next,
	})

	if code != http.StatusConflict {
		t.Fatalf("stale revision: want 409, got %d", code)
	}

	// An invalid config is rejected with 422 and leaves the file untouched.
	fresh := getStructured(t, s)

	bad := fresh.Config

	bad.Clients[0].LocalIP = "8.8.8.8"

	before, _ := os.ReadFile(s.opts.ConfigPath)

	code, _ = webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"revision": fresh.Revision, "config": bad,
	})

	if code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid config: want 422, got %d", code)
	}

	after, _ := os.ReadFile(s.opts.ConfigPath)

	if string(before) != string(after) {
		t.Fatal("invalid config still modified the file")
	}
}

func TestWebUIJoinRegenerate(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	code, body := webuiPostJSON(t, s, "/api/join-path/regenerate", map[string]any{})

	if code != http.StatusOK {
		t.Fatalf("POST /api/join-path/regenerate: want 200, got %d: %s", code, body)
	}

	var res struct {
		JoinPath     string `json:"join-path"`
		JoinEndpoint string `json:"join-endpoint"`
		Revision     string `json:"revision"`
	}

	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if res.JoinPath == "" || s.snapshot().Server.JoinPath != res.JoinPath {
		t.Fatalf("join path not applied: %q vs %q", res.JoinPath, s.snapshot().Server.JoinPath)
	}

	if res.Revision == "" {
		t.Fatal("regenerate did not return a revision")
	}

	if !strings.HasSuffix(res.JoinEndpoint, res.JoinPath) {
		t.Fatalf("join endpoint %q does not end with token %q", res.JoinEndpoint, res.JoinPath)
	}

	onDisk, err := os.ReadFile(s.opts.ConfigPath)

	if err != nil || !strings.Contains(string(onDisk), res.JoinPath) {
		t.Fatalf("join path not persisted: %v %q", err, onDisk)
	}
}

func TestWebUIValidateConfig(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	// A valid document reports valid and does not touch the file.
	valid := getStructured(t, s).Config

	before, _ := os.ReadFile(s.opts.ConfigPath)

	code, body := webuiPostJSON(t, s, "/api/config/validate", map[string]any{"config": valid})

	if code != http.StatusOK || !strings.Contains(body, `"valid":true`) {
		t.Fatalf("valid config: code=%d body=%s", code, body)
	}

	after, _ := os.ReadFile(s.opts.ConfigPath)

	if string(before) != string(after) {
		t.Fatal("validation modified the configuration file")
	}

	// An invalid document reports the error.
	bad := getStructured(t, s).Config
	bad.Server.LocalIP = "8.8.8.8"

	code, body = webuiPostJSON(t, s, "/api/config/validate", map[string]any{"config": bad})

	if code != http.StatusOK || !strings.Contains(body, `"valid":false`) || !strings.Contains(body, `"error"`) {
		t.Fatalf("invalid config: code=%d body=%s", code, body)
	}
}

func TestWebUILogoUnauthenticated(t *testing.T) {
	s := newWebUITestServer(t, t.TempDir(), Options{})

	// The page itself requires auth...
	if code, _ := webuiGetNoAuth(t, s, "/"); code != http.StatusUnauthorized {
		t.Fatalf("page without auth: want 401, got %d", code)
	}

	// ...but the favicon/logo is always served.
	code, body := webuiGetOn(t, s.WebUIURL(), "/logo.png", "", "")

	if code != http.StatusOK || !strings.HasPrefix(body, "\x89PNG") {
		t.Fatalf("logo: code=%d prefix=%.8q", code, body)
	}
}

func TestWebUIAuthRateLimit(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret.txt")
	s := newWebUITestServer(t, dir, Options{WebUISecretPath: secretPath})
	writeSecretHash(t, secretPath, "pw")

	for i := 0; i < webuiAuthFailLimit; i++ {
		if code, _ := webuiGet(t, s, "/api/status", "a", "bad"); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: want 401, got %d", i+1, code)
		}
	}

	// The next failure locks the address out: brute-forcing is capped at
	// webuiAuthFailLimit guesses per window.
	if code, _ := webuiGet(t, s, "/api/status", "a", "bad"); code != http.StatusTooManyRequests {
		t.Fatalf("attempt over limit: want 429, got %d", code)
	}

	// Even correct credentials are refused while locked out: the password is
	// not verified at all during the lockout window.
	if code, _ := webuiGet(t, s, "/api/status", "a", "pw"); code != http.StatusTooManyRequests {
		t.Fatalf("correct password while locked out: want 429, got %d", code)
	}

	// Once the window expires the address can try again.
	s.webui.limiter.mu.Lock()
	s.webui.limiter.failed = make(map[string][]time.Time)
	s.webui.limiter.mu.Unlock()

	if code, _ := webuiGet(t, s, "/api/status", "a", "bad"); code != http.StatusUnauthorized {
		t.Fatalf("after reset: want 401, got %d", code)
	}
}

func TestWebUICSRF(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	// A mutating POST without the CSRF header is refused...
	body, _ := json.Marshal(map[string]string{"yaml": "server:\n  name: srv2\n"})

	req, err := http.NewRequest("POST", s.WebUIURL()+"/api/config", strings.NewReader(string(body)))

	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(testWebUIUser, testWebUIPass)

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatalf("post: %v", err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without CSRF header: want 403, got %d", resp.StatusCode)
	}

	// ...and the config is unchanged.
	if s.snapshot().Server.EffectiveName() != "server" {
		t.Fatal("mutating POST without CSRF header changed the config")
	}

	// Reads are unaffected.
	if code, _ := webuiGet(t, s, "/api/config", "", ""); code != http.StatusOK {
		t.Fatalf("GET without CSRF header: want 200, got %d", code)
	}

	// With the header the request goes through (the helper sends it).
	if code := webuiPostConfig(t, s, "server:\n  name: srv2\n", "", ""); code != http.StatusOK {
		t.Fatalf("POST with CSRF header: want 200, got %d", code)
	}
}

// auditWebUIHeaders performs a single request against the web UI and returns
// its response headers (the body is drained).
func auditWebUIHeaders(t *testing.T, s *Server, method, path, user, pass string) http.Header {
	t.Helper()

	var body io.Reader

	if method != http.MethodGet {
		body = strings.NewReader("{}")
	}

	req, err := http.NewRequest(method, s.WebUIURL()+path, body)

	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if user != "" {
		req.SetBasicAuth(user, pass)
	}

	resp, err := http.DefaultClient.Do(req)

	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.Header
}

// TestAuditWebUISecurityHeaders checks that every web UI response - the
// page, the API, the unauthenticated logo, and the error paths - carries the
// framing, CSP, sniffing, and referrer headers, and that the page and API
// (the responses that carry admin state) are marked non-cacheable.
func TestAuditWebUISecurityHeaders(t *testing.T) {
	s := newWebUITestServer(t, t.TempDir(), Options{})

	checks := []struct {
		method, path, user, pass string
		noStore                  bool
	}{
		{http.MethodGet, "/", testWebUIUser, testWebUIPass, true},
		{http.MethodGet, "/api/status", testWebUIUser, testWebUIPass, true},
		{http.MethodGet, "/api/logs", testWebUIUser, testWebUIPass, true},
		{http.MethodGet, "/api/config", testWebUIUser, testWebUIPass, true},
		// The logo is served without credentials and must still carry the
		// headers.
		{http.MethodGet, "/logo.png", "", "", false},
		// The error paths (401 auth failure, 404 unknown path) go through the
		// same outermost middleware.
		{http.MethodGet, "/api/status", "a", "b", true},
		{http.MethodGet, "/nope", testWebUIUser, testWebUIPass, false},
	}

	for _, c := range checks {
		h := auditWebUIHeaders(t, s, c.method, c.path, c.user, c.pass)

		if got := h.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s %s: X-Frame-Options = %q, want DENY", c.method, c.path, got)
		}

		if got := h.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") || !strings.Contains(got, "default-src 'self'") {
			t.Errorf("%s %s: CSP %q must pin the page and refuse framing", c.method, c.path, got)
		}

		// The page's scripts and styles are same-origin assets, so the
		// policy must not need the 'unsafe-inline' exemption - reintroducing
		// an inline <script> or <style> block would force it, and that
		// exemption also disarms the policy against injected content.
		if got := h.Get("Content-Security-Policy"); strings.Contains(got, "unsafe-inline") {
			t.Errorf("%s %s: CSP %q must not carry 'unsafe-inline'", c.method, c.path, got)
		}

		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s %s: X-Content-Type-Options = %q, want nosniff", c.method, c.path, got)
		}

		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s %s: Referrer-Policy = %q, want no-referrer", c.method, c.path, got)
		}

		if c.noStore && h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", c.method, c.path, h.Get("Cache-Control"))
		}
	}

	// The logo is safe to cache, so it keeps its own public policy rather
	// than the no-store of the admin state.
	h := auditWebUIHeaders(t, s, http.MethodGet, "/logo.png", "", "")

	if got := h.Get("Cache-Control"); !strings.Contains(got, "public") {
		t.Errorf("logo Cache-Control = %q, want public", got)
	}

	// The logo body still arrives (the header middleware must not break the
	// unauthenticated path).
	code, body := webuiGetOn(t, s.WebUIURL(), "/logo.png", "", "")

	if code != http.StatusOK || !strings.HasPrefix(body, "\x89PNG") {
		t.Fatalf("logo: code=%d prefix=%.8q", code, body)
	}

	// The page's scripts and stylesheet are served as separate same-origin
	// assets (which is what keeps the CSP free of 'unsafe-inline'):
	// authenticated requests get the bodies, and the HTML itself must carry
	// no inline script blocks left.
	pageCode, pageBody := webuiGetOn(t, s.WebUIURL(), "/", testWebUIUser, testWebUIPass)

	if pageCode != http.StatusOK || strings.Contains(pageBody, "<script>") {
		t.Fatalf("page: code=%d, must reference external assets without inline <script> blocks", pageCode)
	}

	for _, p := range []string{"/app.css", "/app.js", "/app-theme.js"} {
		if !strings.Contains(pageBody, p) {
			t.Errorf("page does not reference %s", p)
		}

		h := auditWebUIHeaders(t, s, http.MethodGet, p, testWebUIUser, testWebUIPass)

		if got := h.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", p, got)
		}

		code, body := webuiGetOn(t, s.WebUIURL(), p, testWebUIUser, testWebUIPass)

		if code != http.StatusOK || body == "" {
			t.Fatalf("%s: code=%d len=%d, want 200 with a body", p, code, len(body))
		}

		// Only the favicon is public. The app assets are admin content.
		code, _ = webuiGetOn(t, s.WebUIURL(), p, "", "")

		if code != http.StatusUnauthorized {
			t.Errorf("%s without credentials: code=%d, want 401", p, code)
		}
	}
}

// TestAuditWebUIEmptyRevision checks that a structured save without a
// revision is rejected outright instead of skipping the stale-document
// guard.
func TestAuditWebUIEmptyRevision(t *testing.T) {
	dir := t.TempDir()
	s := newWebUITestServer(t, dir, Options{})

	got := getStructured(t, s)

	// Omitting the field entirely...
	code, body := webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"config": got.Config,
	})

	if code != http.StatusBadRequest {
		t.Fatalf("omitted revision: want 400, got %d: %s", code, body)
	}

	// ...and sending it empty are both client errors, and the file is left
	// untouched.
	code, body = webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"revision": "", "config": got.Config,
	})

	if code != http.StatusBadRequest {
		t.Fatalf("empty revision: want 400, got %d: %s", code, body)
	}

	onDisk, err := os.ReadFile(s.opts.ConfigPath)

	if err != nil || !strings.Contains(string(onDisk), "name: server") {
		t.Fatalf("rejected saves modified the file: %v %q", err, onDisk)
	}

	// The same document with its fresh revision still saves.
	code, _ = webuiPostJSON(t, s, "/api/config/structured", map[string]any{
		"revision": got.Revision, "config": got.Config,
	})

	if code != http.StatusOK {
		t.Fatalf("valid revision: want 200, got %d", code)
	}
}

// TestAuditWebUIAuthLimiterCap checks that the failure limiter stays bounded
// under a flood of distinct source addresses and never evicts a locked-out
// address.
func TestAuditWebUIAuthLimiterCap(t *testing.T) {
	l := newWebuiAuthLimiter()

	for i := 0; i < webuiAuthLimiterCap; i++ {
		l.recordFailure(fmt.Sprintf("10.0.%d.%d", i>>8, i&0xff))
	}

	l.mu.Lock()

	if n := len(l.failed); n != webuiAuthLimiterCap {
		t.Fatalf("tracked %d addresses, want the cap %d", n, webuiAuthLimiterCap)
	}

	l.mu.Unlock()

	// Lock one address out (the (limit+1)th failure returns locked)...
	hot := "192.168.1.1"

	for i := 0; i < webuiAuthFailLimit; i++ {
		l.recordFailure(hot)
	}

	if !l.recordFailure(hot) {
		t.Fatal("the failure over the limit should lock the address out")
	}

	// ...then flood it with fresh addresses: the map must stay at the cap
	// and the locked-out address must survive the evictions, otherwise its
	// lockout would be lifted silently.
	for i := 0; i < 100; i++ {
		l.recordFailure(fmt.Sprintf("172.16.%d.%d", i>>8, i&0xff))
	}

	l.mu.Lock()

	if n := len(l.failed); n != webuiAuthLimiterCap {
		t.Fatalf("after the flood: tracked %d addresses, want the cap %d", n, webuiAuthLimiterCap)
	}

	if ts, ok := l.failed[hot]; !ok {
		t.Fatal("locked-out address was evicted")
	} else if len(ts) < webuiAuthFailLimit {
		t.Fatalf("locked-out address lost its history: %d failures, want >= %d", len(ts), webuiAuthFailLimit)
	} else if len(ts) > webuiAuthFailLimit {
		t.Fatalf("locked-out address history grew past limit: %d, want <= %d", len(ts), webuiAuthFailLimit)
	}

	l.mu.Unlock()

	// The lockout still bites (the 429 semantics are unchanged).
	if !l.recordFailure(hot) {
		t.Fatal("locked-out address: failure should still report locked out")
	}
}

// TestAuditWebUIMissingCredentialsDoNotLock proves credential-less requests
// (which any visited web page can send with no-cors) cannot lock the admin's
// loopback address out of the web UI.
func TestAuditWebUIMissingCredentialsDoNotLock(t *testing.T) {
	s := newWebUITestServer(t, t.TempDir(), Options{})

	for i := 0; i < webuiAuthFailLimit*3; i++ {
		if code, _ := webuiGetNoAuth(t, s, "/api/status"); code != http.StatusUnauthorized {
			t.Fatalf("no-auth GET %d = %d, want 401", i, code)
		}
	}

	if code, _ := webuiGet(t, s, "/api/status", "", ""); code != http.StatusOK {
		t.Fatalf("authenticated GET after credential-less requests = %d, want 200", code)
	}
}
