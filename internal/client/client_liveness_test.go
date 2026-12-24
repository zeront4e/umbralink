package client

import (
	"io"
	"log"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// newLivenessClient builds a disconnected client with a quiet logger - enough
// state for the control-plane liveness watchdog and teardown to run without a
// server.
func newLivenessClient(t *testing.T) *Client {
	t.Helper()

	c := New(Options{Logger: log.New(io.Discard, "", 0)})

	t.Cleanup(func() { c.Close() })

	return c
}

// TestWatchControlLiveness is a regression test for "zombie" sessions: a
// session whose control stream stopped flowing (while the QUIC transport is
// still alive) leaves the UI with a stale topology and service statuses until
// the user reconnects by hand. The watchdog in pingLoop must declare such a
// session dead after several ping cycles, and a healthy session must survive.
func TestWatchControlLiveness(t *testing.T) {
	c := newLivenessClient(t)

	const cycle = 2 * time.Second

	notClosed := func(what string) {
		t.Helper()

		select {
		case <-c.Done():
			t.Fatalf("watchdog closed the session: %s", what)
		default:
		}
	}

	// A session that never connected (zero timestamp) is left alone.
	c.watchControlLiveness(cycle)

	notClosed("before it ever connected")

	// A fresh control message keeps the session alive.
	c.lastControl.Store(time.Now().UnixNano())

	c.watchControlLiveness(cycle)

	notClosed("with a fresh control message")

	// Silence well inside the three-cycle window is tolerated.
	c.lastControl.Store(time.Now().Add(-5*time.Second - 900*time.Millisecond).UnixNano())

	c.watchControlLiveness(cycle)

	notClosed("with 5.9s of silence on a 2s cycle")

	// Silence beyond the window tears the session down with a liveness error
	// (which the keeper treats as transient and redials).
	c.lastControl.Store(time.Now().Add(-7 * time.Second).UnixNano())

	c.watchControlLiveness(cycle)

	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not close a stale session")
	}

	if err := c.CloseError(); err == nil || !strings.Contains(err.Error(), "no control response") {
		t.Fatalf("CloseError = %v, want the liveness error", err)
	}
}

// TestReadLoopRefreshesControlLiveness verifies that any control-plane message
// refreshes the liveness timestamp, so a session whose control stream is
// healthy is never torn down by the watchdog.
func TestReadLoopRefreshesControlLiveness(t *testing.T) {
	c := newLivenessClient(t)

	clientSide, serverSide := net.Pipe()

	defer serverSide.Close()

	c.mu.Lock()

	c.ctrl = clientSide

	c.mu.Unlock()

	go c.readLoop(nil, clientSide)

	time.Sleep(50 * time.Millisecond)

	if c.lastControl.Load() != 0 {
		t.Fatal("lastControl set before any message arrived")
	}

	// A pong (any control message would do) must refresh the timestamp.
	if err := protocol.Encode(serverSide, protocol.TypePong, make([]byte, 8)); err != nil {
		t.Fatalf("encode pong: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)

	for c.lastControl.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("lastControl not refreshed by a control message")
		}

		time.Sleep(5 * time.Millisecond)
	}

	// The watchdog sees a healthy control plane and does not close.
	c.watchControlLiveness(2 * time.Second)

	select {
	case <-c.Done():
		t.Fatal("watchdog closed a session with a healthy control plane")
	default:
	}
}
