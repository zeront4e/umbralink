package server

import (
	"sync"
	"time"
)

// Pairing rate limits. Pairing streams are cheap to ask for but cost a TLS
// handshake with ML-DSA signatures on both ends (hundreds of microseconds of
// CPU each, plus a target-side goroutine). These bounds keep one authenticated
// client from using the relay as a pairing amplifier against another client.
const (
	// maxConcurrentPairingsPerClient bounds simultaneous pairing streams one
	// client may have in flight.
	maxConcurrentPairingsPerClient = 2
	// maxPairingStartsPerWindow bounds new pairing streams one client may
	// start within pairingRateWindow.
	maxPairingStartsPerWindow = 10
	// pairingRateWindow is the sliding window for maxPairingStartsPerWindow.
	pairingRateWindow = time.Minute
)

// pairingLimiter tracks concurrent and recent pairing streams per client name.
// It is intentionally small and in-memory: a restart clears it, which only
// resets a defensive bound.
type pairingLimiter struct {
	mu   sync.Mutex
	byID map[string]*pairingWindow
}

type pairingWindow struct {
	active     int
	timestamps []time.Time
}

func newPairingLimiter() *pairingLimiter {
	return &pairingLimiter{byID: make(map[string]*pairingWindow)}
}

// acquire reserves a pairing slot for client, reporting false when either the
// concurrency or the rate limit is hit. A successful acquire must be paired
// with release.
func (l *pairingLimiter) acquire(client string, now time.Time) bool {
	if l == nil {
		return true
	}

	l.mu.Lock()

	defer l.mu.Unlock()

	// Drop idle clients' state opportunistically so the map stays bounded.
	l.pruneLocked(now)

	w := l.byID[client]

	if w == nil {
		w = &pairingWindow{}
		l.byID[client] = w
	}

	cutoff := now.Add(-pairingRateWindow)

	kept := w.timestamps[:0]

	for _, ts := range w.timestamps {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}

	w.timestamps = kept

	if w.active >= maxConcurrentPairingsPerClient || len(w.timestamps) >= maxPairingStartsPerWindow {
		return false
	}

	w.active++
	w.timestamps = append(w.timestamps, now)

	return true
}

// release frees a pairing slot reserved by acquire.
func (l *pairingLimiter) release(client string) {
	if l == nil {
		return
	}

	l.mu.Lock()

	defer l.mu.Unlock()

	w := l.byID[client]

	if w == nil {
		return
	}

	if w.active > 0 {
		w.active--
	}

	if w.active == 0 && len(w.timestamps) == 0 {
		delete(l.byID, client)
	}
}

// prune drops per-client state whose window is empty and inactive. Called
// opportunistically from acquire paths that already hold the lock.
func (l *pairingLimiter) pruneLocked(now time.Time) {
	cutoff := now.Add(-pairingRateWindow)

	for id, w := range l.byID {
		if w.active > 0 {
			continue
		}

		last := time.Time{}

		for _, ts := range w.timestamps {
			if ts.After(last) {
				last = ts
			}
		}

		if last.Before(cutoff) {
			delete(l.byID, id)
		}
	}
}
