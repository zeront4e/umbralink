//go:build !nogui

package ui

import (
	"errors"
	"fmt"
	"io"
	"time"

	"fyne.io/fyne/v2"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/keepalive"
)

// This file owns the GUI's keep-alive policy: background reconnection after
// network drops, the Android wake lock / foreground service, and the idle
// power-saving cutoff. The transport mechanics live in internal/client
// (Client's idle watchdog and Keeper's reconnect loop); the GUI only decides
// *when* they apply, based on the user's settings and the app foreground
// state.

// keepSessionAlive acquires the background resources for a live session. A
// wake lock keeps the CPU (and the QUIC session) from being suspended; the
// foreground service elevates the process so the OS does not freeze or kill
// it once the app is backgrounded (both are no-ops off Android). With the
// keep-alive setting off the session stays foreground-only, so nothing is
// elevated.
func (a *App) keepSessionAlive(name string) {
	a.mu.Lock()

	if !a.keepAlive {
		a.elevated = false
		a.mu.Unlock()

		keepalive.Deactivate()
		keepalive.StopForeground()

		return
	}

	a.elevated = true

	a.mu.Unlock()

	keepalive.Activate()
	keepalive.StartForeground(fmt.Sprintf("Relaying as %s", name))
}

// releaseBackground drops the wake lock and the foreground service (no-op
// off Android). It is safe to call repeatedly.
func (a *App) releaseBackground() {
	a.mu.Lock()

	a.elevated = false

	a.mu.Unlock()

	keepalive.Deactivate()
	keepalive.StopForeground()
}

// entryListedLocked reports whether a server entry with id is still in the
// saved list. The caller must hold a.mu.
func (a *App) entryListedLocked(id string) bool {
	for _, e := range a.entries {
		if e.ID == id {
			return true
		}
	}

	return false
}

// keepAliveEnabled reports the current "keep the connection alive" setting.
func (a *App) keepAliveEnabled() bool {
	a.mu.Lock()

	defer a.mu.Unlock()

	return a.keepAlive
}

// currentReconnectMax reports the configured maximum reconnect delay.
func (a *App) currentReconnectMax() time.Duration {
	a.mu.Lock()

	defer a.mu.Unlock()

	return a.reconnectMax
}

// clientIdleTimeoutLocked returns the idle timeout a client should currently
// use: only while the app is in the background and the user enabled the idle
// cutoff. Calls must hold a.mu (or be on a path that cannot race a toggle).
func (a *App) clientIdleTimeoutLocked() time.Duration {
	if !a.keepAlive || !a.idleDisconnect || a.foreground {
		return 0
	}

	return a.idleTimeout
}

// backgroundIdleTimeout is the Keeper's view of the idle timeout. While the
// app is in the foreground the reconnect loop keeps trying: the user is
// watching and the radio is already awake.
func (a *App) backgroundIdleTimeout() time.Duration {
	a.mu.Lock()

	defer a.mu.Unlock()

	return a.clientIdleTimeoutLocked()
}

// applyIdlePolicyTo (re)applies the idle cutoff to a live client. Called after
// every connect/reconnect and whenever the app foreground state changes.
func (a *App) applyIdlePolicyTo(cl *client.Client) {
	a.mu.Lock()
	timeout := a.clientIdleTimeoutLocked()
	a.mu.Unlock()

	cl.SetIdleTimeout(timeout)
}

// setAppForeground handles Fyne's app lifecycle: entering the foreground
// suspends the idle cutoff (the app is in active use) and wakes a reconnect
// waiting out its backoff; leaving it enables the cutoff, so a session nobody
// uses can be dropped to save power. The callback runs on the UI thread.
func (a *App) setAppForeground(fg bool) {
	a.mu.Lock()

	a.foreground = fg

	cl := a.cl
	k := a.keeper

	entry := a.sessionEntry
	id := a.identity

	// The saved entry may have been deleted while the session was idle-stopped
	// (the list is editable when disconnected): never dial a removed server.
	if entry != nil && !a.entryListedLocked(entry.ID) {
		entry = nil
		a.lastStopIdle = false
	}

	canReconnect := fg &&
		cl == nil && k == nil && !a.connecting && !a.reconnecting &&
		!a.userDisconnected && a.lastStopIdle &&
		a.keepAlive && entry != nil && id != nil

	if canReconnect {
		a.connecting = true
	}

	timeout := a.clientIdleTimeoutLocked()
	keepAlive := a.keepAlive
	elevated := a.elevated
	clName := ""

	if cl != nil {
		clName = cl.Name()
	}

	a.mu.Unlock()

	if cl != nil {
		cl.SetIdleTimeout(timeout)

		switch {
		case !keepAlive && elevated:
			// The background elevation belongs to the keep-alive feature:
			// turning it off drops it, and the OS may suspend the session
			// when the app is backgrounded.
			a.releaseBackground()
		case keepAlive && !elevated:
			a.keepSessionAlive(clName)
		}
	}

	if k != nil && fg {
		// Drop the remaining backoff wait: the user is back, retry now.
		k.Wake()
	}

	if canReconnect {
		a.setBars("Reconnecting…")
		fyne.Do(a.refreshServersList)

		// The identity is still unlocked in memory (idle stops are intended,
		// not fatal), so the reconnect needs no passphrase prompt.
		go a.startClient(entry, id, true)
	}
}

// onReconnecting updates the UI for a lost session that is being retried.
// Any thread.
func (a *App) onReconnecting(gen int, id *client.Identity, attempt int, delay time.Duration, cause error) {
	a.mu.Lock()

	if a.sessionGen != gen {
		a.mu.Unlock()

		return
	}

	first := !a.reconnecting

	a.reconnecting = true
	a.reconnectAttempt = attempt
	a.reconnectDelay = delay
	a.cl = nil
	a.status = client.Status{}

	a.mu.Unlock()

	if first {
		// Only touch the foreground service on the transition: re-posting the
		// notification for every attempt would start the bridge activity every
		// few seconds. It stays elevated through the outage (the keeper only
		// runs while keep-alive is on).
		a.mu.Lock()
		enabled := a.keepAlive
		a.elevated = enabled
		a.mu.Unlock()

		if enabled {
			keepalive.Activate()
			keepalive.StartForeground(fmt.Sprintf("Reconnecting as %s", id.Name))
		}
	}

	a.logger.Printf("session lost (%v); reconnect attempt %d in %s",
		cause, attempt, delay.Round(time.Millisecond))

	fyne.Do(func() {
		a.updateStatusBar()
		a.refreshServersList()
		a.rebuildServicesTab()
	})
}

// onReconnected installs a re-established session. Any thread.
func (a *App) onReconnected(gen int, entry *client.ServerEntry, id *client.Identity, cl *client.Client) {
	a.mu.Lock()

	if a.sessionGen != gen || a.userDisconnected {
		a.mu.Unlock()

		// The user stopped this session while the reconnect was in flight.
		cl.Close()

		return
	}

	a.cl = cl
	a.connected = entry
	a.identity = id
	a.sessionEntry = entry
	a.status = client.Status{Connected: true, Detail: id.Name}
	a.reconnecting = false
	a.reconnectAttempt = 0
	a.reconnectDelay = 0
	a.lastStopIdle = false
	a.userDisconnected = false
	a.activeDial = nil

	a.mu.Unlock()

	a.keepSessionAlive(id.Name)
	a.applyIdlePolicyTo(cl)

	fyne.Do(func() {
		a.updateStatusBar()
		a.refreshServersList()
		a.rebuildServicesTab()
	})

	a.logger.Printf("reconnected to %s as %s", entry.Addr(), id.Name)
}

// onSessionStopped is the Keeper's final outcome: the session is gone and
// will not be retried. It releases the background resources and explains why.
// Any thread.
func (a *App) onSessionStopped(gen int, reason error, idle bool) {
	a.mu.Lock()

	if a.sessionGen != gen {
		a.mu.Unlock()

		return
	}

	a.cl = nil
	a.keeper = nil
	a.connected = nil
	a.reconnecting = false
	a.reconnectAttempt = 0
	a.reconnectDelay = 0
	a.lastStopIdle = idle
	a.svcStatus = make(map[string]bool)

	keepAlive := a.keepAlive
	idleTimeout := a.idleTimeout

	a.mu.Unlock()

	a.releaseBackground()

	var msg string

	switch {
	case idle:
		msg = "Disconnected to save power (idle for " + idleTimeout.Round(time.Minute).String() + ")"
	case !keepAlive:
		msg = "Not connected (keep-alive is off)"
	case client.IsPermanentError(reason):
		msg = "Disconnected: " + reason.Error()
	case reason != nil && !errors.Is(reason, io.EOF):
		msg = "Disconnected: " + reason.Error()
	default:
		msg = "Not connected"
	}

	a.logger.Printf("session ended: %s", msg)

	a.setBars(msg)

	if !idle && errors.Is(reason, client.ErrAwaitingApproval) {
		// The server no longer recognises the key: the admin must approve it.
		keyID, _ := client.AwaitingKeyID(reason)

		fyne.Do(func() {
			showJoinRequestModal(a.win, keyID, func() {
				a.setBars("Key ID copied to the clipboard")
			})
		})
	} else if !idle && client.IsPermanentError(reason) {
		detail := msg

		fyne.Do(func() {
			showErrorModal(a.win, "Connection lost", detail, nil)
		})
	}

	fyne.Do(func() {
		a.refreshServersList()
		a.rebuildServicesTab()
	})

	// An idle close is only expected in the background. Should the watchdog
	// have fired while the app was already in the foreground (a race with the
	// foreground transition), reconnect at once instead of leaving the user
	// looking at a dead session until they tap Connect.
	if idle {
		a.mu.Lock()

		canRetry := a.foreground && a.keepAlive &&
			a.cl == nil && a.keeper == nil && !a.connecting &&
			a.sessionEntry != nil && a.identity != nil

		entry := a.sessionEntry
		id := a.identity

		if canRetry {
			a.connecting = true
		}

		a.mu.Unlock()

		if canRetry {
			a.setBars("Reconnecting…")
			fyne.Do(a.refreshServersList)

			go a.startClient(entry, id, true)
		}
	}
}

// reconnectStatusTextLocked is the status-bar text while a lost session is
// being retried. The caller must hold a.mu.
func (a *App) reconnectStatusTextLocked() string {
	if a.reconnectAttempt <= 0 {
		return "Connection lost — reconnecting…"
	}

	delay := a.reconnectDelay.Round(time.Second)

	if delay <= 0 {
		return fmt.Sprintf("Connection lost — reconnecting (attempt %d)…", a.reconnectAttempt)
	}

	return fmt.Sprintf("Connection lost — retrying in %s (attempt %d)…", delay, a.reconnectAttempt)
}

// applyConnectionSettings applies changed keep-alive preferences to the live
// session (or the reconnect loop). UI thread.
func (a *App) applyConnectionSettings() {
	a.mu.Lock()

	cl := a.cl
	k := a.keeper
	enabled := a.keepAlive
	elevated := a.elevated
	name := ""

	if cl != nil {
		name = cl.Name()
	}

	a.mu.Unlock()

	if cl != nil {
		a.applyIdlePolicyTo(cl)

		switch {
		case !enabled:
			// Keep-alive off: drop the background elevation, keep the session
			// for as long as the app is usable.
			a.releaseBackground()
		case enabled && !elevated:
			a.keepSessionAlive(name)
		}
	}

	if k != nil {
		// Wake a backoff wait so a just-disabled keep-alive is honored now.
		k.Wake()
	}
}
