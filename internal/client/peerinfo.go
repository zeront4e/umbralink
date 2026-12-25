package client

import (
	"errors"
	"fmt"

	"github.com/zeront4e/umbralink/internal/security"
)

// PeerInfo is the UI-facing view of one client peer's identity and
// verification state.
type PeerInfo struct {
	Name string
	// Server is the server scope (host:port) the peer was seen on.
	Server string
	Online bool
	// Key is the composite public-key token advertised for the peer ("" when
	// the server did not advertise one).
	Key string
	// Fingerprint is the SHA-256 fingerprint of Key ("" when unknown).
	Fingerprint string
	// State is the user's verification state for the advertised key.
	State TrustState
}

// TrustStore returns the client's peer-verification store.
func (c *Client) TrustStore() *TrustStore { return c.trust }

// RequireVerified reports whether strict verification mode is on.
func (c *Client) RequireVerified() bool { return c.requireVerified.Load() }

// SetRequireVerified changes strict verification mode for the live session.
// Enabling it immediately drops every pairing whose peer is not verified, so
// the setting cannot be bypassed until the next reconnect.
func (c *Client) SetRequireVerified(on bool) {
	c.requireVerified.Store(on)

	if on && c.peers != nil {
		c.peers.enforceStrict()
	}
}

// PeerInfos returns every client peer in the current topology, excluding this
// client itself, sorted by name.
func (c *Client) PeerInfos() []PeerInfo {
	top := c.Topology()
	self := c.Name()

	out := make([]PeerInfo, 0, len(top.Peers))

	for _, p := range top.Peers {
		if p.ID == self || c.isServerPeer(p.ID) {
			continue
		}

		info := PeerInfo{Name: p.ID, Server: c.serverScope(), Online: p.Online, Key: p.Key}

		if p.Key != "" {
			if pub, err := security.ParsePublicKey(p.Key); err == nil {
				info.Fingerprint = security.PublicKeyFingerprint(pub)
			}
		}

		if c.trust != nil {
			info.State = c.trust.State(c.serverScope(), p.ID, p.Key)
		} else {
			info.State = TrustUnverified
		}

		out = append(out, info)
	}

	return out
}

// PeerInfoFor returns the UI-facing view of one client peer.
func (c *Client) PeerInfoFor(name string) (PeerInfo, bool) {
	for _, info := range c.PeerInfos() {
		if info.Name == name {
			return info, true
		}
	}

	return PeerInfo{}, false
}

// VerifyPeerKey pins exactly key as the peer's verified identity (the key the
// user compared out of band), regardless of what is currently advertised. If
// the live advertised key differs, the pinned key wins and the next pairing
// will report the peer as changed (fail closed).
func (c *Client) VerifyPeerKey(name, key string) error {
	if name == "" || key == "" {
		return errors.New("peer name and key are required")
	}

	if _, err := security.ParsePublicKey(key); err != nil {
		return fmt.Errorf("invalid peer key: %w", err)
	}

	if c.trust == nil {
		return errors.New("no trust store")
	}

	if err := c.trust.Verify(c.serverScope(), name, key); err != nil {
		return err
	}

	c.peers.invalidate(name)

	return nil
}

// ForgetPeer removes the verification decision for a peer.
func (c *Client) ForgetPeer(name string) error {
	if c.trust == nil {
		return nil
	}

	if err := c.trust.Forget(c.serverScope(), name); err != nil {
		return err
	}

	c.peers.invalidate(name)

	return nil
}

// ServerScope returns the identity scope (host:port) used by the trust store.
func (c *Client) ServerScope() string { return c.serverScope() }
