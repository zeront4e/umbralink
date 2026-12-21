//go:build !nogui

package ui

import (
	"io"
	"log"
	"net"
	"path/filepath"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
)

// blackholeUDP returns a UDP listener (and the port it owns) that never
// answers, so a QUIC dial to it stays "in progress" (connecting) until the
// listener is closed. The listener is closed when the test ends.
func blackholeUDP(t *testing.T) (net.PacketConn, int) {
	t.Helper()

	c, err := net.ListenPacket("udp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { c.Close() })

	return c, c.LocalAddr().(*net.UDPAddr).Port
}

// newConnectTestApp builds an App with a stored (and unlocked-via-password)
// identity, so a connect() never shows the identity dialogs — the background
// doConnect goroutine then performs no text measurement (which is not safe to
// run concurrently with the test's own layout work).
func newConnectTestApp(t *testing.T, entries []client.ServerEntry) *App {
	t.Helper()

	fyneApp := test.NewApp()

	a := &App{
		fyneApp:   fyneApp,
		win:       fyneApp.NewWindow("test"),
		logger:    log.New(io.Discard, "", 0),
		statusBar: widget.NewLabel("Not connected"),
		entries:   entries,
		selIdx:    0,
		svcStatus: map[string]bool{},
	}

	ident, err := client.NewIdentityStore(filepath.Join(t.TempDir(), "identity.json"))

	if err != nil {
		t.Fatalf("NewIdentityStore: %v", err)
	}

	if _, err := ident.Generate("test-client", "pw"); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	a.ident = ident
	a.opts.Password = "pw"
	a.win.Show()

	return a
}

// TestConnectDoesNotDeadlock is a regression test for a self-deadlock in
// App.connect: it used to hold a.mu while calling selectedEntry (which locks
// a.mu again, and sync.Mutex is not reentrant), freezing the UI thread on the
// very first connect. connect() must return promptly and must reach the
// "Connecting…" status bar, proving it got past the selectedEntry call.
func TestConnectDoesNotDeadlock(t *testing.T) {
	_, port := blackholeUDP(t) // keeps the dial in progress for the whole test

	a := newConnectTestApp(t, []client.ServerEntry{
		{Name: "test-server", Host: "127.0.0.1", Port: port},
	})

	done := make(chan struct{})

	go func() {
		a.connect()
		close(done)
	}()

	select {
	case <-done:
		// connect() returned — no deadlock.
	case <-time.After(3 * time.Second):
		t.Fatal("connect() did not return: UI thread self-deadlock")
	}

	// connect() got past selectedEntry and set the connecting status bar.
	// (The blackholed dial guarantees it has not yet been overwritten by a
	// failure message.)
	if got, want := a.statusBar.Text, "Connecting to test-server…"; got != want {
		t.Fatalf("statusBar = %q, want %q", got, want)
	}
}

// TestOnlyOneServerConnectable is a regression test for the single-session
// guarantee: while a dial is in progress or a session is active, connect()
// must refuse to start another session and every other row's Connect button
// must render disabled (the active row shows Disconnect instead).
func TestOnlyOneServerConnectable(t *testing.T) {
	_, port := blackholeUDP(t) // keeps the dial in progress for the whole test

	a := newConnectTestApp(t, []client.ServerEntry{
		{ID: "one", Name: "one", Host: "127.0.0.1", Port: port},
		{ID: "two", Name: "two", Host: "127.0.0.2", Port: 8443},
	})

	// connButtons renders one row per entry with the same state the server
	// list would compute, and returns their Connect/Disconnect buttons.
	connButtons := func() []*widget.Button {
		a.mu.Lock()

		entries := a.entries

		connected := a.connected

		anyConn := a.cl != nil || a.connecting || a.reconnecting

		reconnecting := a.reconnecting

		a.mu.Unlock()

		var btns []*widget.Button

		for i, e := range entries {
			row := newServerRow(a.rowCardInset(), a.rowActionsPad())

			entryConnected := connected != nil && connected.ID == e.ID

			a.applyServerRow(row, e, i, entryConnected, anyConn, entryConnected && reconnecting)

			btns = append(btns, row.conn)
		}

		return btns
	}

	// Idle: both rows offer an enabled Connect.
	for i, b := range connButtons() {
		if b.Disabled() {
			t.Fatalf("row %d Connect disabled while idle", i)
		}
	}

	// Dial in progress: connect() set the flag, so both rows' Connect
	// buttons are disabled and a second connect() is a no-op.
	a.connect()

	if got, want := a.statusBar.Text, "Connecting to one…"; got != want {
		t.Fatalf("statusBar = %q, want %q", got, want)
	}

	for i, b := range connButtons() {
		if !b.Disabled() {
			t.Fatalf("row %d Connect enabled while a dial is in progress", i)
		}
	}

	barBefore := a.statusBar.Text

	a.mu.Lock()

	a.selIdx = 1

	a.mu.Unlock()

	a.connect() // must be refused while busy

	if a.statusBar.Text != barBefore {
		t.Fatal("a second connect() changed the status bar while busy")
	}

	// Session active on entry 0: its row shows an enabled Disconnect, the
	// other row's Connect stays disabled.
	a.mu.Lock()

	a.connecting = false
	a.cl = client.New(client.Options{Identity: &client.Identity{Name: "desktop"}})
	a.connected = &a.entries[0]

	a.mu.Unlock()

	btns := connButtons()

	if got, want := btns[0].Text, "Disconnect"; got != want {
		t.Fatalf("row 0 button = %q, want %q", got, want)
	}

	if btns[0].Disabled() {
		t.Fatal("row 0 Disconnect disabled while it is the active session")
	}

	if btns[1].Text != "Connect" || !btns[1].Disabled() {
		t.Fatal("row 1 must show a disabled Connect while another session is active")
	}
}

// TestStatusBarShowsIdentityName is a regression test for "Connected as
// connected": the periodic RTT status overwrites Status.Detail with a bare
// "connected", but the bar must keep showing the identity's name.
func TestStatusBarShowsIdentityName(t *testing.T) {
	fyneApp := test.NewApp()

	a := &App{
		fyneApp:   fyneApp,
		win:       fyneApp.NewWindow("test"),
		statusBar: widget.NewLabel("Not connected"),
		svcStatus: map[string]bool{},
	}

	a.win.Show()

	a.mu.Lock()

	a.cl = client.New(client.Options{Identity: &client.Identity{Name: "desktop"}})
	a.status = client.Status{Connected: true, RTT: 120 * time.Millisecond, Detail: "connected"}

	a.mu.Unlock()

	a.updateStatusBar()

	if got, want := a.statusBar.Text, "Connected as desktop · rtt 100ms"; got != want {
		t.Fatalf("statusBar = %q, want %q", got, want)
	}
}
