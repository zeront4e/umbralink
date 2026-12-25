package client

import (
	"errors"
	"time"
)

// ErrIdleTimeout is the close reason recorded when the client closed its own
// session because IdleTimeout elapsed without any tunnel activity and without
// an open tunnel. It is an intentional power-saving close: a reconnect
// supervisor must NOT treat it as a network drop and reconnect immediately.
var ErrIdleTimeout = errors.New("disconnected after idle timeout")

// idleCheckFloor is the shortest sleep of the idle watchdog. Short idle
// timeouts (mostly tests) still work. The floor just avoids a busy loop.
const idleCheckFloor = 100 * time.Millisecond

// TouchActivity records real session activity: a tunneled connection opened,
// closed, or carrying a datagram, or an explicit user action. It resets the
// idle countdown.
func (c *Client) TouchActivity() {
	c.activityLast.Store(time.Now().UnixNano())
}

// LastActivity returns when the session last saw real activity (zero when the
// client never connected).
func (c *Client) LastActivity() time.Time {
	n := c.activityLast.Load()

	if n == 0 {
		return time.Time{}
	}

	return time.Unix(0, n)
}

// ActiveTunnels returns how many tunneled relays (local application to peer, or
// peer to one of this client's own services) are currently open.
func (c *Client) ActiveTunnels() int {
	return int(c.activeTunnels.Load())
}

// IdleTimeout returns the active idle timeout (0 = the idle watchdog is
// disabled).
func (c *Client) IdleTimeout() time.Duration {
	return time.Duration(c.idleTimeout.Load())
}

// SetIdleTimeout changes the idle timeout at runtime. Zero suspends the
// watchdog (the GUI calls this while the app is in the foreground, where power
// saving is not wanted). Enabling it again starts a fresh countdown, so
// backgrounding the app always grants the full timeout. Safe from any
// goroutine.
func (c *Client) SetIdleTimeout(d time.Duration) {
	if d < 0 {
		d = 0
	}

	old := c.idleTimeout.Swap(int64(d))

	if old <= 0 && d > 0 {
		// A freshly enabled timeout starts counting from now, not from the
		// last activity that may be hours old.
		c.TouchActivity()
	}

	select {
	case c.idleWake <- struct{}{}:
	default:
	}
}

// beginTunnel records the start of a tunneled relay.
func (c *Client) beginTunnel() {
	c.activeTunnels.Add(1)
	c.TouchActivity()
}

// endTunnel records the end of a tunneled relay. It tolerates an unbalanced
// call (e.g. a teardown racing the counter) by never going negative.
func (c *Client) endTunnel() {
	if n := c.activeTunnels.Add(-1); n < 0 {
		c.activeTunnels.Store(0)
	}

	c.TouchActivity()
}

// idleWatchLoop closes the session once it has sat idle beyond the configured
// timeout with no tunnel open. It is deliberately the only place that decides
// "this session is idle": both an open tunnel (an app is still using a port)
// and recent datagram/connection activity keep it alive, and pings/probes do
// not count.
func (c *Client) idleWatchLoop() {
	for {
		timeout := c.IdleTimeout()

		if timeout <= 0 {
			select {
			case <-c.idleWake:
				continue
			case <-c.closedCh:
				return
			}
		}

		last := c.LastActivity()

		if last.IsZero() {
			// Start the idle clock when the watchdog starts if no activity
			// timestamp exists yet. Otherwise the zero value would disable
			// the timeout forever.
			c.TouchActivity()
			last = c.LastActivity()
		}

		idle := time.Since(last)

		if idle >= timeout {
			if c.ActiveTunnels() > 0 {
				// An application is still using an exposed local port even
				// though no bytes flowed during the window: keep the session
				// and restart the countdown.
				c.TouchActivity()

				continue
			}

			c.log.Printf("idle: no tunnel activity for %s and no open tunnel. Disconnecting to save power",
				idle.Round(time.Second))

			c.teardown(ErrIdleTimeout)

			return
		}

		wait := timeout - idle

		if wait < idleCheckFloor {
			wait = idleCheckFloor
		}

		t := time.NewTimer(wait)

		select {
		case <-t.C:
		case <-c.idleWake:
			t.Stop()
		case <-c.closedCh:
			t.Stop()

			return
		}
	}
}
