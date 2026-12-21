package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// TestPublishServiceStatusThrottlesUnchanged is the idle-traffic guard: an
// unchanged status report must not be re-broadcast on every probe tick (which
// used to wake every connected phone every 5s); a changed report must go out
// immediately.
func TestPublishServiceStatusThrottlesUnchanged(t *testing.T) {
	s := newAuthTestServer(t, config.NewDefault())

	st := protocol.ServiceStatus{Peer: "alice", Service: "api", Reachable: true}

	s.publishServiceStatus(st)

	key := st.Peer + "\x00" + st.Service

	s.statusMu.Lock()

	first, ok := s.statusCache[key]

	s.statusMu.Unlock()

	if !ok {
		t.Fatal("status was not cached")
	}

	time.Sleep(5 * time.Millisecond)

	s.publishServiceStatus(st) // unchanged

	s.statusMu.Lock()

	second := s.statusCache[key]

	s.statusMu.Unlock()

	if !second.sentAt.Equal(first.sentAt) {
		t.Fatal("an unchanged status was re-published")
	}

	// A change goes out (and refreshes the cache) immediately.
	st.Reachable = false

	s.publishServiceStatus(st)

	s.statusMu.Lock()

	third, ok := s.statusCache[key]

	s.statusMu.Unlock()

	if !ok || third.status.Reachable {
		t.Fatal("the changed status was not cached")
	}

	if !third.sentAt.After(second.sentAt) {
		t.Fatal("the changed status was not re-published")
	}
}

// TestServiceStatusCacheIsBounded protects the map from an authenticated
// client that reports arbitrary service names of its own: the cache must stay
// at its cap.
func TestServiceStatusCacheIsBounded(t *testing.T) {
	s := newAuthTestServer(t, config.NewDefault())

	for i := 0; i < maxServiceStatusCache+100; i++ {
		s.publishServiceStatus(protocol.ServiceStatus{
			Peer:      "alice",
			Service:   fmt.Sprintf("svc-%d", i),
			Reachable: true,
		})
	}

	s.statusMu.Lock()

	n := len(s.statusCache)

	s.statusMu.Unlock()

	if n != maxServiceStatusCache {
		t.Fatalf("cache size = %d, want the cap %d", n, maxServiceStatusCache)
	}
}
