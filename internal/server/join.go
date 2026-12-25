package server

import (
	"encoding/json"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// JoinRequestFileName is the file (next to the config file) that persists
// pending join requests.
const JoinRequestFileName = "join-requests.json"

// joinRequestCap limits how many pending requests are kept. Once it is
// reached, new requests are refused (existing pending requests are never
// evicted by an attacker-driven flood).
const joinRequestCap = 256

// joinFlushDelay is how long after the last change the pending requests are
// persisted. Debouncing avoids rewriting the file on every inbound join
// attempt, which an attacker on the join path could otherwise use to force a
// file write per connection.
const joinFlushDelay = time.Second

// joinIPBudget / joinIPWindow bound how many brand-new keys a single source
// IP may record within the window, so one address cannot enumerate keys,
// fill the pending list, or drive persistence.
const (
	joinIPBudget = 64
	joinIPWindow = time.Minute
)

// ipKey normalises a "host:port" remote address to a rate-limit key so the
// per-IP budget is not split across ephemeral ports. IPv4-mapped IPv6
// addresses are unmapped to IPv4, and IPv6 addresses are bucketed by /64 so a
// privacy-address rotation within one subnet cannot bypass the caps.
func ipKey(addr string) string {
	host := addr

	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}

	host = strings.Trim(host, "[]")

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()

		if ip.Is6() {
			return netip.PrefixFrom(ip, 64).Masked().String()
		}

		return ip.String()
	}

	return host
}

// JoinRequest is one recorded, not-yet-approved join attempt: a client that
// presented a validly signed key that is not (yet) registered in the
// configuration.
type JoinRequest struct {
	// Fingerprint is the security.PublicKeyFingerprint of the public key;
	// it is the stable identity of the request (and of the client's key).
	Fingerprint string `json:"fingerprint"`
	// Name is the client name the client signed with. Approving the request
	// registers the client under this name.
	Name string `json:"name"`
	// PublicKey is the base64 Ed25519 public key.
	PublicKey string `json:"public-key"`
	// CreatedAt is the key creation time claimed by the client.
	CreatedAt time.Time `json:"created-at"`
	// FirstSeen/LastSeen are when the request was first and last recorded.
	FirstSeen time.Time `json:"first-seen"`
	LastSeen  time.Time `json:"last-seen"`
	// Source is the remote address that sent the last request.
	Source string `json:"source,omitempty"`
	// Attempts is how many times this key has been seen.
	Attempts int `json:"attempts"`
}

// ShortID returns the short key-id shown in the UI and printed by clients
// (first 12 characters of the fingerprint).
func (r JoinRequest) ShortID() string {
	return security.ShortKeyID(r.Fingerprint)
}

// ipWindow tracks the times a source IP first recorded brand-new keys, used
// to rate-limit new join requests per IP over a sliding window.
type ipWindow struct {
	timestamps []time.Time
}

// joinStore records join requests from unregistered clients. All access goes
// through the mutex. The map is persisted to a JSON file next to the config
// (debounced, and flushed on Flush/Close).
type joinStore struct {
	mu         sync.Mutex
	path       string                 // empty = in-memory only
	reqs       map[string]JoinRequest // keyed by fingerprint
	byIP       map[string]*ipWindow   // new-key timestamps per source IP
	dirty      bool                   // changes pending persistence
	flushTimer *time.Timer            // pending debounced persist
	closed     bool

	// expiry is the join-request expiry (server config) last seen by Record.
	// List prunes entries not seen within it, so expired garbage cannot hold
	// slots at the cap when only List/Get are ever called. Zero disables the
	// pruning.
	expiry time.Duration
	// log, when set (by the server), receives diagnostics from load.
	log *log.Logger
}

// logf emits a diagnostic when a logger is attached (nil-safe for tests).
func (s *joinStore) logf(format string, args ...any) {
	if s.log != nil {
		s.log.Printf(format, args...)
	}
}

func newJoinStore(path string) *joinStore {
	return newJoinStoreWith(path, nil, 0)
}

func newJoinStoreWith(path string, logger *log.Logger, expiry time.Duration) *joinStore {
	s := &joinStore{
		path:   path,
		reqs:   make(map[string]JoinRequest),
		byIP:   make(map[string]*ipWindow),
		log:    logger,
		expiry: expiry,
	}

	s.load()

	if expiry > 0 {
		s.pruneExpiredLocked(time.Now())
	}

	return s
}

// pruneExpiredLocked removes entries not seen within the remembered expiry.
func (s *joinStore) pruneExpiredLocked(now time.Time) {
	if s.expiry <= 0 {
		return
	}

	for k, r := range s.reqs {
		if r.LastSeen.Add(s.expiry).Before(now) {
			delete(s.reqs, k)
		}
	}
}

// load reads persisted requests (missing or unreadable file = empty).
func (s *joinStore) load() {
	if s.path == "" {
		return
	}

	data, err := os.ReadFile(s.path)

	if err != nil {
		return
	}

	var out []JoinRequest

	if err := json.Unmarshal(data, &out); err != nil {
		return
	}

	if len(s.reqs) >= joinRequestCap {
		return
	}

	for _, r := range out {
		if len(s.reqs) >= joinRequestCap {
			break
		}

		if r.Fingerprint == "" || r.Name == "" || r.PublicKey == "" {
			continue
		}

		// The persisted fingerprint and name are not trusted: the fingerprint
		// must derive from the stored public key and the name must be a valid
		// client name. A hand-edited (or corrupted) file must not be able to
		// attach a request to a key it does not actually hold, or to register
		// a client under an invalid name.
		pub, err := security.ParsePublicKey(r.PublicKey)

		if err != nil {
			s.logf("dropping persisted join request with unparseable key (fingerprint %q)", r.Fingerprint)
			continue
		}

		if fp := security.PublicKeyFingerprint(pub); fp != r.Fingerprint {
			s.logf("dropping persisted join request: fingerprint %q does not match its public key (derived %q)", r.Fingerprint, fp)
			continue
		}

		if err := config.ValidateName(r.Name); err != nil {
			s.logf("dropping persisted join request with invalid name %q: %v", r.Name, err)
			continue
		}

		s.reqs[r.Fingerprint] = r
	}
}

// saveLocked persists the current set atomically (best effort. A failure
// only means pending requests do not survive a restart). The caller must
// hold s.mu.
func (s *joinStore) saveLocked() {
	if s.path == "" {
		return
	}

	out := make([]JoinRequest, 0, len(s.reqs))

	for _, r := range s.reqs {
		out = append(out, r)
	}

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

// Record adds or updates the join request for the key in auth and returns it.
// Expired requests (older than expiry since last seen) are pruned first. When
// the cap is reached, brand-new requests are refused (nil) rather than
// evicting an existing pending request.
func (s *joinStore) Record(auth protocol.Auth, source string, expiry time.Duration) *JoinRequest {
	pub, err := security.ParsePublicKey(auth.PublicKey)

	if err != nil {
		return nil
	}

	fp := security.PublicKeyFingerprint(pub)

	now := time.Now()

	s.mu.Lock()

	defer s.mu.Unlock()

	if expiry > 0 {
		s.expiry = expiry // remembered so List can prune without a caller

		for k, r := range s.reqs {
			if r.LastSeen.Add(expiry).Before(now) {
				delete(s.reqs, k)
			}
		}
	}

	// Drop per-IP windows with no recent activity so the map stays bounded.
	cutoff := now.Add(-joinIPWindow)

	for ip, w := range s.byIP {
		recent := false

		for _, ts := range w.timestamps {
			if !ts.Before(cutoff) {
				recent = true
				break
			}
		}

		if !recent {
			delete(s.byIP, ip)
		}
	}

	r, ok := s.reqs[fp]

	if !ok {
		// Rate-limit brand-new keys per source IP so one address cannot
		// enumerate keys, fill the pending list, or drive persistence.
		if !s.allowNewLocked(ipKey(source), now) {
			return nil
		}

		r = JoinRequest{
			Fingerprint: fp,
			Name:        auth.ClientName,
			PublicKey:   security.EncodePublicKey(pub),
			CreatedAt:   time.Unix(auth.CreatedAt, 0),
			FirstSeen:   now,
		}

		// Refuse the new request when the store is full instead of evicting
		// the oldest one: eviction would let someone who knows the join token
		// flood the store and erase a legitimate pending request.
		if len(s.reqs) >= joinRequestCap {
			return nil
		}

		s.reqs[fp] = r
	}

	r.LastSeen = now
	r.Source = source
	r.Attempts++

	s.reqs[fp] = r
	s.scheduleSaveLocked()

	stored := r

	return &stored
}

// allowNewLocked records that a brand-new key was seen from the given source
// IP and reports whether it is within the per-IP budget for the sliding
// window. The caller must hold s.mu.
func (s *joinStore) allowNewLocked(ip string, now time.Time) bool {
	w := s.byIP[ip]

	if w == nil {
		w = &ipWindow{}
		s.byIP[ip] = w
	}

	cutoff := now.Add(-joinIPWindow)

	kept := w.timestamps[:0]

	for _, ts := range w.timestamps {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}

	if len(kept) >= joinIPBudget {
		w.timestamps = kept
		return false
	}

	w.timestamps = append(kept, now)

	return true
}

// scheduleSaveLocked arranges a debounced persist of the current set. The
// caller must hold s.mu.
func (s *joinStore) scheduleSaveLocked() {
	if s.path == "" || s.closed {
		return
	}

	s.dirty = true

	if s.flushTimer != nil {
		s.flushTimer.Stop()
	}

	s.flushTimer = time.AfterFunc(joinFlushDelay, s.flush)
}

// flush persists any pending changes (from the debounce timer).
func (s *joinStore) flush() {
	s.mu.Lock()

	defer s.mu.Unlock()

	s.flushLocked()
}

// flushLocked persists any pending changes. The caller must hold s.mu.
func (s *joinStore) flushLocked() {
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

// Flush persists any pending changes now (e.g. before shutdown).
func (s *joinStore) Flush() { s.flush() }

// Close flushes pending changes and disables further persistence.
func (s *joinStore) Close() {
	s.mu.Lock()

	defer s.mu.Unlock()

	s.closed = true

	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}

	s.flushLocked()
}

// List returns all pending requests, most recently seen first. Entries not
// seen within the remembered expiry are pruned on the way: pruning otherwise
// happens only in Record, so a store that is only ever listed would keep
// expired entries filling the cap for the whole expiry window.
func (s *joinStore) List() []JoinRequest {
	s.mu.Lock()

	defer s.mu.Unlock()

	if exp := s.expiry; exp > 0 {
		now := time.Now()

		for k, r := range s.reqs {
			if r.LastSeen.Add(exp).Before(now) {
				delete(s.reqs, k)
			}
		}
	}

	out := make([]JoinRequest, 0, len(s.reqs))

	for _, r := range s.reqs {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })

	return out
}

// Get returns the pending request with the given fingerprint, pruning it if
// it has already expired.
func (s *joinStore) Get(fingerprint string) (JoinRequest, bool) {
	s.mu.Lock()

	defer s.mu.Unlock()

	r, ok := s.reqs[fingerprint]

	if !ok {
		return JoinRequest{}, false
	}

	if s.expiry > 0 && r.LastSeen.Add(s.expiry).Before(time.Now()) {
		delete(s.reqs, fingerprint)

		return JoinRequest{}, false
	}

	return r, true
}

// SetExpiry updates the expiry used by List/Get pruning after a config reload.
func (s *joinStore) SetExpiry(d time.Duration) {
	s.mu.Lock()

	s.expiry = d

	s.mu.Unlock()
}

// Remove deletes the pending request with the given fingerprint and
// persists the change.
func (s *joinStore) Remove(fingerprint string) {
	s.mu.Lock()

	defer s.mu.Unlock()

	if _, ok := s.reqs[fingerprint]; !ok {
		return
	}

	delete(s.reqs, fingerprint)

	s.saveLocked()
}
