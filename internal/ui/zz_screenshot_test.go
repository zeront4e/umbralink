//go:build !nogui

package ui

import (
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"github.com/zeront4e/umbralink/internal/client"
)

// shotsEnv gates TestScreenshots: it is a manual development tool (renders
// the modal dialogs to PNGs under /tmp/uidlg for visual review), not an
// assertion-bearing test. It must stay opt-in because it runs *after*
// TestConnectDoesNotDeadlock, which leaves a background goroutine behind that
// builds a Fyne dialog; Fyne's test driver executes fyne.Do on whatever
// goroutine calls it and its text measuring cache is process-global, so the
// two tests' measuring work corrupts harfbuzz state and panics.
const shotsEnv = "UMBRALINK_UI_SCREENSHOTS"

func newShotApp(t *testing.T) *App {
	a := &App{
		fyneApp:   test.NewApp(),
		logger:    log.New(io.Discard, "", 0),
		svcStatus: map[string]bool{},
	}

	test.ApplyTheme(t, theme.DarkTheme())

	ident, err := client.NewIdentityStore(filepath.Join(t.TempDir(), "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	a.ident = ident

	// The stores must be wired (non-nil) so refreshSettingsTab can read
	// their file paths; a nil typed store would panic in filePathOf.
	a.dataDir = t.TempDir()

	srv, err := client.NewServerStore(filepath.Join(a.dataDir, "servers.json"))
	if err != nil {
		t.Fatal(err)
	}

	svc, err := client.NewServiceStore(filepath.Join(a.dataDir, "myservices.json"))
	if err != nil {
		t.Fatal(err)
	}

	st, err := client.NewSettingsStore(a.dataDir)
	if err != nil {
		t.Fatal(err)
	}

	a.servers = srv
	a.services = svc
	a.settings = st

	a.win = a.fyneApp.NewWindow("umbralink")

	a.entries = []client.ServerEntry{{
		ID: "local", Name: "Local", Host: "127.0.0.1", Port: 8443,
		Path: "/umbralink/grrqs3qpx6fvfvrn", Description: "Local test server.",
	}}

	a.selIdx = 0
	a.buildUI()
	a.win.Resize(fyne.NewSize(1024, 650))
	a.win.Show()

	return a
}

func shot(t *testing.T, a *App, name string, open func()) {
	open()

	img := a.win.Canvas().Capture()

	if err := os.MkdirAll("/tmp/uidlg", 0o755); err != nil {
		t.Fatal(err)
	}

	f, err := os.Create(filepath.Join("/tmp/uidlg", name+".png"))

	if err != nil {
		t.Fatal(err)
	}

	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}

	f.Close()

	if ov := a.win.Canvas().Overlays().Top(); ov != nil {
		ov.Hide()
	}
}

func TestScreenshots(t *testing.T) {
	if os.Getenv(shotsEnv) == "" {
		t.Skipf("visual helper; set %s=1 to render the dialogs to /tmp/uidlg", shotsEnv)
	}

	a := newShotApp(t)

	shot(t, a, "add-server", func() { a.showServerDialog(nil) })

	shot(t, a, "add-server-manual", func() {
		a.showServerDialog(nil)

		test.Tap(mustFindDialogButton(t, a.win, serverModeManual))
	})

	shot(t, a, "add-server-url", func() {
		a.showServerDialog(nil)

		test.Tap(mustFindDialogButton(t, a.win, serverModeURL))
	})
	shot(t, a, "add-service", func() { a.showMyServiceDialog(nil) })

	shot(t, a, "new-identity", func() {
		a.showIdentityCreateDialog(func(string, string, bool) {})
	})

	shot(t, a, "passphrase", func() {
		a.showPassphraseDialog("Unlock identity \"client-a\"", func(string, bool) {})
	})

	shot(t, a, "qr-import", func() { a.showQRImportDialog() })

	shot(t, a, "no-identity", func() {
		dialog.NewConfirm("No identity",
			"No client identity exists yet.\nCreate a new keypair now?",
			func(bool) {}, a.win).Show()
	})
}
