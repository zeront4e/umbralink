package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// ServiceRequestFileName is the file (next to the config file) that persists
// pending service configuration requests.
const ServiceRequestFileName = "service-requests.json"

// Service request store limits.
const (
	// serviceRequestCap bounds pending service requests across all clients.
	// New requests are refused at the cap instead of evicting pending ones.
	serviceRequestCap = 256
	// serviceRequestPerOwnerCap bounds pending requests for one client.
	serviceRequestPerOwnerCap = maxAnnouncedServices
	// serviceRequestFlushDelay debounces persistence while a client is
	// announcing services.
	serviceRequestFlushDelay = time.Second
	// maxServiceRequestTotalIconBytes bounds the icon payload stored across
	// all pending requests (64 MiB). Requests that would exceed it keep their
	// base info but drop the suggested icon.
	maxServiceRequestTotalIconBytes = 64 << 20
)

// ServiceRequest is one announced service that is not (yet) configured on the
// server. It carries only client-supplied base information: access, sound,
// notification URL and listen address remain server-admin-only fields.
type ServiceRequest struct {
	Owner       string                 `json:"owner"`
	Service     string                 `json:"service"`
	Description string                 `json:"description,omitempty"`
	HTTP        bool                   `json:"http,omitempty"`
	Ports       []protocol.ServicePort `json:"ports"`
	Icon        string                 `json:"icon,omitempty"`
	FirstSeen   time.Time              `json:"first-seen"`
	LastSeen    time.Time              `json:"last-seen"`
	Attempts    int                    `json:"attempts"`
}

func serviceRequestKey(owner, service string) string {
	return owner + "\x00" + service
}

// serviceRequestStore records unconfigured services announced by clients.
// Like joinStore it persists the map to a JSON file next to the config
// (debounced, flushed on Flush/Close).
type serviceRequestStore struct {
	mu         sync.Mutex
	path       string
	reqs       map[string]ServiceRequest
	dirty      bool
	flushTimer *time.Timer
	closed     bool
	log        *log.Logger
}

func newServiceRequestStore(path string, logger *log.Logger) *serviceRequestStore {
	s := &serviceRequestStore{
		path: path,
		reqs: make(map[string]ServiceRequest),
		log:  logger,
	}

	s.load()

	return s
}

func (s *serviceRequestStore) logf(format string, args ...any) {
	if s.log != nil {
		s.log.Printf(format, args...)
	}
}

func normalizeServicePorts(ports []protocol.ServicePort) []protocol.ServicePort {
	out := make([]protocol.ServicePort, 0, len(ports))

	for _, p := range ports {
		out = append(out, protocol.ServicePort{
			Port:     p.Port,
			Protocol: strings.ToLower(strings.TrimSpace(p.Protocol)),
		})
	}

	return out
}

func servicePortKey(p protocol.ServicePort) string {
	return fmt.Sprintf("%d/%s", p.Port, strings.ToLower(strings.TrimSpace(p.Protocol)))
}

func sameServicePorts(a, b []protocol.ServicePort) bool {
	if len(a) != len(b) {
		return false
	}

	seen := make(map[string]bool, len(a))

	for _, p := range a {
		seen[servicePortKey(p)] = true
	}

	for _, p := range b {
		if !seen[servicePortKey(p)] {
			return false
		}
	}

	return len(seen) == len(a)
}

// validateStoredServiceRequest checks a persisted request before trusting it.
func validateStoredServiceRequest(r ServiceRequest) error {
	if err := config.ValidateName(r.Owner); err != nil {
		return fmt.Errorf("invalid owner: %w", err)
	}

	if err := config.ValidateName(r.Service); err != nil {
		return fmt.Errorf("invalid service: %w", err)
	}

	if len(r.Description) > maxAnnouncedDescription {
		return fmt.Errorf("description too long")
	}

	if len(r.Ports) == 0 || len(r.Ports) > maxAnnouncedPorts {
		return fmt.Errorf("invalid port count %d", len(r.Ports))
	}

	seen := make(map[string]bool, len(r.Ports))

	for _, p := range r.Ports {
		proto := strings.ToLower(strings.TrimSpace(p.Protocol))

		if p.Port < 1 || p.Port > 65535 || (proto != "tcp" && proto != "udp") {
			return fmt.Errorf("invalid port %d/%s", p.Port, p.Protocol)
		}

		key := fmt.Sprintf("%d/%s", p.Port, proto)

		if seen[key] {
			return fmt.Errorf("duplicate port %s", key)
		}

		seen[key] = true
	}

	if r.Icon != "" {
		if err := config.ValidateIcon(r.Icon); err != nil {
			return fmt.Errorf("invalid icon: %w", err)
		}
	}

	return nil
}

func (s *serviceRequestStore) load() {
	if s.path == "" {
		return
	}

	data, err := os.ReadFile(s.path)

	if err != nil {
		return
	}

	var out []ServiceRequest

	if err := json.Unmarshal(data, &out); err != nil {
		s.logf("ignoring unreadable %s: %v", ServiceRequestFileName, err)
		return
	}

	for _, r := range out {
		r.Ports = normalizeServicePorts(r.Ports)

		if err := validateStoredServiceRequest(r); err != nil {
			s.logf("dropping persisted service request %q/%q: %v", r.Owner, r.Service, err)
			continue
		}

		key := serviceRequestKey(r.Owner, r.Service)

		if _, exists := s.reqs[key]; exists {
			continue
		}

		if len(s.reqs) >= serviceRequestCap || s.countOwnerLocked(r.Owner) >= serviceRequestPerOwnerCap {
			continue
		}

		s.reqs[key] = r
	}
}

func (s *serviceRequestStore) saveLocked() {
	if s.path == "" {
		return
	}

	out := make([]ServiceRequest, 0, len(s.reqs))

	for _, r := range s.reqs {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Owner != out[j].Owner {
			return out[i].Owner < out[j].Owner
		}

		return out[i].Service < out[j].Service
	})

	data, err := json.MarshalIndent(out, "", "  ")

	if err != nil {
		return
	}

	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(s.path), "."+filepath.Base(s.path)+".tmp-*")

	if err != nil {
		return
	}

	name := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}

	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}

	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return
	}

	if err := os.Chmod(name, 0o600); err != nil {
		os.Remove(name)
		return
	}

	if err := os.Rename(name, s.path); err != nil {
		os.Remove(name)
	}
}

func (s *serviceRequestStore) scheduleSaveLocked() {
	if s.path == "" || s.closed {
		return
	}

	s.dirty = true

	if s.flushTimer != nil {
		s.flushTimer.Stop()
	}

	s.flushTimer = time.AfterFunc(serviceRequestFlushDelay, s.flush)
}

func (s *serviceRequestStore) flush() {
	s.mu.Lock()

	defer s.mu.Unlock()

	s.flushLocked()
}

func (s *serviceRequestStore) flushLocked() {
	if s.path == "" || !s.dirty {
		return
	}

	s.dirty = false

	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}

	s.saveLocked()
}

func (s *serviceRequestStore) Flush() { s.flush() }

func (s *serviceRequestStore) Close() {
	s.mu.Lock()

	defer s.mu.Unlock()

	s.closed = true

	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}

	s.flushLocked()
}

// configuredServiceMatch reports whether the client's configured services
// already cover exactly this service name and port/protocol set.
func configuredServiceMatch(cfg *config.File, owner, service string, ports []protocol.ServicePort) bool {
	for _, sc := range cfg.ServicesForOwner(owner) {
		if sc.Name != service {
			continue
		}

		cfgPorts := make([]protocol.ServicePort, 0, len(sc.Ports))

		for _, p := range sc.Ports {
			cfgPorts = append(cfgPorts, protocol.ServicePort{Port: p.Port, Protocol: p.Protocol})
		}

		return sameServicePorts(cfgPorts, ports)
	}

	return false
}

// servicePortConflict returns a human-readable conflict reason when accepting
// a service request with the given owner/name/ports into cfg would collide
// with an existing configured service of that owner.
func servicePortConflict(cfg *config.File, owner, service string, ports []protocol.ServicePort) string {
	for _, sc := range cfg.ServicesForOwner(owner) {
		if sc.Name == service {
			return fmt.Sprintf("service %q is already configured for %s", service, owner)
		}
	}

	used := make(map[string]string)

	for _, sc := range cfg.ServicesForOwner(owner) {
		for _, p := range sc.Ports {
			used[servicePortKey(protocol.ServicePort{Port: p.Port, Protocol: p.Protocol})] = sc.Name
		}
	}

	for _, p := range ports {
		key := servicePortKey(p)

		if other, ok := used[key]; ok {
			return fmt.Sprintf("port %s is already assigned to service %q", key, other)
		}
	}

	return ""
}

// SyncOwner reconciles the pending requests for owner with its latest
// announcement. Services matching an existing configured service are dropped
// from the store (they are already allowed); unconfigured announced services
// are upserted. Pending requests for services no longer announced by owner
// are removed. The returned slice reports the store's view for this owner.
func (s *serviceRequestStore) SyncOwner(owner string, services []protocol.Service, cfg *config.File, now time.Time) {
	s.mu.Lock()

	defer s.mu.Unlock()

	changed := false
	announced := make(map[string]bool, len(services))

	for _, svc := range services {
		announced[svc.Name] = true

		key := serviceRequestKey(owner, svc.Name)

		if len(svc.Ports) == 0 {
			if _, had := s.reqs[key]; had {
				delete(s.reqs, key)
				changed = true
			}

			continue
		}

		if configuredServiceMatch(cfg, owner, svc.Name, svc.Ports) {
			if _, had := s.reqs[key]; had {
				delete(s.reqs, key)
				changed = true
			}

			continue
		}

		r, exists := s.reqs[key]

		if !exists {
			// Refuse brand-new requests when the store or this owner's
			// bucket is full rather than evicting pending requests.
			if len(s.reqs) >= serviceRequestCap || s.countOwnerLocked(owner) >= serviceRequestPerOwnerCap {
				continue
			}

			r = ServiceRequest{
				Owner:     owner,
				Service:   svc.Name,
				FirstSeen: now,
			}
		}

		r.Description = svc.Description
		r.HTTP = svc.HTTP
		r.Ports = normalizeServicePorts(svc.Ports)
		r.Icon = svc.Icon
		r.LastSeen = now
		r.Attempts++

		s.reqs[key] = r
		changed = true
	}

	// Remove pending requests for services this owner no longer announces.
	for key, r := range s.reqs {
		if r.Owner == owner && !announced[r.Service] {
			delete(s.reqs, key)
			changed = true
		}
	}

	if !changed {
		return
	}

	s.enforceIconBudgetLocked(owner)
	s.scheduleSaveLocked()
}

func (s *serviceRequestStore) countOwnerLocked(owner string) int {
	n := 0

	for _, r := range s.reqs {
		if r.Owner == owner {
			n++
		}
	}

	return n
}

// enforceIconBudgetLocked drops suggested icons when the global pending icon
// budget would be exceeded. Base information is kept so the admin still sees
// the request. The caller must hold s.mu.
func (s *serviceRequestStore) enforceIconBudgetLocked(owner string) {
	total := 0

	keys := make([]string, 0, len(s.reqs))

	for key := range s.reqs {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	// Count the other owners' icons first. The current owner's icons are
	// trimmed when the budget is tight.
	for _, key := range keys {
		r := s.reqs[key]

		if r.Owner != owner {
			total += len(r.Icon)
		}
	}

	for _, key := range keys {
		r := s.reqs[key]

		if r.Owner != owner || r.Icon == "" {
			continue
		}

		if total+len(r.Icon) > maxServiceRequestTotalIconBytes {
			r.Icon = ""
			s.reqs[key] = r
			continue
		}

		total += len(r.Icon)
	}
}

// List returns all pending requests, most recently seen first.
func (s *serviceRequestStore) List() []ServiceRequest {
	s.mu.Lock()

	defer s.mu.Unlock()

	out := make([]ServiceRequest, 0, len(s.reqs))

	for _, r := range s.reqs {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}

		if out[i].Owner != out[j].Owner {
			return out[i].Owner < out[j].Owner
		}

		return out[i].Service < out[j].Service
	})

	return out
}

func (s *serviceRequestStore) Get(owner, service string) (ServiceRequest, bool) {
	s.mu.Lock()

	defer s.mu.Unlock()

	r, ok := s.reqs[serviceRequestKey(owner, service)]

	return r, ok
}

func (s *serviceRequestStore) Has(owner, service string) bool {
	_, ok := s.Get(owner, service)

	return ok
}

func (s *serviceRequestStore) Remove(owner, service string) {
	s.mu.Lock()

	defer s.mu.Unlock()

	key := serviceRequestKey(owner, service)

	if _, ok := s.reqs[key]; !ok {
		return
	}

	delete(s.reqs, key)

	if s.path != "" && !s.closed {
		s.dirty = false

		if s.flushTimer != nil {
			s.flushTimer.Stop()
			s.flushTimer = nil
		}

		s.saveLocked()
	}
}

// RemoveSatisfied removes any pending request now covered by cfg, or whose
// owner is no longer a configured client. It returns whether anything
// changed.
func (s *serviceRequestStore) RemoveSatisfied(cfg *config.File) bool {
	s.mu.Lock()

	defer s.mu.Unlock()

	changed := false

	for key, r := range s.reqs {
		if cfg.ClientByName(r.Owner) == nil {
			delete(s.reqs, key)
			changed = true
			continue
		}

		if configuredServiceMatch(cfg, r.Owner, r.Service, r.Ports) {
			delete(s.reqs, key)
			changed = true
		}
	}

	if changed {
		s.scheduleSaveLocked()
	}

	return changed
}

// serviceConfigStates computes the per-service status snapshot for a client
// from its announced services and the current config/store state.
func (s *Server) serviceConfigStates(owner string, announced []protocol.Service, cfg *config.File) []protocol.ServiceConfigState {
	out := make([]protocol.ServiceConfigState, 0, len(announced))

	for _, svc := range announced {
		state := protocol.ServiceConfigState{Name: svc.Name}

		if configuredServiceMatch(cfg, owner, svc.Name, svc.Ports) {
			state.State = protocol.ServiceConfigAllowed
		} else if reason := servicePortConflict(cfg, owner, svc.Name, svc.Ports); reason != "" {
			state.State = protocol.ServiceConfigConflict
			state.Detail = reason
		} else if s.serviceRequests != nil && s.serviceRequests.Has(owner, svc.Name) {
			state.State = protocol.ServiceConfigPending
		} else {
			state.State = protocol.ServiceConfigNotConfigured
		}

		out = append(out, state)
	}

	return out
}

// sendServiceConfigStatus pushes the current status snapshot to one session
// when it advertised the service-config-requests capability.
func (s *Server) sendServiceConfigStatus(sess *session, cfg *config.File, announced []protocol.Service) {
	if sess == nil || !sess.serviceConfigRequests {
		return
	}

	status := protocol.ServiceConfigStatus{
		Services: s.serviceConfigStates(sess.name, announced, cfg),
	}

	if err := sess.sendJSON(protocol.TypeServiceConfigStatus, &status); err != nil {
		sess.log.Printf("send service config status to %s: %v", sess.name, err)
	}
}

// syncServiceRequests reconciles the pending service requests for owner with
// its latest validated announcement.
func (s *Server) syncServiceRequests(owner string, services []protocol.Service) {
	if s.serviceRequests == nil {
		return
	}

	cfg := s.snapshot()

	s.serviceRequests.SyncOwner(owner, services, cfg, time.Now())
}

// sendServiceConfigStatusToOwner sends status to the owner's live session.
func (s *Server) sendServiceConfigStatusToOwner(owner string) {
	s.state.mu.RLock()
	sess := s.state.live[owner]
	announced := append([]protocol.Service(nil), s.state.announced[owner]...)
	cfg := s.state.cfg
	s.state.mu.RUnlock()

	if sess != nil {
		s.sendServiceConfigStatus(sess, cfg, announced)
	}
}

// broadcastServiceConfigStatus sends updated status snapshots to every live
// client that advertised support.
func (s *Server) broadcastServiceConfigStatus() {
	s.state.mu.RLock()

	type target struct {
		sess      *session
		announced []protocol.Service
	}

	targets := make([]target, 0, len(s.state.live))

	for name, sess := range s.state.live {
		if sess == nil || !sess.serviceConfigRequests {
			continue
		}

		targets = append(targets, target{
			sess:      sess,
			announced: append([]protocol.Service(nil), s.state.announced[name]...),
		})
	}

	cfg := s.state.cfg
	s.state.mu.RUnlock()

	for _, t := range targets {
		s.sendServiceConfigStatus(t.sess, cfg, t.announced)
	}
}
