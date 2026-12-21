package server

import (
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// Service-reachability feed throttling. Both the server's own probe loop and
// its clients report reachability every few seconds; broadcasting every report
// to every session kept an otherwise idle phone's radio waking up constantly.
// A status is now sent only when it changed, plus one periodic refresh (so a
// peer that connects later learns the current state), and the last known
// statuses are replayed to a newly connected session.
const (
	// serviceStatusRefreshInterval is how often an unchanged status is
	// re-broadcast. It bounds how long a newly joined peer can see "unknown".
	serviceStatusRefreshInterval = 60 * time.Second
	// maxServiceStatusCache bounds the status cache (a client may report an
	// arbitrary service name of its own, so the map must not grow forever).
	maxServiceStatusCache = 1024
	// maxServiceStatusSnapshot bounds how many cached statuses are replayed
	// to a new session at once.
	maxServiceStatusSnapshot = 256
)

// serviceStatusEntry is one cached reachability report.
type serviceStatusEntry struct {
	status protocol.ServiceStatus
	sentAt time.Time
}

// publishServiceStatus broadcasts a reachability report, throttled to changes
// and a periodic refresh. It replaces a direct broadcast for every report from
// the probe loops and from clients.
func (s *Server) publishServiceStatus(st protocol.ServiceStatus) {
	key := st.Peer + "\x00" + st.Service

	now := time.Now()

	s.statusMu.Lock()

	if s.statusCache == nil {
		s.statusCache = make(map[string]serviceStatusEntry)
	}

	prev, ok := s.statusCache[key]

	if ok && prev.status.Reachable == st.Reachable &&
		now.Sub(prev.sentAt) < serviceStatusRefreshInterval {
		s.statusMu.Unlock()

		return
	}

	if !ok && len(s.statusCache) >= maxServiceStatusCache {
		s.evictOldestStatusLocked()
	}

	s.statusCache[key] = serviceStatusEntry{status: st, sentAt: now}

	s.statusMu.Unlock()

	s.broadcastJSONTo(protocol.TypeServiceStatus, &st, nil)
}

// sendServiceStatusSnapshot replays the cached statuses to one freshly
// connected session, so its UI does not stay on "unknown" until the next
// refresh tick.
func (s *Server) sendServiceStatusSnapshot(sess *session) {
	s.statusMu.Lock()

	statuses := make([]protocol.ServiceStatus, 0, len(s.statusCache))

	for _, e := range s.statusCache {
		statuses = append(statuses, e.status)

		if len(statuses) >= maxServiceStatusSnapshot {
			break
		}
	}

	s.statusMu.Unlock()

	for i := range statuses {
		if err := sess.sendJSON(protocol.TypeServiceStatus, &statuses[i]); err != nil {
			return
		}
	}
}

// evictOldestStatusLocked drops the least recently sent entry. The caller must
// hold statusMu and the cache must be at its cap.
func (s *Server) evictOldestStatusLocked() {
	var (
		oldestKey string
		oldest    time.Time
	)

	for key, e := range s.statusCache {
		if oldestKey == "" || e.sentAt.Before(oldest) {
			oldestKey = key
			oldest = e.sentAt
		}
	}

	if oldestKey != "" {
		delete(s.statusCache, oldestKey)
	}
}
