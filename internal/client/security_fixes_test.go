package client

import (
	"path/filepath"
	"testing"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// newTestClient builds a bare client with the given authenticated server name
// and topology, for exercising the trust/plaintext routing decisions.
func newTestClient(t *testing.T, serverName string, top protocol.Topology) *Client {
	t.Helper()

	c := &Client{}
	c.serverName = serverName
	c.topology = top
	c.trust, _ = NewTrustStore(filepath.Join(t.TempDir(), "trust.json"))
	c.peers = newPeerManager(c)

	return c
}

// TestIsServerPeerRequiresAuthenticatedName is the regression guard for the
// attacker-controlled-topology downgrade: the topology's IsServer flag must
// NOT, on its own, make a peer the plaintext server endpoint.
func TestIsServerPeerRequiresAuthenticatedName(t *testing.T) {
	keyB := newKeyToken(t)

	top := protocol.Topology{Peers: []protocol.Peer{
		{ID: "server", LocalIP: "127.0.42.1", IsServer: true, Online: true},
		// A malicious server marks a client peer as the server. It carries an
		// identity key, so it is a client.
		{ID: "bob", LocalIP: "127.0.42.3", IsServer: true, Online: true, Key: keyB},
		{ID: "carol", LocalIP: "127.0.42.4", IsServer: true, Online: true},
	}}

	c := newTestClient(t, "server", top)

	// The real server (authenticated name, no key) is the plaintext endpoint.
	if !c.isServerPeer("server") {
		t.Fatal("the authenticated server peer was not recognized")
	}

	// A client peer marked IsServer but carrying a key is NOT the server.
	if c.isServerPeer("bob") {
		t.Fatal("a client peer marked IsServer with a key was treated as the server")
	}

	// A peer name that is not the authenticated server name is not the server,
	// even if the topology marks it IsServer with no key (the server cannot
	// relabel arbitrary peers as itself).
	if c.isServerPeer("carol") {
		t.Fatal("a peer whose name differs from the authenticated server name was treated as the server")
	}
}

// TestIsServerPeerRefusesPinnedPeer covers defense in depth: even if the name
// matches the authenticated server name, a pinned/verified key proves the
// name is a client, so the plaintext shortcut is refused.
func TestIsServerPeerRefusesPinnedPeer(t *testing.T) {
	key := newKeyToken(t)

	top := protocol.Topology{Peers: []protocol.Peer{
		{ID: "server", LocalIP: "127.0.42.1", IsServer: true, Online: true},
	}}

	c := newTestClient(t, "server", top)

	if !c.isServerPeer("server") {
		t.Fatal("baseline: authenticated server peer not recognized")
	}

	if err := c.trust.Verify(c.serverScope(), "server", key); err != nil {
		t.Fatal(err)
	}

	if c.isServerPeer("server") {
		t.Fatal("a pinned identity was still treated as the plaintext server endpoint")
	}
}

// TestVerifyPeerKeyPinsExactKey covers the GUI TOCTOU fix: verification pins
// exactly the key the caller passes (the one whose fingerprint was displayed),
// not whatever is advertised at confirm time.
func TestVerifyPeerKeyPinsExactKey(t *testing.T) {
	keyA := newKeyToken(t)
	keyB := newKeyToken(t)

	top := protocol.Topology{Peers: []protocol.Peer{
		{ID: "server", LocalIP: "127.0.42.1", IsServer: true, Online: true},
		{ID: "bob", LocalIP: "127.0.42.3", Online: true, Key: keyB},
	}}

	c := newTestClient(t, "server", top)

	// The user compared keyA (e.g. from an earlier topology snapshot) and
	// confirms. KeyB is what is advertised now.
	if err := c.VerifyPeerKey("bob", keyA); err != nil {
		t.Fatal(err)
	}

	pinned, ok := c.trust.PinnedKey(c.serverScope(), "bob")

	if !ok || pinned != keyA {
		t.Fatalf("pinned = %q (ok=%v), want the compared key", pinned, ok)
	}

	// The advertised key now mismatches the pin -> the peer is "changed".
	if got := c.trust.State(c.serverScope(), "bob", keyB); got != TrustChanged {
		t.Fatalf("state = %q, want changed", got)
	}

	// An unparseable key is rejected.
	if err := c.VerifyPeerKey("bob", "not-a-key"); err == nil {
		t.Fatal("VerifyPeerKey accepted an invalid key")
	}
}

// TestPeerInfosSkipsOnlyAuthenticatedServer covers the UI view: a client peer
// marked IsServer by a malicious server must still be listed (with its trust
// line), so the user can verify it.
func TestPeerInfosSkipsOnlyAuthenticatedServer(t *testing.T) {
	keyB := newKeyToken(t)

	top := protocol.Topology{Peers: []protocol.Peer{
		{ID: "server", LocalIP: "127.0.42.1", IsServer: true, Online: true},
		{ID: "bob", LocalIP: "127.0.42.3", IsServer: true, Online: true, Key: keyB},
	}}

	c := newTestClient(t, "server", top)

	infos := c.PeerInfos()

	if len(infos) != 1 || infos[0].Name != "bob" {
		t.Fatalf("PeerInfos = %+v, want just bob", infos)
	}

	if infos[0].Fingerprint == "" {
		t.Fatal("bob's fingerprint was not computed")
	}
}

// TestServerScopeNormalized covers the trust-scope canonicalization: the CLI
// and the client must compute the same scope, or a pin silently would not
// apply (case/IPv6 form differences).
func TestServerScopeNormalized(t *testing.T) {
	cases := []struct {
		host string
		port int
		want string
	}{
		{"VPN.Example.COM", 8443, "vpn.example.com:8443"},
		{"vpn.example.com", 0, "vpn.example.com:8443"},
		{"::1", 8443, "[::1]:8443"},
		{"0:0:0:0:0:0:0:1", 8443, "[::1]:8443"},
		{"[::1]", 8443, "[::1]:8443"},
		{"VPN.Example.COM.", 8443, "vpn.example.com:8443"},
		{"127.0.0.1", 9000, "127.0.0.1:9000"},
	}

	for _, tc := range cases {
		if got := ServerScope(tc.host, tc.port); got != tc.want {
			t.Fatalf("ServerScope(%q,%d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}
