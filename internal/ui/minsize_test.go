//go:build !nogui

package ui

import (
	"io"
	"log"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/zeront4e/umbralink/internal/client"
)

// newMinSizeApp builds a fully wired App — identity, stores, Prism theme, one
// saved server, UI built, window shown — as Run does, so the window
// content's minimum size can be asserted.
func newMinSizeApp(t *testing.T) *App {
	t.Helper()

	a := &App{
		fyneApp:   test.NewApp(),
		logger:    log.New(io.Discard, "", 0),
		svcStatus: map[string]bool{},
	}

	a.prism = newPrismTheme(client.ThemeDark)
	a.fyneApp.Settings().SetTheme(a.prism)

	ident, err := client.NewIdentityStore(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatal(err)
	}

	a.ident = ident
	if _, err := ident.Generate("desktop", "pw"); err != nil {
		t.Fatal(err)
	}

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
		Path: "/umbralink/grrqs3qpx6fvfvrn",
	}}

	a.selIdx = 0
	a.buildUI()

	a.win.Show()
	a.win.Resize(fyne.NewSize(920, 640))

	return a
}

// TestWindowMinSizeStaysSmall is a regression test for the window min-size
// blow-up that happened when the Settings tab was added: AppTabs reports the
// maximum min size of ALL tab contents, so one long unwrapped label pinned
// the whole window at ~1152x968 (and the GL driver clamps the window up to
// the content min, so it could not be shrunk). The tab bodies now scroll
// (which caps their min height) and their descriptive labels wrap (which
// caps their min width), so the content minimum must stay small enough that
// the window can be shrunk well below its default 1070x720.
func TestWindowMinSizeStaysSmall(t *testing.T) {
	a := newMinSizeApp(t)

	content := a.win.Canvas().Content()
	if content == nil {
		t.Fatal("no canvas content")
	}

	const maxW, maxH = 700.0, 600.0

	check := func(name string, obj fyne.CanvasObject) {
		t.Helper()

		ms := obj.MinSize()

		if ms.Width > maxW || ms.Height > maxH {
			t.Errorf("%s MinSize = %.0f x %.0f; must stay under %gx%g so the window can be shrunk", name, ms.Width, ms.Height, maxW, maxH)
		}
	}

	check("content", content)
	check("servers tab", a.serversTab)
	check("my services tab", a.myServicesTab)
	check("services tab", a.servicesTab)
	check("identity tab", a.identityTab)
	check("settings tab", a.settingsTab)
	check("log tab", a.logTab)
}
