package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/webtransport-go"

	"github.com/zeront4e/umbralink/internal/e2e"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// peerManager owns the end-to-end pairings with other clients.
//
// A pairing is established once per peer pair per session (eagerly, when the
// topology announces an online client) and is then used by every data stream
// and datagram between the two clients. All payload encryption uses the
// resulting symmetric keys; no asymmetric operation happens per connection.
type peerManager struct {
	c *Client

	mu         sync.Mutex
	peers      map[string]protocol.Peer // last topology view of client peers
	pairs      map[[e2e.PairIDSize]byte]*e2e.Pair
	pairOwners map[[e2e.PairIDSize]byte]string
	primary    map[string]*e2e.Pair
	primaryK   map[string]string // advertised key used to establish the primary pair
	pending    map[string]*pairCall
	closed     bool
	acceptCh   chan struct{} // bounds concurrent incoming pairing handshakes
}

// pairCall is one in-flight outgoing pairing that concurrent callers can wait
// on instead of starting their own.
type pairCall struct {
	done chan struct{}
	pair *e2e.Pair
	err  error
}

// maxConcurrentAcceptPairings bounds incoming pairing handshakes this client
// will run at once.
const maxConcurrentAcceptPairings = 2

// maxEagerPairings bounds concurrent eager pairings opened after a topology
// update.
const maxEagerPairings = 4

// maxTopologyPeers bounds how many client peers a topology update may
// introduce (defends against a malicious server sending thousands).
const maxTopologyPeers = 256

func newPeerManager(c *Client) *peerManager {
	return &peerManager{
		c:          c,
		peers:      make(map[string]protocol.Peer),
		pairs:      make(map[[e2e.PairIDSize]byte]*e2e.Pair),
		pairOwners: make(map[[e2e.PairIDSize]byte]string),
		primary:    make(map[string]*e2e.Pair),
		primaryK:   make(map[string]string),
		pending:    make(map[string]*pairCall),
		acceptCh:   make(chan struct{}, maxConcurrentAcceptPairings),
	}
}

// e2eIdentity renders this client's identity for the E2E layer.
func (m *peerManager) e2eIdentity() *e2e.Identity {
	id := m.c.opts.Identity

	return &e2e.Identity{Name: id.Name, PrivKey: id.PrivKey, PubKey: id.PubKey}
}

// scope is the trust-store namespace for the connected server.
func (m *peerManager) scope() string { return m.c.serverScope() }

// expectedKey returns the key this client must authenticate peer with, and the
// verification state of the key the server advertised.
func (m *peerManager) expectedKey(peer, advertised string) (string, TrustState) {
	if m.c.trust == nil {
		return advertised, TrustUnverified
	}

	return m.c.trust.ExpectedKey(m.scope(), peer, advertised)
}

// peer returns the cached topology entry for a client peer.
func (m *peerManager) peer(name string) (protocol.Peer, bool) {
	m.mu.Lock()

	defer m.mu.Unlock()

	p, ok := m.peers[name]

	return p, ok
}

// pairByID returns a pairing by its identifier.
func (m *peerManager) pairByID(id [e2e.PairIDSize]byte) (*e2e.Pair, bool) {
	m.mu.Lock()

	defer m.mu.Unlock()

	p, ok := m.pairs[id]

	return p, ok
}

// pairForPeerByIDWait returns the pairing with id only if it belongs to peer,
// waiting briefly for the responder side of the handshake to finish storing it.
func (m *peerManager) pairForPeerByIDWait(id [e2e.PairIDSize]byte, peer string, wait time.Duration) (*e2e.Pair, bool) {
	deadline := time.Now().Add(wait)

	for {
		m.mu.Lock()
		p, ok := m.pairs[id]
		owner := m.pairOwners[id]
		m.mu.Unlock()

		if ok && owner == peer {
			return p, true
		}

		if time.Now().After(deadline) {
			return nil, false
		}

		time.Sleep(5 * time.Millisecond)
	}
}

func (m *peerManager) dropPeerPairsLocked(peer string) {
	for id, owner := range m.pairOwners {
		if owner == peer {
			delete(m.pairs, id)
			delete(m.pairOwners, id)
		}
	}
}

// pairByIDWait returns the pairing with id, waiting briefly for the responder
// side of the handshake to finish storing it. The initiator may open the first
// data stream in the very same moment its handshake completes, a few
// microseconds before the responder's accept path records the pair.
func (m *peerManager) pairByIDWait(id [e2e.PairIDSize]byte, wait time.Duration) (*e2e.Pair, bool) {
	deadline := time.Now().Add(wait)

	for {
		if p, ok := m.pairByID(id); ok {
			return p, true
		}

		if time.Now().After(deadline) {
			return nil, false
		}

		time.Sleep(5 * time.Millisecond)
	}
}

// storePair records a newly established pairing, but only if the peer is
// still online and still advertises the key the handshake authenticated
// against (a topology change while the handshake was in flight invalidates
// it).
func (m *peerManager) storePair(peer, advertisedKey string, pair *e2e.Pair) bool {
	m.mu.Lock()

	defer m.mu.Unlock()

	if m.closed {
		return false
	}

	entry, ok := m.peers[peer]

	if !ok || !entry.Online || entry.Key != advertisedKey {
		return false
	}

	m.pairs[pair.ID()] = pair
	m.pairOwners[pair.ID()] = peer

	if m.primary[peer] == nil {
		m.primary[peer] = pair
		m.primaryK[peer] = advertisedKey
	}

	return true
}

// ensure returns a pairing with peer, establishing one if necessary. It never
// falls back to plaintext.
func (m *peerManager) ensure(ctx context.Context, peer string) (*e2e.Pair, error) {
	if peer == "" {
		return nil, errors.New("e2e: peer name is required")
	}

	m.mu.Lock()

	if p := m.primary[peer]; p != nil {
		m.mu.Unlock()

		return p, nil
	}

	if call := m.pending[peer]; call != nil {
		m.mu.Unlock()

		select {
		case <-call.done:
			return call.pair, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	entry, ok := m.peers[peer]

	if !ok {
		m.mu.Unlock()

		return nil, fmt.Errorf("%w: unknown peer %q", e2e.ErrNoPair, peer)
	}

	call := &pairCall{done: make(chan struct{})}

	m.pending[peer] = call
	m.mu.Unlock()

	pair, err := m.initiate(ctx, peer, entry.Key)

	m.mu.Lock()

	delete(m.pending, peer)

	// Do not install a pair into a manager that was reset (disconnected)
	// while the handshake was in flight: the next session must not reuse a
	// key derived under the old one.
	if err == nil && m.closed {
		err = errors.New("e2e: session closed during pairing")
		pair = nil
	}

	if err == nil {
		cur, ok := m.peers[peer]

		if !ok || !cur.Online || cur.Key != entry.Key {
			err = fmt.Errorf("e2e: peer %q topology changed during pairing", peer)
			pair = nil
		}
	}

	if err == nil {
		m.pairs[pair.ID()] = pair
		m.pairOwners[pair.ID()] = peer
		m.primary[peer] = pair
		m.primaryK[peer] = entry.Key
	}

	call.pair, call.err = pair, err

	close(call.done)

	m.mu.Unlock()

	return pair, err
}

// initiate runs the initiator side of a pairing handshake with peer.
func (m *peerManager) initiate(ctx context.Context, peer, advertised string) (*e2e.Pair, error) {
	expected, state := m.expectedKey(peer, advertised)

	if state == TrustChanged {
		m.c.log.Printf("peer %q advertises a new identity key; authenticating against the verified key", peer)
	}

	if expected == "" {
		return nil, fmt.Errorf("peer %q has no identity key (cannot establish end-to-end encryption)", peer)
	}

	if m.c.opts.RequireVerified && state != TrustVerified {
		return nil, fmt.Errorf("peer %q is not verified (strict mode)", peer)
	}

	pub, err := security.ParsePublicKey(expected)

	if err != nil {
		return nil, fmt.Errorf("peer %q has an invalid identity key: %w", peer, err)
	}

	raw, err := m.c.openPairStream(ctx, peer)

	if err != nil {
		return nil, err
	}

	pair, err := e2e.PairInitiator(ctx, newWTPairConn(raw), m.e2eIdentity(), peer, pub)

	if err != nil {
		raw.CancelRead(0)
		raw.CancelWrite(0)
		_ = raw.Close()
	}

	return pair, err
}

// accept runs the responder side of an incoming pairing stream.
func (m *peerManager) accept(str *webtransport.Stream, hdr protocol.DataHeader) {
	if hdr.Target != m.c.Name() {
		return
	}

	if hdr.Source == "" || hdr.Source == m.c.Name() {
		return
	}

	entry, ok := m.peer(hdr.Source)

	if !ok {
		m.c.log.Printf("incoming pairing from %q: not a known client peer", hdr.Source)

		return
	}

	expected, state := m.expectedKey(hdr.Source, entry.Key)

	if m.c.opts.RequireVerified && state != TrustVerified {
		m.c.log.Printf("refusing incoming pairing from %q: not verified (strict mode)", hdr.Source)

		return
	}

	if expected == "" {
		return
	}

	pub, err := security.ParsePublicKey(expected)

	if err != nil {
		return
	}

	select {
	case m.acceptCh <- struct{}{}:
		defer func() { <-m.acceptCh }()
	default:
		m.c.log.Printf("dropping incoming pairing from %q: too many concurrent pairings", hdr.Source)

		return
	}

	ctx, cancel := context.WithTimeout(m.sessionContext(), e2e.PairingTimeout)

	defer cancel()

	pair, err := e2e.PairResponder(ctx, newWTPairConn(str), m.e2eIdentity(), hdr.Source, pub)

	if err != nil {
		m.c.log.Printf("pairing with %q failed: %v", hdr.Source, err)

		return
	}

	if !m.storePair(hdr.Source, entry.Key, pair) {
		m.c.log.Printf("pairing with %q discarded: peer topology changed during handshake", hdr.Source)

		return
	}

	m.c.log.Printf("paired with %q (end-to-end encryption active)", hdr.Source)
}

// sessionContext returns the session's context (background when disconnected).
func (m *peerManager) sessionContext() context.Context {
	m.c.mu.RLock()

	defer m.c.mu.RUnlock()

	if m.c.session != nil {
		return m.c.session.Context()
	}

	return context.Background()
}

// onTopology applies a topology update: it records advertised keys, drops
// pairings that are no longer valid, and eagerly pairs with online peers.
func (m *peerManager) onTopology(top protocol.Topology) {
	self := m.c.Name()

	online := make(map[string]protocol.Peer)

	var seen []PeerSeen

	for _, p := range top.Peers {
		if p.ID == self || m.c.isServerPeer(p.ID) {
			continue
		}

		if len(online) >= maxTopologyPeers {
			break
		}

		online[p.ID] = p

		if p.Online && p.Key != "" {
			seen = append(seen, PeerSeen{Peer: p.ID, Key: p.Key})
		}
	}

	if m.c.trust != nil && len(seen) > 0 {
		m.c.trust.RecordSeenMany(m.scope(), seen, maxTopologyPeers)
	}

	var eager []string

	m.mu.Lock()

	if m.closed {
		m.mu.Unlock()

		return
	}

	m.peers = online

	// Drop pairings for peers that went offline or whose advertised key
	// changed: a changed key invalidates the old pairing's premise.
	for name := range m.primary {
		p, ok := online[name]

		if !ok || !p.Online || p.Key != m.primaryK[name] {
			delete(m.primary, name)
			delete(m.primaryK, name)
			m.dropPeerPairsLocked(name)
		}
	}

	// Also drop any secondary (non-primary) pairings owned by a peer that is
	// gone, offline, or changed keys.
	for id, owner := range m.pairOwners {
		p, ok := online[owner]

		if !ok || !p.Online || p.Key != m.primaryK[owner] {
			if m.primary[owner] == nil {
				delete(m.pairs, id)
				delete(m.pairOwners, id)
			}
		}
	}

	for name, p := range online {
		if p.Online && p.Key != "" && m.primary[name] == nil {
			eager = append(eager, name)
		}
	}

	m.mu.Unlock()

	// Pair eagerly and in the background so the first data connection does
	// not pay for the handshake.
	if len(eager) > 0 {
		sem := make(chan struct{}, maxEagerPairings)

		for _, name := range eager {
			select {
			case sem <- struct{}{}:
			default:
				continue // too many eager pairings already running; retry on demand
			}

			go func(peer string) {
				defer func() { <-sem }()

				ctx, cancel := context.WithTimeout(m.sessionContext(), e2e.PairingTimeout)
				defer cancel()

				if _, err := m.ensure(ctx, peer); err != nil {
					m.c.log.Printf("eager pairing with %q failed: %v", peer, err)
				}
			}(name)
		}
	}
}

// invalidate drops the pairing with one peer (e.g. after the user
// re-verified a changed key or changed the strict-mode setting).
func (m *peerManager) invalidate(peer string) {
	m.mu.Lock()

	defer m.mu.Unlock()

	m.dropPeerPairsLocked(peer)
	delete(m.primary, peer)
	delete(m.primaryK, peer)
}

// reset drops all pairings (on session teardown).
func (m *peerManager) reset() {
	m.mu.Lock()

	defer m.mu.Unlock()

	m.closed = true
	m.pairs = make(map[[e2e.PairIDSize]byte]*e2e.Pair)
	m.pairOwners = make(map[[e2e.PairIDSize]byte]string)
	m.primary = make(map[string]*e2e.Pair)
	m.primaryK = make(map[string]string)
	m.pending = make(map[string]*pairCall)
	m.peers = make(map[string]protocol.Peer)
}

// rebuild makes the manager usable again after a reconnect.
func (m *peerManager) rebuild() {
	m.mu.Lock()

	defer m.mu.Unlock()

	m.closed = false

	if m.pairs == nil {
		m.pairs = make(map[[e2e.PairIDSize]byte]*e2e.Pair)
		m.pairOwners = make(map[[e2e.PairIDSize]byte]string)
		m.primary = make(map[string]*e2e.Pair)
		m.primaryK = make(map[string]string)
		m.pending = make(map[string]*pairCall)
		m.peers = make(map[string]protocol.Peer)
	}
}

// serverScope is the trust-store namespace for this client's server.
func (c *Client) serverScope() string {
	return ServerScope(c.opts.Host, c.opts.Port)
}

// ServerScope is the canonical trust-store namespace for a server: host:port
// with the host lowercased and IP literals canonicalized, so the CLI and the
// client always compute the same scope for the same server (a mismatch would
// silently defeat a pin).
func ServerScope(host string, port int) string {
	if port == 0 {
		port = protocol.DefaultPort
	}

	host = strings.TrimSpace(host)

	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else {
		host = strings.ToLower(host)
	}

	return net.JoinHostPort(host, fmt.Sprint(port))
}

// serverPeerName returns the server's own peer name, learned from the
// TLS-authenticated AuthResult ("" before a successful handshake).
func (c *Client) serverPeerName() string {
	c.mu.RLock()

	defer c.mu.RUnlock()

	return c.serverName
}

// isServerPeer reports whether name is the authenticated server peer: the
// exact name the server proved over the TLS-authenticated handshake, presented
// by the topology as the server and carrying no client identity key.
//
// The topology's IsServer flag is deliberately NOT trusted on its own: a
// malicious server controls the topology and could set IsServer on a client
// peer to force that peer's traffic to be sent in plaintext (which the relay
// can read). Only the name authenticated at handshake time, with no client
// key, is treated as the server endpoint. See AGENTS.md invariant 6.
func (c *Client) isServerPeer(name string) bool {
	if name == "" || name != c.serverPeerName() {
		return false
	}

	// A pinned/verified identity proves this name is a client, not the
	// server: the server has no client key, so the user could only have
	// pinned one of a client. Refuse the plaintext shortcut in that case.
	if c.trust != nil {
		if _, ok := c.trust.PinnedKey(c.serverScope(), name); ok {
			return false
		}
	}

	for _, p := range c.Topology().Peers {
		if p.ID == name {
			// The server host has no client identity key; if one is present,
			// this is not a legitimate server entry.
			return p.IsServer && p.Key == ""
		}
	}

	return false
}

// openPairStream opens a raw pairing stream to target.
func (c *Client) openPairStream(ctx context.Context, target string) (*webtransport.Stream, error) {
	c.mu.RLock()

	sess := c.session
	closed := c.closedChClosed()

	c.mu.RUnlock()

	if closed || sess == nil {
		return nil, errors.New("client is not connected")
	}

	str, err := sess.OpenStreamSync(ctx)

	if err != nil {
		return nil, err
	}

	if err := protocol.EncodeDataHeader(str, protocol.ProtoPair, 0, target, c.Name()); err != nil {
		abortWTStream(str)

		return nil, err
	}

	return str, nil
}
