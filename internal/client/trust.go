package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

// TrustState is the user's verification state for one peer identity.
type TrustState string

const (
	// TrustUnverified means the user has not compared this peer's
	// fingerprint out of band. Traffic still flows (the server directory is
	// the default trust source), but an active malicious server could
	// impersonate the peer.
	TrustUnverified TrustState = "unverified"
	// TrustVerified means the user marked this exact key verified. A later
	// key change is detected (TrustChanged) and, in strict mode, refused.
	TrustVerified TrustState = "verified"
	// TrustChanged means a previously verified peer now advertises a
	// different key. The user must re-verify the new fingerprint.
	TrustChanged TrustState = "changed"
)

// PeerTrust is one persisted peer-verification record.
type PeerTrust struct {
	// Server scopes the record to one server (host:port). The same peer name
	// on another server is a different identity.
	Server string `json:"server"`
	// Peer is the client name.
	Peer string `json:"peer"`
	// Fingerprint is the fingerprint of Key.
	Fingerprint string `json:"fingerprint"`
	// Key is the composite public-key token last seen (or the verified one).
	Key string `json:"key"`
	// VerifiedAt is when the user marked the key verified (zero = not
	// verified).
	VerifiedAt time.Time `json:"verified-at,omitempty"`
	// FirstSeen/LastSeen track when the peer key was first and last seen.
	FirstSeen time.Time `json:"first-seen"`
	LastSeen  time.Time `json:"last-seen"`
}

// Verified reports whether the record carries a manual verification.
func (p PeerTrust) Verified() bool { return !p.VerifiedAt.IsZero() }

// maxTrustEntries bounds the persisted trust store. A malicious server can
// advertise an endless stream of fresh peer names. Without a cap each topology
// update would grow trust.json and rewrite it synchronously.
const maxTrustEntries = 4096

// TrustStore persists peer verification decisions (trust.json in the client
// data directory). It is safe for concurrent use.
type TrustStore struct {
	mu      sync.Mutex
	path    string
	entries map[string]PeerTrust // key: server + "\x00" + peer
	epoch   atomic.Uint64
}

// Epoch returns a monotonically increasing counter bumped whenever a
// verification decision changes (Verify/Forget). Peer managers capture it
// before a pairing handshake and refuse to install a pair if it changed while
// the handshake was in flight.
func (t *TrustStore) Epoch() uint64 {
	if t == nil {
		return 0
	}

	return t.epoch.Load()
}

// NewTrustStore opens (or creates in memory) the trust store at path. An empty
// path uses the default location.
func NewTrustStore(path string) (*TrustStore, error) {
	if path == "" {
		p, err := defaultPath("trust.json")

		if err != nil {
			return nil, err
		}

		path = p
	}

	t := &TrustStore{path: path, entries: make(map[string]PeerTrust)}

	if err := t.load(); err != nil {
		return nil, err
	}

	return t, nil
}

// Path returns the store file path.
func (t *TrustStore) Path() string { return t.path }

func trustKey(server, peer string) string { return server + "\x00" + peer }

func (t *TrustStore) load() error {
	data, err := readFileLimited(t.path, maxStoreBytes)

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	var out []PeerTrust

	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("corrupt trust store: %w", err)
	}

	for _, e := range out {
		if e.Server == "" || e.Peer == "" || e.Key == "" {
			return fmt.Errorf("corrupt trust store: record with missing server/peer/key")
		}

		pub, err := security.ParsePublicKey(e.Key)

		if err != nil {
			return fmt.Errorf("corrupt trust store: peer %q on %q: %w", e.Peer, e.Server, err)
		}

		fp := security.PublicKeyFingerprint(pub)

		if e.Fingerprint != "" && e.Fingerprint != fp {
			return fmt.Errorf("corrupt trust store: peer %q on %q: fingerprint does not match key", e.Peer, e.Server)
		}

		e.Fingerprint = fp
		e.Key = security.EncodePublicKey(pub)
		t.entries[trustKey(e.Server, e.Peer)] = e
	}

	return nil
}

// saveLocked persists the store atomically. The caller must hold t.mu.
func (t *TrustStore) saveLocked() error {
	if t.path == "" {
		return nil
	}

	out := make([]PeerTrust, 0, len(t.entries))

	for _, e := range t.entries {
		out = append(out, e)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}

		return out[i].Peer < out[j].Peer
	})

	data, err := json.MarshalIndent(out, "", "  ")

	if err != nil {
		return err
	}

	if dir := filepath.Dir(t.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	return writeFileAtomic(t.path, append(data, '\n'))
}

// canonicalTrustKey validates and canonicalizes a composite public key token.
func canonicalTrustKey(key string) (string, string, bool) {
	pub, err := security.ParsePublicKey(key)

	if err != nil {
		return "", "", false
	}

	return security.EncodePublicKey(pub), security.PublicKeyFingerprint(pub), true
}

// State returns the verification state for a peer advertising key.
func (t *TrustStore) State(server, peer, key string) TrustState {
	t.mu.Lock()

	defer t.mu.Unlock()

	e, ok := t.entries[trustKey(server, peer)]

	if !ok || !e.Verified() {
		return TrustUnverified
	}

	if canon, _, valid := canonicalTrustKey(key); valid && e.Key == canon {
		return TrustVerified
	}

	return TrustChanged
}

// PinnedKey returns the key the user verified for a peer, if any.
func (t *TrustStore) PinnedKey(server, peer string) (string, bool) {
	t.mu.Lock()

	defer t.mu.Unlock()

	e, ok := t.entries[trustKey(server, peer)]

	if !ok || !e.Verified() {
		return "", false
	}

	return e.Key, true
}

// ExpectedKey returns the key to authenticate the peer with: the pinned key
// when one exists, otherwise the advertised (server-directory) key. The state
// is the verification state of the advertised key.
func (t *TrustStore) ExpectedKey(server, peer, advertised string) (string, TrustState) {
	t.mu.Lock()

	defer t.mu.Unlock()

	e, ok := t.entries[trustKey(server, peer)]

	if !ok || !e.Verified() {
		return advertised, TrustUnverified
	}

	if canon, _, valid := canonicalTrustKey(advertised); valid && e.Key == canon {
		return e.Key, TrustVerified
	}

	return e.Key, TrustChanged
}

// RecordSeen records the key a peer advertised in the latest topology. For an
// unverified entry the key is updated (the user has not pinned anything yet);
// for a verified entry the pinned key is kept so a change stays visible.
func (t *TrustStore) RecordSeen(server, peer, key string) {
	if server == "" || peer == "" || key == "" {
		return
	}

	canon, fp, ok := canonicalTrustKey(key)

	if !ok {
		return
	}

	now := time.Now()

	t.mu.Lock()

	defer t.mu.Unlock()

	k := trustKey(server, peer)

	e, exists := t.entries[k]

	if !exists {
		if len(t.entries) >= maxTrustEntries {
			return
		}

		t.entries[k] = PeerTrust{
			Server:      server,
			Peer:        peer,
			Fingerprint: fp,
			Key:         canon,
			FirstSeen:   now,
			LastSeen:    now,
		}

		_ = t.saveLocked()

		return
	}

	changed := false

	if !e.Verified() && e.Key != canon {
		e.Key = canon
		e.Fingerprint = fp
		changed = true
	}

	e.LastSeen = now

	t.entries[k] = e

	if changed {
		_ = t.saveLocked()
	}
}

// PeerSeen is one peer key observed in a topology update.
type PeerSeen struct {
	Peer string
	Key  string
}

// RecordSeenMany records many peer keys seen in one topology update with at
// most one persistence write, and only the first maxPeers unique peers.
func (t *TrustStore) RecordSeenMany(server string, seen []PeerSeen, maxPeers int) {
	if server == "" || len(seen) == 0 {
		return
	}

	now := time.Now()
	changed := false

	t.mu.Lock()
	defer t.mu.Unlock()

	added := 0

	for _, item := range seen {
		if item.Peer == "" || item.Key == "" {
			continue
		}

		canon, fp, ok := canonicalTrustKey(item.Key)

		if !ok {
			continue
		}

		k := trustKey(server, item.Peer)
		e, exists := t.entries[k]

		if !exists && ((maxPeers > 0 && added >= maxPeers) || len(t.entries) >= maxTrustEntries) {
			continue
		}

		if !exists {
			t.entries[k] = PeerTrust{
				Server: server, Peer: item.Peer, Fingerprint: fp, Key: canon,
				FirstSeen: now, LastSeen: now,
			}
			changed = true
			added++
			continue
		}

		if !e.Verified() && e.Key != canon {
			e.Key = canon
			e.Fingerprint = fp
			e.LastSeen = now
			t.entries[k] = e
			changed = true
			continue
		}

		e.LastSeen = now
		t.entries[k] = e
	}

	if changed {
		_ = t.saveLocked()
	}
}

// Verify marks the peer's current key as manually verified.
func (t *TrustStore) Verify(server, peer, key string) error {
	canon, fp, ok := canonicalTrustKey(key)

	if !ok {
		return errors.New("cannot verify peer: invalid public key")
	}

	if server == "" || peer == "" {
		return errors.New("cannot verify peer: server and peer name are required")
	}

	now := time.Now()

	t.mu.Lock()

	defer t.mu.Unlock()

	k := trustKey(server, peer)

	e := t.entries[k]

	e.Server = server
	e.Peer = peer
	e.Key = canon
	e.Fingerprint = fp
	e.VerifiedAt = now
	e.LastSeen = now

	if e.FirstSeen.IsZero() {
		e.FirstSeen = now
	}

	t.entries[k] = e

	t.epoch.Add(1)

	return t.saveLocked()
}

// Forget removes the verification (and the record) for a peer.
func (t *TrustStore) Forget(server, peer string) error {
	t.mu.Lock()

	defer t.mu.Unlock()

	k := trustKey(server, peer)

	if _, ok := t.entries[k]; !ok {
		return nil
	}

	delete(t.entries, k)

	t.epoch.Add(1)

	return t.saveLocked()
}

// Entries returns all records for one server, sorted by peer name.
func (t *TrustStore) Entries(server string) []PeerTrust {
	t.mu.Lock()

	defer t.mu.Unlock()

	out := make([]PeerTrust, 0, len(t.entries))

	for _, e := range t.entries {
		if server == "" || e.Server == server {
			out = append(out, e)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}

		return out[i].Peer < out[j].Peer
	})

	return out
}
