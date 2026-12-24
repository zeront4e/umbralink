//go:build !nogui

package ui

import (
	"reflect"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
)

// findLiveRow locates the first serverRow (and its listItem wrapper) in the
// list's scroller content - the live pooled rows, as opposed to the template.
// The list keeps a row at its size across a refresh, so this is the only way
// to assert the geometry a row actually has on screen after a wide→compact
// switch (the bug this suite guards).
func findLiveRow(t *testing.T, a *App) (*serverRow, fyne.CanvasObject) {
	t.Helper()

	lv := reflect.ValueOf(a.serversList).Elem()

	scroller := lv.FieldByName("scroller")

	if !scroller.IsValid() || scroller.IsNil() {
		t.Fatal("list scroller not found")
	}

	scr := (*listScroller)(scroller.UnsafePointer())

	cont, ok := scr.Content.(*fyne.Container)

	if !ok {
		t.Fatal("list scroller content is not a container")
	}

	for _, o := range cont.Objects {
		w, ok := o.(fyne.Widget)

		if !ok {
			continue
		}

		for _, ch := range w.CreateRenderer().Objects() {
			if r, ok := ch.(*serverRow); ok {
				return r, o
			}
		}
	}

	return nil, nil
}

// listScroller aliases container.Scroll so the test can reach the list's
// private scroller by pointer without depending on Fyne's internal field
// name in the type assertion.
type listScroller = container.Scroll

// offsetIn returns target's cumulative position relative to root by walking
// the container tree (a server card is all plain containers). ok is false if
// target is not under root.
func offsetIn(root, target fyne.CanvasObject) (fyne.Position, bool) {
	if root == target {
		return fyne.NewPos(0, 0), true
	}

	cont, ok := root.(*fyne.Container)

	if !ok {
		return fyne.NewPos(0, 0), false
	}

	for _, o := range cont.Objects {
		pos, ok := offsetIn(o, target)

		if ok {
			return o.Position().Add(pos), true
		}
	}

	return fyne.NewPos(0, 0), false
}

// TestServerRowRelayoutsOnCompactSwitch is a regression test for the phone
// (wide→compact) server card: a row first laid out in the wide layout (full
// "Connect"/"Edit"/"Delete" button text) is reused when the window shrinks to
// a phone and the button text drops to icon-only. The row's size is unchanged,
// so Fyne would never re-run the card's border/box layout and the stale wide
// action-box width would survive - computing the name's width (size − left −
// right) as negative, i.e. the name and icon vanish. applyServerRow forces a
// re-layout so the name must keep a positive width.
func TestServerRowRelayoutsOnCompactSwitch(t *testing.T) {
	a := newMinSizeApp(t) // 920x640, wide

	a.mu.Lock()

	a.entries = []client.ServerEntry{{
		ID: "home-relay", Name: "home-relay", Host: "home-relay.example.com", Port: 8443,
	}}

	a.mu.Unlock()

	a.refreshServersList()
	_ = a.win.Canvas().Capture() // the row is laid out in the WIDE layout

	// Shrink to a phone: the same pooled row is reused with icon-only buttons.
	a.win.Resize(fyne.NewSize(384, 823))
	_ = a.win.Canvas().Capture()

	row, item := findLiveRow(t, a)

	if row == nil {
		t.Fatal("no live server row")
	}

	t.Logf("listItem=%v row=%v min=%v name=%v conn=%v",
		item.Size(), row.Size(), row.MinSize(), row.name.Size(), row.conn.Size())

	if w := row.name.Size().Width; w <= 0 {
		t.Errorf("name width = %v, want > 0 (stale wide geometry was not re-laid out)", w)
	}

	// The compact action box is icon-only, so its width must drop to roughly
	// three small buttons - not the wide "Connect/Edit/Delete" text width.
	if w := row.conn.Size().Width; w > 60 {
		t.Errorf("connect button width = %v, want <= 60 (icon-only in the compact layout)", w)
	}
}

// TestFormDialogFitsCanvasWidth is a regression test for modals wider than the
// screen: a widget.Form's minimum width is pinned by its widest single-line
// element (a non-wrapping hint, or a long label/check-box label). Without the
// width cap, a form with a long label reports a minimum wider than the window,
// Fyne grows the popup to it and centers it, clipping both edges on a phone.
// The cap keeps the popup inside the canvas.
func TestFormDialogFitsCanvasWidth(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(384, 823))
	_ = win.Canvas().Capture()

	// A label far wider than the phone content width (mimics a long check-box
	// label): wide enough that, uncapped, the popup would run off the screen.
	long := strings.Repeat("a very long form label that will not fit a phone ", 2)

	d := showFormDialog(win, "New keypair", "Create", "Cancel",
		[]*widget.FormItem{{Text: long, Widget: widget.NewEntry()}}, func(bool) {})

	defer d.Hide()

	_ = win.Canvas().Capture()

	popup := findDialogPopup(win)

	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}

	// The cap must keep the modal at its intended (canvas-bounded) dialog
	// width. Uncapped, the long label inflates the popup's minimum past the
	// window, so Fyne sizes it to the full canvas (and, if ever laid out at
	// its minimum, centers it off-screen and clips both edges - the modal's
	// title and left labels run off the left of the phone). Capped, it stays
	// the dialog width and is centered with a margin.
	want := dialogWidth(win)

	if got := popup.Size().Width; got > want {
		t.Errorf("popup width = %v, want <= %v (the dialog width) - the modal must not be inflated past the window by long form text",
			got, want)
	}

	if got := popup.Position().X; got <= 0 {
		t.Errorf("popup x = %v, want > 0 (centered with a margin, not pinned to the screen's left edge)", got)
	}

	// The form must remain reachable through the width-cap wrapper.
	if findDialogForm(win) == nil {
		t.Error("dialog form not found through the width-cap wrapper")
	}
}

// TestFormDialogWidthCapDoesNotShrinkShortForms proves the width cap is only a
// guard against overflow: a form whose natural minimum already fits the window
// is not narrowed by it (the popup follows the dialog's normal width).
func TestFormDialogWidthCapDoesNotShrinkShortForms(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(384, 823))
	_ = win.Canvas().Capture()

	d := showFormDialog(win, "New keypair", "Create", "Cancel",
		[]*widget.FormItem{
			{Text: "Client name", Widget: widget.NewEntry()},
			{Text: "Password", Widget: widget.NewPasswordEntry()},
		}, func(bool) {})

	defer d.Hide()

	_ = win.Canvas().Capture()

	popup := findDialogPopup(win)

	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}

	// A short form's natural width is well under dialogWidth, so the popup
	// must be the full (capped-to-canvas) dialog width, not a shrunken one.
	want := dialogWidth(win)

	if got := popup.Size().Width; got != want {
		t.Errorf("popup width = %v, want %v (the unshrunk dialog width)", got, want)
	}
}

// TestServerRowGrowsForWrappedAddress is a regression test for the phone
// (compact) server card: the list's row height is the template's single-line
// height, but the host:port line wraps at the card's real width, so a long
// address (with its badge) needs two or more lines and the overflow ran past
// the card's bottom edge ("e:8443" below the rounded surface). applyServerRow
// must grow the row (SetItemHeight) so the wrapped lines stay inside the card.
func TestServerRowGrowsForWrappedAddress(t *testing.T) {
	a := newMinSizeApp(t) // 920x640, wide

	a.mu.Lock()

	// A long address with a cert-pin badge: wide enough that the host:port
	// line wraps inside the narrow (phone) card.
	a.entries = []client.ServerEntry{{
		ID: "home-relay", Name: "home-relay",
		Host: "home-relay.example.com", Port: 8443,
		Pin: "cHBFx3yW1Q7mVfXQvBk8jPn9rT2sY5uG4hA6dE0wLZk=",
	}}

	a.mu.Unlock()

	a.refreshServersList()

	// Shrink to a phone: the card is narrow enough that the address wraps.
	a.win.Resize(fyne.NewSize(384, 823))
	_ = a.win.Canvas().Capture()

	row, _ := findLiveRow(t, a)

	if row == nil {
		t.Fatal("no live server row")
	}

	text := "home-relay.example.com:8443  (cert pinned)"

	oneLine := wrappedLabelHeight(text, 1000, fyne.TextStyle{})

	subH := wrappedLabelHeight(text, row.sub.Size().Width, fyne.TextStyle{})

	if subH <= oneLine+0.5 {
		t.Fatalf("premise broken: the address did not wrap at sub width %v (subH=%v, oneLine=%v)",
			row.sub.Size().Width, subH, oneLine)
	}

	// The host:port text's bottom edge (relative to the row) must not run
	// past the card surface, which ends one padded-container padding above
	// the row's bottom edge.
	pos, ok := offsetIn(row.content, row.sub)

	if !ok {
		t.Fatal("host:port label not found under the row content")
	}

	bottom := pos.Y + subH

	edge := row.Size().Height - theme.Padding()

	t.Logf("row=%v subW=%v subH=%v oneLine=%v pos=%v bottom=%v cardEdge=%v",
		row.Size(), row.sub.Size().Width, subH, oneLine, pos, bottom, edge)

	if bottom > edge+1 {
		t.Errorf("address bottom = %v, card surface ends at %v - the wrapped address overflows the card",
			bottom, edge)
	}
}

// TestServerRowContentInsetFromCardSurface is a regression test for the
// per-card action buttons sticking to the top of the card surface: the card's
// border layout must inset its content on all four sides (the same inset as
// the left/right edges), so in both the wide and the compact layout the
// buttons sit a full inset+padding below the surface's top edge and the
// host:port line a matching margin above the surface's bottom edge.
func TestServerRowContentInsetFromCardSurface(t *testing.T) {
	a := newMinSizeApp(t) // 920x640, wide

	check := func(label string) {
		t.Helper()

		row := newServerRow(a.rowCardInset(), a.rowActionsPad())

		a.mu.Lock()

		e := a.entries[0]

		a.mu.Unlock()

		a.applyServerRow(row, e, 0, false, false, false)

		row.Resize(row.MinSize())

		bgPos, ok := offsetIn(row.content, row.bg)

		if !ok {
			t.Fatalf("%s: card surface not found under the row content", label)
		}

		btnPos, ok := offsetIn(row.content, row.conn)

		if !ok {
			t.Fatalf("%s: Connect button not found under the row content", label)
		}

		subPos, ok := offsetIn(row.content, row.sub)

		if !ok {
			t.Fatalf("%s: host:port label not found under the row content", label)
		}

		margin := a.rowCardInset() + theme.Padding()

		top := btnPos.Y - bgPos.Y

		t.Logf("%s: row=%v button top = %v below the surface top (want >= %v)",
			label, row.Size(), top, margin)

		if top < margin-1 {
			t.Errorf("%s: Connect button top = %v below the surface top, want >= %v (not stuck to the card top)",
				label, top, margin)
		}

		bottom := row.Size().Height - theme.Padding() - (subPos.Y + row.sub.Size().Height)

		if bottom < margin-1 {
			t.Errorf("%s: host:port bottom = %v above the surface bottom, want >= %v (symmetric card inset)",
				label, bottom, margin)
		}
	}

	check("wide")

	a.win.Resize(fyne.NewSize(360, 832)) // phone: compact, tighter inset

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	check("compact")
}

// TestNotificationModalFitsCanvasWidth guards the notification settings
// modal against the phone overflow bug: its long service name, wrapping body,
// check label and buttons must stay inside the dialog width, with no HBox
// pinning an oversized minimum width.
func TestNotificationModalFitsCanvasWidth(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(384, 823))
	_ = win.Canvas().Capture()

	a := &App{win: win}
	owner := strings.Repeat("a-very-long-owner-name-", 3)
	service := strings.Repeat("a-very-long-service-name-", 3)
	a.showServiceNotificationsDialog(owner, service)

	_ = win.Canvas().Capture()

	popup := findDialogPopup(win)
	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}
	defer popup.Hide()

	want := dialogWidth(win)
	if got := popup.Size().Width; got > want {
		t.Fatalf("popup width = %v, want <= %v (the dialog width) - the notification modal must not overflow horizontally", got, want)
	}
	if got := popup.Position().X; got <= 0 {
		t.Fatalf("popup x = %v, want > 0 (centered, not clipped at the left edge)", got)
	}
}
