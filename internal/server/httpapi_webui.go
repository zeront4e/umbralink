package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/zeront4e/umbralink/internal/httpapi"
)

func (s *Server) webHTTPAPIManager(w http.ResponseWriter) *httpapi.Manager {
	if s.httpAPIErr != nil {
		writeWebuiError(w, http.StatusServiceUnavailable, "HTTP API state is unreadable: "+s.httpAPIErr.Error())

		return nil
	}

	if s.httpAPI == nil {
		writeWebuiError(w, http.StatusServiceUnavailable, "the HTTP API needs a server configuration file path so its settings can be stored")

		return nil
	}

	return s.httpAPI
}

func (s *Server) webHTTPAPIState(w http.ResponseWriter, mgr *httpapi.Manager) {
	writeWebuiJSON(w, map[string]any{
		"status":  mgr.Status(),
		"tokens":  mgr.Tokens(),
		"docsUrl": "/api/docs",
	})
}

func (s *Server) handleWebUIHTTPAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	mgr := s.webHTTPAPIManager(w)

	if mgr == nil {
		return
	}

	s.webHTTPAPIState(w, mgr)
}

func (s *Server) handleWebUIHTTPAPISettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	mgr := s.webHTTPAPIManager(w)

	if mgr == nil {
		return
	}

	var req struct {
		Enabled       bool   `json:"enabled"`
		ListenAddress string `json:"listenAddress"`
		Port          int    `json:"port"`
	}

	if err := decodeWebAPIBody(r, &req); err != nil {
		writeWebuiError(w, http.StatusBadRequest, err.Error())

		return
	}

	next := httpapi.Settings{Enabled: req.Enabled, ListenAddress: req.ListenAddress, Port: req.Port}

	if err := mgr.Apply(next); err != nil {
		status := http.StatusUnprocessableEntity

		if !strings.Contains(err.Error(), "listen interface") && !strings.Contains(err.Error(), "port must") {
			status = http.StatusInternalServerError
		}

		writeWebuiError(w, status, err.Error())

		return
	}

	s.log.Printf("web UI: HTTP API settings updated (enabled=%v, address=%s:%d)", req.Enabled, req.ListenAddress, req.Port)

	s.webHTTPAPIState(w, mgr)
}

func (s *Server) handleWebUIHTTPAPITokens(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	mgr := s.webHTTPAPIManager(w)

	if mgr == nil {
		return
	}

	var req struct {
		Label string `json:"label"`
	}

	if err := decodeWebAPIBody(r, &req); err != nil {
		writeWebuiError(w, http.StatusBadRequest, err.Error())

		return
	}

	created, err := mgr.AddToken(req.Label)

	if err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, err.Error())

		return
	}

	s.log.Printf("web UI: HTTP API access token created (id=%s)", created.ID)

	writeWebuiJSON(w, map[string]any{
		"token": created,
		"state": map[string]any{"status": mgr.Status(), "tokens": mgr.Tokens()},
	})
}

func (s *Server) handleWebUIHTTPAPIRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	mgr := s.webHTTPAPIManager(w)

	if mgr == nil {
		return
	}

	var req struct {
		ID string `json:"id"`
	}

	if err := decodeWebAPIBody(r, &req); err != nil {
		writeWebuiError(w, http.StatusBadRequest, err.Error())

		return
	}

	if err := mgr.RevokeToken(strings.TrimSpace(req.ID)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeWebuiError(w, http.StatusConflict, "the token was already revoked")

			return
		}

		writeWebuiError(w, http.StatusInternalServerError, err.Error())

		return
	}

	s.log.Printf("web UI: HTTP API access token revoked (id=%s)", req.ID)

	s.webHTTPAPIState(w, mgr)
}

func (s *Server) handleWebUIHTTPAPILogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")

		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	mgr := s.webHTTPAPIManager(w)

	if mgr == nil {
		return
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	tokenID := strings.TrimSpace(r.URL.Query().Get("tokenId"))

	writeWebuiJSON(w, map[string]any{"entries": mgr.Logs(tokenID, limit)})
}

func decodeWebAPIBody(r *http.Request, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))

	if err != nil {
		return err
	}

	if len(strings.TrimSpace(string(data))) == 0 {
		return errors.New("empty request body")
	}

	if err := json.Unmarshal(data, dst); err != nil {
		return errors.New("invalid request body: " + err.Error())
	}

	return nil
}
