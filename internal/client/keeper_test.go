package client

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newKeeperTestClient builds a bare Client that never dialed a server (no
// transport, no session). It is enough for the keeper/idle tests: closing it
// drives the same Done/CloseError machinery a real session uses.
func newKeeperTestClient() *Client {
	c := &Client{
		log:       log.New(io.Discard, "", 0),
		closedCh:  make(chan struct{}),
		idleWake:  make(chan struct{}, 1),
		probeSent: make(map[string]probeRecord),
		probeKick: make(chan struct{}, 1),
	}

	c.listeners = newListenerMgr(c)
	c.peers = newPeerManager(c)
	c.trust = newMemoryTrustStore()

	return c
}

func TestIdleWatchdogDisconnectsWhenIdle(t *testing.T) {
	cl := newKeeperTestClient()

	cl.SetIdleTimeout(200 * time.Millisecond)

	go cl.idleWatchLoop()

	select {
	case <-cl.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("idle watchdog never closed the idle session")
	}

	if !errors.Is(cl.CloseError(), ErrIdleTimeout) {
		t.Fatalf("CloseError = %v, want ErrIdleTimeout", cl.CloseError())
	}
}

// TestIdleWatchdogKeepsOpenTunnelAlive covers the "check whether an app still
// uses an exposed port" rule: an open tunnel keeps the session alive even when
// no bytes flow during the idle window, and the session closes shortly after
// the last tunnel ends.
func TestIdleWatchdogKeepsOpenTunnelAlive(t *testing.T) {
	cl := newKeeperTestClient()

	cl.SetIdleTimeout(150 * time.Millisecond)
	cl.beginTunnel()

	go cl.idleWatchLoop()

	select {
	case <-cl.Done():
		t.Fatal("idle watchdog closed the session while a tunnel was open")
	case <-time.After(700 * time.Millisecond):
	}

	if cl.ActiveTunnels() != 1 {
		t.Fatalf("ActiveTunnels = %d, want 1", cl.ActiveTunnels())
	}

	cl.endTunnel()

	select {
	case <-cl.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("idle watchdog did not close the session after the tunnel ended")
	}

	if !errors.Is(cl.CloseError(), ErrIdleTimeout) {
		t.Fatalf("CloseError = %v, want ErrIdleTimeout", cl.CloseError())
	}
}

// TestIdleWatchdogCanBeSuspended is the foreground path: the GUI sets the
// timeout to zero while the app is in use, so a quiet session is not closed.
func TestIdleWatchdogCanBeSuspended(t *testing.T) {
	cl := newKeeperTestClient()

	cl.SetIdleTimeout(120 * time.Millisecond)

	go cl.idleWatchLoop()

	cl.SetIdleTimeout(0)

	select {
	case <-cl.Done():
		t.Fatal("idle watchdog closed the session while it was suspended")
	case <-time.After(600 * time.Millisecond):
	}

	// Re-enabling starts a fresh countdown and closes it.
	cl.SetIdleTimeout(120 * time.Millisecond)

	select {
	case <-cl.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("idle watchdog did not resume after being re-enabled")
	}
}

func TestBackoffDelayIsBounded(t *testing.T) {
	cases := []struct {
		attempt int
		max     time.Duration
		lo, hi  time.Duration
	}{
		{0, 30 * time.Second, 900 * time.Millisecond, 1100 * time.Millisecond},
		{1, 30 * time.Second, 1800 * time.Millisecond, 2200 * time.Millisecond},
		{5, 30 * time.Second, 16 * time.Second, 30 * time.Second},
		{50, 30 * time.Second, 27 * time.Second, 30 * time.Second},
		{50, 2 * time.Second, 1800 * time.Millisecond, 2 * time.Second},
	}

	for _, tc := range cases {
		d := backoffDelay(tc.attempt, tc.max)

		if d < tc.lo || d > tc.hi {
			t.Errorf("backoffDelay(%d, %s) = %s, want in [%s, %s]",
				tc.attempt, tc.max, d, tc.lo, tc.hi)
		}
	}
}

// TestKeeperReconnectsAfterDrop proves the core promise: a session that was
// lost (network drop) is re-established, and the new session is reported.
func TestKeeperReconnectsAfterDrop(t *testing.T) {
	initial := newKeeperTestClient()

	var dials atomic.Int32

	connected := make(chan *Client, 4)

	k := NewKeeper(KeeperOptions{
		Dial: func(ctx context.Context) (*Client, error) {
			dials.Add(1)

			return newKeeperTestClient(), nil
		},
		IdleTimeout: func() time.Duration { return 0 },
		MaxRetryDelay: func() time.Duration {
			return time.Second
		},
		Callbacks: KeeperCallbacks{
			OnConnected: func(cl *Client) { connected <- cl },
		},
		Logger: log.New(io.Discard, "", 0),
	})

	k.Attach(initial)

	// Simulate the network dropping the session.
	initial.Close()

	select {
	case cl := <-connected:
		if cl == nil {
			t.Fatal("OnConnected got nil")
		}

		if got := dials.Load(); got != 1 {
			t.Fatalf("dial count = %d, want 1", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("keeper never reconnected")
	}

	if k.Session() == nil {
		t.Fatal("keeper has no current session after reconnecting")
	}

	k.Stop()
}

// TestKeeperStopsOnPermanentRejection makes sure an auth/TLS refusal is not
// retried forever in the background.
func TestKeeperStopsOnPermanentRejection(t *testing.T) {
	initial := newKeeperTestClient()

	var dials atomic.Int32

	stopped := make(chan struct {
		reason error
		idle   bool
	}, 1)

	k := NewKeeper(KeeperOptions{
		Dial: func(ctx context.Context) (*Client, error) {
			dials.Add(1)

			return nil, errors.Join(ErrRejected, errors.New("invalid key"))
		},
		IdleTimeout:   func() time.Duration { return 0 },
		MaxRetryDelay: func() time.Duration { return time.Second },
		Callbacks: KeeperCallbacks{
			OnStopped: func(reason error, idle bool) {
				stopped <- struct {
					reason error
					idle   bool
				}{reason, idle}
			},
		},
		Logger: log.New(io.Discard, "", 0),
	})

	k.Attach(initial)

	initial.Close()

	select {
	case out := <-stopped:
		if out.idle {
			t.Fatal("permanent rejection reported as an idle stop")
		}

		if !IsPermanentError(out.reason) {
			t.Fatalf("stop reason %v is not permanent", out.reason)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("keeper never stopped on a permanent rejection")
	}

	if got := dials.Load(); got != 1 {
		t.Fatalf("dial count = %d, want 1 (no retries for a permanent error)", got)
	}
}

// TestKeeperStopsRetryingWhenLinkStaysIdle is the battery guard for an outage:
// if the network does not come back within the idle window, reconnect attempts
// stop instead of waking the radio forever.
func TestKeeperStopsRetryingWhenLinkStaysIdle(t *testing.T) {
	initial := newKeeperTestClient()

	var dials atomic.Int32

	stopped := make(chan struct {
		reason error
		idle   bool
	}, 1)

	var mu sync.Mutex

	// The initial client's LastActivity is zero (it was never connected), so
	// the keeper starts the idle clock at the drop.
	k := NewKeeper(KeeperOptions{
		Dial: func(ctx context.Context) (*Client, error) {
			dials.Add(1)

			return nil, errors.New("network unreachable")
		},
		IdleTimeout:   func() time.Duration { return 300 * time.Millisecond },
		MaxRetryDelay: func() time.Duration { return time.Second },
		Callbacks: KeeperCallbacks{
			OnStopped: func(reason error, idle bool) {
				mu.Lock()

				defer mu.Unlock()

				stopped <- struct {
					reason error
					idle   bool
				}{reason, idle}
			},
		},
		Logger: log.New(io.Discard, "", 0),
	})

	k.Attach(initial)

	initial.Close()

	select {
	case out := <-stopped:
		if !out.idle {
			t.Fatalf("stop reported idle=false (reason %v)", out.reason)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("keeper never gave up after the idle window")
	}
}

// TestIsPermanentErrorClassification pins the retry policy.
func TestIsPermanentErrorClassification(t *testing.T) {
	if IsPermanentError(nil) {
		t.Error("nil must not be permanent")
	}

	if !IsPermanentError(ErrAwaitingApproval) {
		t.Error("awaiting approval must be permanent")
	}

	if !IsPermanentError(ErrRejected) {
		t.Error("rejection must be permanent")
	}

	if IsPermanentError(errors.New("connection refused")) {
		t.Error("a transient dial failure must be retryable")
	}

	if IsPermanentError(context.DeadlineExceeded) {
		t.Error("a timeout must be retryable")
	}
}
