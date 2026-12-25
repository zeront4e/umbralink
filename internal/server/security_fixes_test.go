package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// TestAuditFixSanitizeLog checks the log-ring sanitizer: untrusted text must
// be capped and stripped of control characters (so a peer cannot plant fake
// log lines or erase the admin-visible history), while clean text passes
// through unchanged.
func TestAuditFixSanitizeLog(t *testing.T) {
	if got := sanitizeLog("", 128); got != "" {
		t.Fatalf("sanitizeLog(\"\") = %q, want empty", got)
	}

	clean := "hello world 123"

	if got := sanitizeLog(clean, 128); got != clean {
		t.Fatalf("clean text changed: %q", got)
	}

	if got := sanitizeLog("a\nb\rc\td\x7fe", 128); got != "a?b?c?d?e" {
		t.Fatalf("control chars = %q, want a?b?c?d?e", got)
	}

	// A multi-megabyte payload (the pre-auth frame limit is 4 MiB) must not
	// survive into the log.
	big := strings.Repeat("a", 4<<20)

	if got := sanitizeLog(big, 128); len(got) != 128 || got != strings.Repeat("a", 128) {
		t.Fatalf("oversize input: len=%d, want 128 'a's", len(got))
	}

	// The cap counts bytes replaced too: a newline inside the cap consumes a
	// byte of it.
	mixed := "a\n" + strings.Repeat("b", 300)

	if got := sanitizeLog(mixed, 128); len(got) != 128 || !strings.HasPrefix(got, "a?") || got != "a?"+strings.Repeat("b", 126) {
		t.Fatalf("mixed input: len=%d, got %q...", len(got), got[:min(16, len(got))])
	}
}

// TestAuditFixJoinStoreListPrunesExpired covers pruning in List: expired
// entries must not hold slots at the cap when nothing new is recorded
// (Record pruned them only for itself).
func TestAuditFixJoinStoreListPrunesExpired(t *testing.T) {
	st := newJoinStore("")

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	if st.Record(makeJoinAuth(t, kp, "carol"), "10.0.0.1:1000", time.Hour) == nil {
		t.Fatal("Record returned nil")
	}

	fp := security.PublicKeyFingerprint(kp.PublicKey)

	// Age the request past the recorded expiry.
	st.mu.Lock()

	req := st.reqs[fp]
	req.LastSeen = time.Now().Add(-2 * time.Hour)

	st.reqs[fp] = req
	st.mu.Unlock()

	if got := st.List(); len(got) != 0 {
		t.Fatalf("List = %d entries, want 0 (expired entry must be pruned)", len(got))
	}

	// The slot freed by the prune is usable again.
	kp2, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	if st.Record(makeJoinAuth(t, kp2, "dave"), "10.0.0.2:1000", time.Hour) == nil {
		t.Fatal("Record after prune returned nil")
	}

	if got := st.List(); len(got) != 1 || got[0].Name != "dave" {
		t.Fatalf("List after prune+record = %+v, want dave", got)
	}
}

// TestAuditFixJoinStoreLoadDropsUntrusted covers load() re-validating the
// persisted file: a hand-edited (or corrupted) join-requests.json must not
// attach a request to a key it does not hold, or register a client under an
// invalid name.
func TestAuditFixJoinStoreLoadDropsUntrusted(t *testing.T) {
	path := t.TempDir() + "/" + JoinRequestFileName

	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	kp2, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	kp3, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	mk := func(fp, name, key string) JoinRequest {
		return JoinRequest{
			Fingerprint: fp,
			Name:        name,
			PublicKey:   key,
			FirstSeen:   now,
			LastSeen:    now,
		}
	}

	entries := []JoinRequest{
		mk(security.PublicKeyFingerprint(kp.PublicKey), "valid", security.EncodePublicKey(kp.PublicKey)),
		// Fingerprint does not match the stored key.
		mk(security.PublicKeyFingerprint(kp3.PublicKey), "bad-fp", security.EncodePublicKey(kp2.PublicKey)),
		// Name is not a valid client name.
		mk(security.PublicKeyFingerprint(kp3.PublicKey), "Bad Name!", security.EncodePublicKey(kp3.PublicKey)),
		// Key does not parse.
		mk(security.PublicKeyFingerprint(kp.PublicKey), "bad-key", "not-a-key"),
	}

	data, err := json.MarshalIndent(entries, "", "  ")

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	st := newJoinStore(path)

	got := st.List()

	if len(got) != 1 {
		t.Fatalf("List = %d entries, want 1: %+v", len(got), got)
	}

	if got[0].Name != "valid" || got[0].Fingerprint != security.PublicKeyFingerprint(kp.PublicKey) {
		t.Fatalf("loaded entry = %+v, want the valid one", got[0])
	}
}

// TestAuditFixFleetIconBudget covers the fleet-wide announced-icon cap:
// the total across all clients (not just one client's share) is bounded, and
// a client re-announcing replaces its previous announcement.
func TestAuditFixFleetIconBudget(t *testing.T) {
	const limit = 100

	announced := map[string][]protocol.Service{
		"alice": {{Name: "a", Icon: strings.Repeat("x", 60)}},
	}

	// 60 (alice) + 30 (bob) = 90 ≤ 100: accepted.
	if !fitsFleetIconBudgetLocked(announced, "bob", []protocol.Service{{Name: "b", Icon: strings.Repeat("x", 30)}}, limit) {
		t.Fatal("fleet budget rejected a 90-byte total under a 100-byte limit")
	}

	// 60 + 41 = 101 > 100: rejected.
	if fitsFleetIconBudgetLocked(announced, "bob", []protocol.Service{{Name: "b", Icon: strings.Repeat("x", 41)}}, limit) {
		t.Fatal("fleet budget accepted a 101-byte total over a 100-byte limit")
	}

	// Re-announcing replaces the client's old icons: 100 ≤ 100: accepted
	// (the 60-byte announcement being replaced is not double-counted).
	if !fitsFleetIconBudgetLocked(announced, "alice", []protocol.Service{{Name: "a", Icon: strings.Repeat("x", 100)}}, limit) {
		t.Fatal("fleet budget double-counted the replaced announcement")
	}
}

// TestAuditFixTopologyContentKey checks the broadcast-dedup content key: it
// must not depend on the (large, shared) icon payload bytes, but it must
// distinguish different visible service sets and online flags.
func TestAuditFixTopologyContentKey(t *testing.T) {
	// A fresh topology per variant: copies of a Topology share their Peers
	// slice, so mutations would leak between variants.
	build := func() protocol.Topology {
		return protocol.Topology{Peers: []protocol.Peer{
			{ID: "server", LocalIP: "127.0.42.1", IsServer: true, Online: true,
				Services: []protocol.Service{{Name: "web", Icon: strings.Repeat("x", 1000)}}},
			{ID: "alice", LocalIP: "127.0.42.2", Online: true,
				Services: []protocol.Service{{Name: "dns", Icon: strings.Repeat("y", 500)}}},
		}}
	}

	top1 := build()

	// Same visible peers/services (icon payloads differ): same key. The icon
	// bytes of a service are identical across recipients, so they never
	// distinguish two topologies.
	top2 := build()

	top2.Peers[0].Services[0].Icon = strings.Repeat("z", 2000)

	if k1, k2 := topologyContentKey(top1), topologyContentKey(top2); k1 != k2 {
		t.Fatalf("content key depends on icon payload bytes:\n%q\n%q", k1, k2)
	}

	// Different visible service set: different key.
	top3 := build()

	top3.Peers[0].Services = nil

	if k1, k3 := topologyContentKey(top1), topologyContentKey(top3); k1 == k3 {
		t.Fatalf("content key does not distinguish service visibility")
	}

	// Different online flag: different key.
	top4 := build()

	top4.Peers[1].Online = false

	if k1, k4 := topologyContentKey(top1), topologyContentKey(top4); k1 == k4 {
		t.Fatalf("content key does not distinguish the online flag")
	}
}

// TestAuditFixCanReportStatus covers the reachability-report validation: a
// client may report only the status of the peer itself, and only for peers
// that exist in the mesh. (A service owner may NOT report under another
// peer's name: the report is broadcast verbatim to every UI.)
func TestAuditFixCanReportStatus(t *testing.T) {
	cfg := config.NewDefault()

	kpA, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	kpB, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	cfg.Clients = []config.ClientConfig{
		{Name: "alice", LocalIP: "127.0.42.2", PublicKey: security.EncodePublicKey(kpA.PublicKey), CreatedAt: time.Now()},
		{Name: "bob", LocalIP: "127.0.42.3", PublicKey: security.EncodePublicKey(kpB.PublicKey), CreatedAt: time.Now()},
	}

	cfg.Services = []config.ServiceConfig{
		{Name: "api", Owner: "alice", Ports: []config.ServicePortConfig{{Port: 80, Protocol: "tcp"}}},
		{Name: "site", Owner: "bob", Ports: []config.ServicePortConfig{{Port: 80, Protocol: "tcp"}}},
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}

	s := newAuthTestServer(t, cfg)

	serverName := cfg.Server.EffectiveName()

	// bob dynamically announces a service of its own.
	s.state.mu.Lock()

	s.state.announced["bob"] = []protocol.Service{{Name: "dns", Ports: []protocol.ServicePort{{Port: 53, Protocol: "udp"}}}}

	s.state.mu.Unlock()

	st := func(peer, service string) protocol.ServiceStatus {
		return protocol.ServiceStatus{Peer: peer, Service: service}
	}

	cases := []struct {
		desc   string
		sender string
		status protocol.ServiceStatus
		want   bool
	}{
		{"owner reports its own service", "alice", st("alice", "api"), true},
		{"owner reports an unknown service of itself", "alice", st("alice", "nope"), false},
		{"server reports an unknown service", serverName, st(serverName, "anything"), false},
		{"announced service reported by its owner", "bob", st("bob", "dns"), true},
		{"foreign client spoofing another peer's service", "bob", st("alice", "api"), false},
		{"foreign client spoofing an announced service", "alice", st("bob", "dns"), false},
		{"unknown peer", "alice", st("ghost", "api"), false},
		{"owner of a service reporting under another peer (spoof)", "bob", st("alice", "site"), false},
		{"client with no relation", "bob", st("alice", "site-x"), false},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			if got := s.canReportStatus(tc.sender, tc.status); got != tc.want {
				t.Fatalf("canReportStatus(%q, %q/%q) = %v, want %v",
					tc.sender, tc.status.Peer, tc.status.Service, got, tc.want)
			}
		})
	}
}
