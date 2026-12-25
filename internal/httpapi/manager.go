package httpapi

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed assets/index.html assets/swagger-initializer.js assets/swagger-ui.css assets/swagger-ui-bundle.js assets/swagger-ui-standalone-preset.js
var docsAssets embed.FS

const (
	maxRequestBodyBytes = 1 << 20
	apiVersion          = "v1"
)

// Manager owns one instance's API settings, listener, tokens and access log.
// It is safe to call from UI and HTTP goroutines.
type Manager struct {
	store    *Store
	logs     *AccessLog
	registry *Registry
	version  string
	logger   *log.Logger

	mu         sync.Mutex
	closed     bool
	srv        *http.Server
	ln         net.Listener
	running    Settings
	hasRunning bool
	listenErr  error
}

// ManagerOptions configures a Manager. Empty paths keep state in memory (used
// by tests). Production hosts pass files in their own data/config directory.
type ManagerOptions struct {
	StorePath string
	LogPath   string
	Registry  *Registry
	Version   string
	Logger    *log.Logger
}

// OpenManager opens the persisted state and access log. It does not listen;
// call Start to apply the enabled setting.
func OpenManager(opts ManagerOptions) (*Manager, error) {
	store, err := OpenStore(opts.StorePath)

	if err != nil {
		return nil, err
	}

	if opts.Registry == nil {
		return nil, errors.New("httpapi: registry is required")
	}

	return &Manager{
		store:    store,
		logs:     OpenAccessLog(opts.LogPath),
		registry: opts.Registry,
		version:  opts.Version,
		logger:   opts.Logger,
	}, nil
}

// Start applies the persisted desired settings. A bind failure is recorded in
// Status rather than returned, so the host and its UI stay available.
func (m *Manager) Start() {
	m.mu.Lock()

	defer m.mu.Unlock()

	if !m.closed {
		m.reconcileLocked(m.store.SnapshotSettings())
	}
}

// Close stops the listener and closes the access log.
func (m *Manager) Close() {
	m.mu.Lock()

	defer m.mu.Unlock()

	m.closed = true

	m.stopLocked()

	m.logs.Close()
}

// Apply persists the desired listener settings and reconciles the live
// listener. A new address is bound before the old listener is closed. A bind
// failure keeps the old listener running and is reported in RuntimeStatus.
func (m *Manager) Apply(settings Settings) error {
	settings.ListenAddress = strings.TrimSpace(settings.ListenAddress)

	if err := ValidateSettings(settings); err != nil {
		return err
	}

	m.mu.Lock()

	defer m.mu.Unlock()

	if m.closed {
		return errors.New("HTTP API is closed")
	}

	if err := m.store.SetSettings(settings); err != nil {
		return err
	}

	m.reconcileLocked(settings)

	return nil
}

// RuntimeStatus separates the persisted desired settings from the listener
// actually serving requests.
type RuntimeStatus struct {
	Settings       Settings `json:"settings"`
	Running        bool     `json:"running"`
	URL            string   `json:"url,omitempty"`
	ListenError    string   `json:"listenError,omitempty"`
	LoopbackOnly   bool     `json:"loopbackOnly"`
	AccessLogError string   `json:"accessLogError,omitempty"`
}

// Status returns the desired and actual listener state.
func (m *Manager) Status() RuntimeStatus {
	m.mu.Lock()

	defer m.mu.Unlock()

	st := RuntimeStatus{Settings: m.store.SnapshotSettings(), Running: m.hasRunning}

	// Report the exposure of the listener that is actually serving, not the
	// desired settings: a failed rebind keeps the old listener running.
	if m.hasRunning {
		st.LoopbackOnly = IsLoopbackAddress(m.running.ListenAddress)
		st.URL = m.running.BaseURL()
	} else {
		st.LoopbackOnly = IsLoopbackAddress(st.Settings.ListenAddress)
	}

	if m.listenErr != nil {
		st.ListenError = m.listenErr.Error()
	}

	if err := m.logs.Err(); err != nil {
		st.AccessLogError = err.Error()
	}

	return st
}

// TokenInfo is a token description plus its most recent attributed request.
type TokenInfo struct {
	TokenView
	LastUsed *time.Time `json:"lastUsed,omitempty"`
}

// Tokens lists all tokens without secrets.
func (m *Manager) Tokens() []TokenInfo {
	views := m.store.Tokens()

	lastUsed := m.logs.LastUsed()

	out := make([]TokenInfo, 0, len(views))

	for _, v := range views {
		info := TokenInfo{TokenView: v}

		if t, ok := lastUsed[v.ID]; ok {
			tt := t

			info.LastUsed = &tt
		}

		out = append(out, info)
	}

	return out
}

// AddToken creates a token and returns its secret once.
func (m *Manager) AddToken(label string) (CreatedToken, error) {
	return m.store.AddToken(label)
}

// RevokeToken revokes a token immediately for subsequent requests.
func (m *Manager) RevokeToken(id string) error {
	return m.store.RevokeToken(id)
}

// Logs returns recent access entries, newest first, optionally filtered to
// one token id.
func (m *Manager) Logs(tokenID string, limit int) []AccessEntry {
	return m.logs.Query(tokenID, limit)
}

// Registry returns the action registry (used by tests and documentation).
func (m *Manager) Registry() *Registry { return m.registry }

// HasToken reports whether id still exists (for log row labels).
func (m *Manager) HasToken(id string) bool {
	_, ok := m.store.LookupToken(id)

	return ok
}

func (m *Manager) reconcileLocked(want Settings) {
	if !want.Enabled {
		m.stopLocked()

		m.listenErr = nil

		return
	}

	if m.hasRunning && m.running.ListenAddress == want.ListenAddress && m.running.Port == want.Port {
		m.listenErr = nil

		return
	}

	addr := want.ListenAddressHostPort()

	ln, err := net.Listen("tcp", addr)

	if err != nil {
		m.listenErr = fmt.Errorf("listen on %s: %w", addr, err)

		if m.logger != nil {
			m.logger.Printf("HTTP API: %v. Keeping %s", m.listenErr, m.runningDescriptionLocked())
		}

		return
	}

	oldSrv := m.srv

	m.srv = m.newHTTPServer()

	m.ln = ln

	m.running = want

	m.hasRunning = true

	m.listenErr = nil

	if oldSrv != nil {
		_ = oldSrv.Close()
	}

	srv := m.srv

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if m.logger != nil {
				m.logger.Printf("HTTP API server: %v", err)
			}
		}
	}()

	if m.logger != nil {
		m.logger.Printf("HTTP API listening on %s (Swagger UI: %s/api/docs)", m.running.BaseURL(), m.running.BaseURL())
	}
}

func (m *Manager) runningDescriptionLocked() string {
	if m.hasRunning {
		return m.running.BaseURL()
	}

	return "API stopped"
}

func (m *Manager) stopLocked() {
	if m.srv != nil {
		_ = m.srv.Close()
	}

	m.srv = nil

	m.ln = nil

	m.hasRunning = false
}

func (m *Manager) newHTTPServer() *http.Server {
	return &http.Server{
		Handler:           m.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
}

// ServeHTTP makes the Manager's HTTP surface usable directly in tests.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.routes().ServeHTTP(w, r)
}

func (m *Manager) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/docs", m.handleDocs)

	mux.HandleFunc("/api/docs/", m.handleDocsAsset)

	mux.HandleFunc("/api/openapi.json", m.handleOpenAPI)

	mux.HandleFunc("/api/v1/actions/", m.handleAction)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, problemForStatus(http.StatusNotFound, "not_found", "no API resource exists at this path"))
	})

	return m.apiHeaders(m.accessLogMiddleware(mux))
}

type logContextKey struct{}

type requestAttribution struct {
	tokenID string
}

func (m *Manager) accessLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		attr := &requestAttribution{}

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		r = r.WithContext(context.WithValue(r.Context(), logContextKey{}, attr))

		next.ServeHTTP(rec, r)

		if logAssetRequest(r.URL.Path) {
			return
		}

		// r.URL.Path is the percent-decoded request path. A crafted path such
		// as /%0aFAKE can inject newlines into line-based logs and the admin
		// web UI log ring. Sanitize and cap it before storing/logging.
		endpoint := sanitizeLogValue(r.URL.Path, 512)

		entry := AccessEntry{
			Time:       start.UTC(),
			Endpoint:   endpoint,
			Status:     rec.status,
			DurationMS: time.Since(start).Milliseconds(),
			Remote:     remoteHost(r.RemoteAddr),
			TokenID:    attr.tokenID,
		}

		m.logs.Append(entry)

		if m.logger != nil {
			tok := entry.TokenID

			if tok == "" {
				tok = "-"
			}

			m.logger.Printf("HTTP API %s %s -> %d (%dms, token %s)", sanitizeLogValue(r.Method, 32), entry.Endpoint, entry.Status, entry.DurationMS, sanitizeLogValue(tok, 64))
		}
	})
}

func logAssetRequest(path string) bool {
	if !strings.HasPrefix(path, "/api/docs/") {
		return false
	}

	name := strings.TrimPrefix(path, "/api/docs/")

	switch name {
	case "swagger-ui.css", "swagger-ui-bundle.js", "swagger-ui-standalone-preset.js", "swagger-initializer.js":
		return true
	}

	return false
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}

	r.status = status

	r.wroteHeader = true

	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.wroteHeader = true
	}

	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (m *Manager) apiHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()

		h.Set("X-Content-Type-Options", "nosniff")

		h.Set("X-Frame-Options", "DENY")

		h.Set("Referrer-Policy", "no-referrer")

		h.Set("Cache-Control", "no-store")

		if r.URL.Path == "/api/docs" || strings.HasPrefix(r.URL.Path, "/api/docs/") {
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		}

		next.ServeHTTP(w, r)
	})
}

func (m *Manager) handleDocs(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/docs" && r.URL.Path != "/api/docs/" {
		http.NotFound(w, r)

		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")

		writeProblem(w, problemForStatus(http.StatusMethodNotAllowed, "method_not_allowed", "Swagger UI is read-only"))

		return
	}

	data, _ := docsAssets.ReadFile("assets/index.html")

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (m *Manager) handleDocsAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/docs/")

	var ctype string

	switch name {
	case "swagger-ui.css":
		ctype = "text/css; charset=utf-8"
	case "swagger-ui-bundle.js", "swagger-ui-standalone-preset.js", "swagger-initializer.js":
		ctype = "application/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)

		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	data, err := docsAssets.ReadFile("assets/" + name)

	if err != nil {
		http.NotFound(w, r)

		return
	}

	w.Header().Set("Content-Type", ctype)

	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (m *Manager) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")

		writeProblem(w, problemForStatus(http.StatusMethodNotAllowed, "method_not_allowed", "the OpenAPI document is read-only"))

		return
	}

	data, err := OpenAPIJSON(m.registry, m.version)

	if err != nil {
		writeProblem(w, problemForStatus(http.StatusInternalServerError, "internal_error", "could not render the OpenAPI document"))

		return
	}

	w.Header().Set("Content-Type", "application/json")

	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (m *Manager) handleAction(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/actions/")

	// Authentication precedes action lookup and method checks, so an
	// unauthenticated caller cannot use status differences to enumerate
	// action names.
	tokenID, ok := m.authenticate(r)

	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="umbralink"`)

		writeProblem(w, problemForStatus(http.StatusUnauthorized, "unauthorized", "a valid Bearer access token is required"))

		return
	}

	if attr, ok := r.Context().Value(logContextKey{}).(*requestAttribution); ok {
		attr.tokenID = tokenID
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)

		writeProblem(w, problemForStatus(http.StatusMethodNotAllowed, "method_not_allowed", "all actions must be called with POST"))

		return
	}

	if name == "" || strings.Contains(name, "/") {
		writeActionProblem(w, actionMissingError(name))

		return
	}

	act := m.registry.Lookup(name)

	if act == nil {
		writeActionProblem(w, actionMissingError(name))

		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))

	if err != nil {
		var maxErr *http.MaxBytesError

		if errors.As(err, &maxErr) {
			writeProblem(w, problemForStatus(http.StatusRequestEntityTooLarge, "request_too_large", "the request body exceeds the 1 MiB limit"))

			return
		}

		writeProblem(w, problemForStatus(http.StatusBadRequest, "invalid_request", "could not read the request body"))

		return
	}

	result, err := act.invoke(r.Context(), body, r.Header.Get("Content-Type"))

	if err != nil {
		var pe *ProblemError

		if errors.As(err, &pe) {
			writeProblem(w, pe)

			return
		}

		if m.logger != nil {
			m.logger.Printf("HTTP API action %s failed: %v", name, err)
		}

		writeProblem(w, problemForStatus(http.StatusInternalServerError, "internal_error", "the action failed unexpectedly"))

		return
	}

	if act.successStatus == http.StatusNoContent {
		w.WriteHeader(http.StatusNoContent)

		return
	}

	payload, err := json.Marshal(result)

	if err != nil {
		if m.logger != nil {
			m.logger.Printf("HTTP API action %s: encode response: %v", name, err)
		}

		writeProblem(w, problemForStatus(http.StatusInternalServerError, "internal_error", "could not encode the action response"))

		return
	}

	w.Header().Set("Content-Type", "application/json")

	w.WriteHeader(act.successStatus)

	_, _ = w.Write(payload)
}

func (m *Manager) authenticate(r *http.Request) (string, bool) {
	fields := strings.Fields(r.Header.Get("Authorization"))

	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return "", false
	}

	return m.store.Authenticate(fields[1])
}

func writeActionProblem(w http.ResponseWriter, err error) {
	var pe *ProblemError

	if errors.As(err, &pe) {
		writeProblem(w, pe)

		return
	}

	writeProblem(w, problemForStatus(http.StatusInternalServerError, "internal_error", "the request failed unexpectedly"))
}
