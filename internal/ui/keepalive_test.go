//go:build !nogui

package ui

import (
	"io"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/client"
)

// TestConnectionSettingsPersist verifies the keep-alive preferences survive a
// save/load round trip with their explicit (non-default) values.
func TestConnectionSettingsPersist(t *testing.T) {
	a := newTestApp(t)

	st, err := client.NewSettingsStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatalf("NewSettingsStore: %v", err)
	}

	a.settings = st
	a.keepAlive = false
	a.idleDisconnect = false
	a.idleTimeout = 42 * time.Minute
	a.reconnectMax = 55 * time.Second

	a.saveSettings()

	got, err := st.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.KeepAliveEnabled() {
		t.Error("KeepAliveEnabled = true, want the saved false")
	}

	if got.IdleDisconnectEnabled() {
		t.Error("IdleDisconnectEnabled = true, want the saved false")
	}

	if want := 42 * time.Minute; got.IdleTimeout() != want {
		t.Errorf("IdleTimeout = %s, want %s", got.IdleTimeout(), want)
	}

	if want := 55 * time.Second; got.ReconnectMaxDelay() != want {
		t.Errorf("ReconnectMaxDelay = %s, want %s", got.ReconnectMaxDelay(), want)
	}

	// The defaults are persisted explicitly too (so an older build reading the
	// file still sees the same behavior).
	a.keepAlive = client.DefaultKeepAlive
	a.idleDisconnect = client.DefaultIdleDisconnect
	a.idleTimeout = time.Duration(client.DefaultIdleTimeoutMinutes) * time.Minute
	a.reconnectMax = time.Duration(client.DefaultReconnectMaxSeconds) * time.Second

	a.saveSettings()

	got, err = st.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !got.KeepAliveEnabled() {
		t.Fatal("default keep-alive preference did not round-trip")
	}

	if got.IdleDisconnectEnabled() {
		t.Fatal("default idle-disconnect preference did not round-trip as off")
	}
}

// TestIdlePolicyFollowsForeground is the core power rule: the idle cutoff is
// suspended while the app is in the foreground and enabled (with a fresh
// countdown) when it goes to the background.
func TestIdlePolicyFollowsForeground(t *testing.T) {
	a := newTestApp(t)

	a.keepAlive = true
	a.idleDisconnect = true
	a.idleTimeout = 7 * time.Minute
	a.foreground = true
	a.identity = &client.Identity{Name: "test-client"}

	cl := client.New(client.Options{
		Identity: &client.Identity{Name: "test-client"},
		Logger:   log.New(io.Discard, "", 0),
	})

	a.cl = cl

	a.applyIdlePolicyTo(cl)

	if got := cl.IdleTimeout(); got != 0 {
		t.Fatalf("foreground IdleTimeout = %s, want 0 (suspended)", got)
	}

	a.setAppForeground(false)

	if got, want := cl.IdleTimeout(), 7*time.Minute; got != want {
		t.Fatalf("background IdleTimeout = %s, want %s", got, want)
	}

	a.setAppForeground(true)

	if got := cl.IdleTimeout(); got != 0 {
		t.Fatalf("foreground again IdleTimeout = %s, want 0", got)
	}

	// Disabling the cutoff while backgrounded disables it immediately.
	a.foreground = false
	a.idleDisconnect = false
	a.applyConnectionSettings()

	if got := cl.IdleTimeout(); got != 0 {
		t.Fatalf("disabled IdleTimeout = %s, want 0", got)
	}

	// Turning keep-alive off also suspends the cutoff (the session is
	// foreground-only then).
	a.idleDisconnect = true
	a.keepAlive = false
	a.applyConnectionSettings()

	if got := cl.IdleTimeout(); got != 0 {
		t.Fatalf("keep-alive-off IdleTimeout = %s, want 0", got)
	}
}

// TestReconnectStatusText covers the status-bar messages while a session is
// re-established.
func TestReconnectStatusText(t *testing.T) {
	a := &App{}

	a.mu.Lock()
	a.reconnecting = true
	a.reconnectAttempt = 3
	a.reconnectDelay = 10 * time.Second

	text := a.reconnectStatusTextLocked()

	a.mu.Unlock()

	if !strings.Contains(text, "attempt 3") || !strings.Contains(text, "10s") {
		t.Fatalf("reconnect status = %q, want the attempt and delay", text)
	}

	a.mu.Lock()
	a.reconnectAttempt = 0
	a.reconnectDelay = 0

	text = a.reconnectStatusTextLocked()

	a.mu.Unlock()

	if !strings.Contains(text, "reconnecting") {
		t.Fatalf("reconnect status = %q, want a reconnecting hint", text)
	}
}

// TestKeepAliveEnabledReadsSetting guards the keeper's live toggle.
func TestKeepAliveEnabledReadsSetting(t *testing.T) {
	a := &App{keepAlive: true}

	if !a.keepAliveEnabled() {
		t.Fatal("keepAliveEnabled = false, want true")
	}

	a.mu.Lock()
	a.keepAlive = false
	a.mu.Unlock()

	if a.keepAliveEnabled() {
		t.Fatal("keepAliveEnabled = true, want false")
	}
}
