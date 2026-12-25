package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/zeront4e/umbralink/internal/config"
)

// handleWebUIServiceRequests lists pending service configuration requests.
func (s *Server) handleWebUIServiceRequests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.serviceRequests == nil {
		writeWebuiJSON(w, map[string]any{"service-requests": []any{}})
		return
	}

	cfg := s.snapshot()
	reqs := s.serviceRequests.List()
	out := make([]map[string]any, 0, len(reqs))

	for _, req := range reqs {
		conflict := servicePortConflict(cfg, req.Owner, req.Service, req.Ports)

		if conflict == "" && cfg.ClientByName(req.Owner) == nil {
			conflict = "client is no longer configured"
		}

		out = append(out, map[string]any{
			"owner":       req.Owner,
			"service":     req.Service,
			"description": req.Description,
			"http":        req.HTTP,
			"ports":       req.Ports,
			"icon":        req.Icon,
			"first-seen":  req.FirstSeen,
			"last-seen":   req.LastSeen,
			"attempts":    req.Attempts,
			"conflict":    conflict,
		})
	}

	writeWebuiJSON(w, map[string]any{"service-requests": out})
}

type webUIServiceRequestRef struct {
	Owner   string `json:"owner"`
	Service string `json:"service"`
}

func readWebUIServiceRequestRef(w http.ResponseWriter, r *http.Request) (webUIServiceRequestRef, bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return webUIServiceRequestRef{}, false
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))

	if err != nil {
		writeWebuiError(w, http.StatusBadRequest, "reading request: "+err.Error())
		return webUIServiceRequestRef{}, false
	}

	var ref webUIServiceRequestRef

	if err := json.Unmarshal(body, &ref); err != nil {
		writeWebuiError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return webUIServiceRequestRef{}, false
	}

	ref.Owner = strings.TrimSpace(ref.Owner)
	ref.Service = strings.TrimSpace(ref.Service)

	if config.ValidateName(ref.Owner) != nil || config.ValidateName(ref.Service) != nil {
		writeWebuiError(w, http.StatusBadRequest, "invalid owner or service name")
		return webUIServiceRequestRef{}, false
	}

	return ref, true
}

// handleWebUIServiceAccept accepts a pending service configuration request:
// it re-checks conflicts against the current configuration, writes a new
// service entry with safe owner-only access and admin-only fields empty,
// saves atomically and removes the pending request.
func (s *Server) handleWebUIServiceAccept(w http.ResponseWriter, r *http.Request) {
	ref, ok := readWebUIServiceRequestRef(w, r)

	if !ok {
		return
	}

	if s.opts.ConfigPath == "" {
		writeWebuiError(w, http.StatusInternalServerError, "server has no configuration file path")
		return
	}

	if s.serviceRequests == nil {
		writeWebuiError(w, http.StatusNotFound, "no such service request")
		return
	}

	// Serialize with the other configuration writers from the state read
	// through the atomic save and reload.
	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	req, found := s.serviceRequests.Get(ref.Owner, ref.Service)

	if !found {
		writeWebuiError(w, http.StatusNotFound, "no such service request")
		return
	}

	if err := validateStoredServiceRequest(req); err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, "service request invalid: "+err.Error())
		return
	}

	cur, _, err := s.readConfigForEdit()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if cur.ClientByName(req.Owner) == nil {
		writeWebuiError(w, http.StatusConflict, "client is no longer configured")
		return
	}

	if conflict := servicePortConflict(cur, req.Owner, req.Service, req.Ports); conflict != "" {
		writeWebuiError(w, http.StatusConflict, "conflict: "+conflict)
		return
	}

	next := *cur
	next.Services = append([]config.ServiceConfig(nil), cur.Services...)

	sc := config.ServiceConfig{
		Name:        req.Service,
		Description: req.Description,
		Icon:        req.Icon,
		HTTP:        req.HTTP,
		Owner:       req.Owner,
		// Owner-only access: the client cannot choose access. The admin can
		// widen it (and set sound / notification-url / listen-address) later
		// in the normal service editor.
		Access: config.Access{Clients: []string{req.Owner}},
	}

	for _, p := range req.Ports {
		sc.Ports = append(sc.Ports, config.ServicePortConfig{
			Port:     p.Port,
			Protocol: strings.ToLower(strings.TrimSpace(p.Protocol)),
		})
	}

	next.Services = append(next.Services, sc)

	if err := next.Validate(); err != nil {
		writeWebuiError(w, http.StatusUnprocessableEntity, "configuration invalid: "+err.Error())
		return
	}

	out, err := next.Marshal()

	if err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "encoding configuration: "+err.Error())
		return
	}

	if err := saveConfigAtomic(s.opts.ConfigPath, out); err != nil {
		writeWebuiError(w, http.StatusInternalServerError, "writing configuration file: "+err.Error())
		return
	}

	s.serviceRequests.Remove(req.Owner, req.Service)
	s.reloadLocked()
	s.log.Printf("web UI: accepted service configuration request %q for %q", req.Service, req.Owner)

	writeWebuiJSON(w, map[string]any{"ok": true})
}

// handleWebUIServiceReject discards a pending service configuration request
// and pushes the updated status to the owning client.
func (s *Server) handleWebUIServiceReject(w http.ResponseWriter, r *http.Request) {
	ref, ok := readWebUIServiceRequestRef(w, r)

	if !ok {
		return
	}

	if s.serviceRequests == nil {
		writeWebuiError(w, http.StatusNotFound, "no such service request")
		return
	}

	// Serialize with accept so a reject cannot race an in-flight approval.
	configWriteMu.Lock()

	_, found := s.serviceRequests.Get(ref.Owner, ref.Service)
	if found {
		s.serviceRequests.Remove(ref.Owner, ref.Service)
	}

	configWriteMu.Unlock()

	if !found {
		writeWebuiError(w, http.StatusNotFound, "no such service request")
		return
	}

	s.sendServiceConfigStatusToOwner(ref.Owner)
	s.log.Printf("web UI: rejected service configuration request %q for %q", ref.Service, ref.Owner)

	writeWebuiJSON(w, map[string]any{"ok": true})
}
