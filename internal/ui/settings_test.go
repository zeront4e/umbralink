//go:build !nogui

package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
)

// TestSettingsTabBuildsWithEnabledChecks is a regression test for a startup
// hang: Fyne fires Check.OnChanged from SetChecked during construction. The
// idle-disconnect callback calls refreshSettingsTab, so when the saved setting
// was true (the default) building the tab recursed forever - the GUI logged
// its start line and never showed a window. Callbacks must be attached only
// after the initial SetChecked.
func TestSettingsTabBuildsWithEnabledChecks(t *testing.T) {
	a := newTestApp(t)

	a.dataDir = t.TempDir()

	var err error

	if a.ident, err = client.NewIdentityStore(filepath.Join(a.dataDir, "identity.json")); err != nil {
		t.Fatal(err)
	}

	if a.settings, err = client.NewSettingsStore(a.dataDir); err != nil {
		t.Fatal(err)
	}

	a.keepAlive = true
	a.idleDisconnect = true
	a.requireVerified = true

	a.buildSettingsTab()

	var idle *widget.Check

	for _, o := range a.settingsBody.Objects {
		if c, ok := o.(*widget.Check); ok && c.Text == "Disconnect when idle" {
			idle = c
			break
		}
	}

	if idle == nil {
		t.Fatal("settings tab is missing the Disconnect when idle check")
	}

	if !idle.Checked {
		t.Fatal("Disconnect when idle must reflect the saved true setting")
	}

	// Toggling it must still update the setting and rebuild the tab. With
	// idleDisconnect=false, the rebuilt check's initial SetChecked does not
	// fire its callback.
	idle.SetChecked(false)

	if a.idleDisconnect {
		t.Fatal("toggling Disconnect when idle off did not update the setting")
	}

	for _, o := range a.settingsBody.Objects {
		if c, ok := o.(*widget.Check); ok && c.Text == "Disconnect when idle" && c.Checked {
			t.Fatal("rebuilt Disconnect when idle check still shows checked")
		}
	}
}

// TestSettingsFileRowsStackPathBelowLabel is a regression test for the
// settings path clipping on the phone: the old horizontal "name: path" row
// gave the wrapping path only its tiny minimum width (a few pixels), which
// clipped the path to "/da". Each row must stack the name on top with the
// full path below it, and the path must wrap at the row's full width - its
// minimum width stays small, so a long path cannot pin the tab past the
// phone.
func TestSettingsFileRowsStackPathBelowLabel(t *testing.T) {
	a := newTestApp(t)

	// A deliberately long data directory: its file paths are the strings the
	// phone used to clip.
	a.dataDir = filepath.Join(t.TempDir(), "a", "very", "long", "settings",
		"directory", "to", "test", "the", "path", "wrapping", "of", "the", "storage", "rows")

	ident, err := client.NewIdentityStore(filepath.Join(a.dataDir, "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	st, err := client.NewSettingsStore(a.dataDir)

	if err != nil {
		t.Fatal(err)
	}

	a.ident = ident
	a.settings = st

	a.buildSettingsTab()

	rows := 0

	for _, o := range a.settingsBody.Objects {
		var children []fyne.CanvasObject
		switch row := o.(type) {
		case *fyne.Container:
			children = row.Objects
		}

		if len(children) != 2 {
			continue
		}

		name, nameOK := children[0].(*widget.Label)
		path, pathOK := children[1].(*widget.Label)

		if !nameOK || !pathOK || !strings.HasSuffix(path.Text, ".json") {
			continue
		}

		rows++

		if path.Wrapping != fyne.TextWrapWord {
			t.Errorf("%s row: path wrapping = %v, want word wrap (not a mid-word clip)", name.Text, path.Wrapping)
		}

		// The wrapping label's minimum width is a couple of paddings, not the
		// path length (~400px) - that is what used to clip it on the phone.
		if w := path.MinSize().Width; w > 100 {
			t.Errorf("%s row: path MinSize width = %v, want <= 100 (wrapping must not pin the tab)", name.Text, w)
		}
	}

	if rows != 5 {
		t.Fatalf("found %d stacked file rows, want 5 (identity, servers, services, preferences, HTTP API)", rows)
	}

	// The whole tab still fits a phone in portrait.
	a.win.Resize(fyne.NewSize(384, 823))

	if ms := a.settingsTab.MinSize(); ms.Width > 384 {
		t.Errorf("settings tab MinSize width = %v, want <= 384 (fits a phone)", ms.Width)
	}
}
