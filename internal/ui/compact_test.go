//go:build !nogui

package ui

import (
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// checkServerRowButtons asserts the per-row action button texts for the
// current layout. In the compact (phone) layout the rows are icon-only so
// name + three buttons fit a narrow width; otherwise they carry their text.
// A freshly created row is rendered through the app's own row renderer, so
// the assertion follows exactly what the list would draw at either width.
func checkServerRowButtons(t *testing.T, a *App, compact bool) {
	t.Helper()

	a.mu.Lock()

	if len(a.entries) == 0 {
		a.mu.Unlock()

		t.Fatal("no saved server entry")
	}

	e := a.entries[0]

	a.mu.Unlock()

	row := newServerRow(a.rowCardInset(), a.rowActionsPad())

	a.applyServerRow(row, e, 0, false, false, false)

	want := map[string]string{"conn": "Connect", "edit": "Edit", "del": "Delete"}

	if compact {
		want = map[string]string{"conn": "", "edit": "", "del": ""}
	}

	if row.conn.Text != want["conn"] {
		t.Errorf("row Connect button text = %q, want %q (compact=%v)", row.conn.Text, want["conn"], compact)
	}

	if row.edit.Text != want["edit"] {
		t.Errorf("row Edit button text = %q, want %q (compact=%v)", row.edit.Text, want["edit"], compact)
	}

	if row.del.Text != want["del"] {
		t.Errorf("row Delete button text = %q, want %q (compact=%v)", row.del.Text, want["del"], compact)
	}
}

// checkBrandChrome asserts the brand-header chrome (mark size, mode toggle
// and server-tab header buttons) matches the layout mode.
func checkBrandChrome(t *testing.T, a *App, compact bool) {
	t.Helper()

	if a.compact != compact {
		t.Fatalf("a.compact = %v, want %v", a.compact, compact)
	}

	brand := fyne.NewSize(72, 72)
	modeText, addText, qrText := a.modeLabel(), "Add server", "Import QR"

	if compact {
		brand = fyne.NewSize(56, 56)
		modeText, addText, qrText = "", "", ""
	}

	if got := a.brandIcon.MinSize(); got != brand {
		t.Errorf("brand mark min size = %v, want %v (compact=%v)", got, brand, compact)
	}

	if got := a.btnMode.Text; got != modeText {
		t.Errorf("mode toggle text = %q, want %q (compact=%v)", got, modeText, compact)
	}

	if got := a.serversAddBtn.Text; got != addText {
		t.Errorf("Add server button text = %q, want %q (compact=%v)", got, addText, compact)
	}

	if got := a.serversQRBtn.Text; got != qrText {
		t.Errorf("Import QR button text = %q, want %q (compact=%v)", got, qrText, compact)
	}
}

// TestCompactLayoutSwitchesOnNarrowWindow is a regression test for the phone
// (portrait) layout: when the window drops below narrowWidth the app must
// switch to the compact layout (smaller brand mark, icon-only buttons) and
// switch back when it widens again.
func TestCompactLayoutSwitchesOnNarrowWindow(t *testing.T) {
	a := newMinSizeApp(t) // 920x640, wide

	checkBrandChrome(t, a, false)
	checkServerRowButtons(t, a, false)

	// A phone in portrait (~390 logical px wide).
	a.win.Resize(fyne.NewSize(390, 844))

	checkBrandChrome(t, a, true)
	checkServerRowButtons(t, a, true)

	// Widening back must restore the regular layout.
	a.win.Resize(fyne.NewSize(920, 640))

	checkBrandChrome(t, a, false)
	checkServerRowButtons(t, a, false)
}

// TestStatusBarTruncatesLongErrors is a regression test for the unreadable
// error dump in the footer: a long status/error message must truncate to a
// single line (with an ellipsis) rather than wrap into many lines that grow
// the footer and cover the tab body, or clip ambiguously at the screen edge.
// The bar stays one line tall and the content's minimum still fits a phone,
// so the window stays usable in portrait.
func TestStatusBarTruncatesLongErrors(t *testing.T) {
	a := newMinSizeApp(t)

	long := "Connection failed: " + strings.Repeat("TLS handshake error: certificate verification failed ", 10)

	if n := len(long); n < 100 {
		t.Fatalf("test error string too short: %d chars", n)
	}

	if a.statusBar.Truncation != fyne.TextTruncateEllipsis {
		t.Fatalf("status bar truncation = %v, want %v (single line + ellipsis, not wrap or clip)", a.statusBar.Truncation, fyne.TextTruncateEllipsis)
	}

	a.setBars(long)

	if a.statusBar.Text != long {
		t.Fatal("status bar did not receive the error text")
	}

	// At phone width (compact layout) the bar must stay one line tall - a
	// wrapping label of this text would be many lines and grow the footer.
	a.win.Resize(fyne.NewSize(390, 844))

	if h := a.statusBar.Size().Height; h > 45 {
		t.Errorf("status bar height = %v with a %d-char error, want <= 45 (single line, not wrapped)", h, len(long))
	}

	// The whole content's minimum still fits on screen, so nothing is clipped.
	content := a.win.Canvas().Content()

	if content == nil {
		t.Fatal("no canvas content")
	}

	if w := content.MinSize().Width; w > 390 {
		t.Errorf("content MinSize width = %v at a 390px window, want <= 390 (fits a phone)", w)
	}

	// And the bar itself lays out inside the canvas width.
	if w := a.statusBar.Size().Width; w > 390 {
		t.Errorf("status bar width = %v at a 390px canvas, want <= 390", w)
	}
}

// TestIdentityTabNoIdentityFitsPhone is a regression test for the phone
// screen: with no identity stored the tab shows a full-sentence description
// plus the "Create keypair" button. The description must wrap at word
// boundaries (TextWrapWord, not mid-word TextWrapBreak) and must not pin the
// tab wider than the phone, so nothing runs off the screen edge in portrait.
func TestIdentityTabNoIdentityFitsPhone(t *testing.T) {
	a := newMinSizeApp(t)

	ident, err := client.NewIdentityStore(filepath.Join(t.TempDir(), "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	a.ident = ident

	if a.ident.Exists() {
		t.Fatal("expected a store with no identity")
	}

	a.refreshIdentityTab()

	a.win.Resize(fyne.NewSize(384, 823))

	var desc *widget.Label

	for _, o := range a.identityBody.Objects {
		if l, ok := o.(*widget.Label); ok && strings.HasPrefix(l.Text, "A keypair is created") {
			desc = l
		}
	}

	if desc == nil {
		t.Fatal("no-identity description label not found in the tab body")
	}

	if desc.Wrapping != fyne.TextWrapWord {
		t.Errorf("description wrapping = %v, want %v (word boundaries, not mid-word)", desc.Wrapping, fyne.TextWrapWord)
	}

	// The wrapping label's min width is a couple of paddings, not the
	// sentence length (~300px), so it cannot pin the tab past the phone width.
	if w := desc.MinSize().Width; w > 100 {
		t.Errorf("description MinSize width = %v, want <= 100 (wrapping must not pin the tab width)", w)
	}

	if ms := a.identityTab.MinSize(); ms.Width > 384 {
		t.Errorf("identity tab MinSize width = %v, want <= 384 (fits a phone)", ms.Width)
	}
}

// TestCompactContentFitsPhoneWidth is a regression test for the horizontal
// overflow on a portrait phone: AppTabs reports the maximum min size of ALL
// tab contents, and the driver renders content at its min width even when the
// window is narrower - so if any one tab's minimum is wider than the screen,
// the whole UI overflows and pans sideways. In the compact layout every tab
// and the window content must therefore stay within the narrowest common
// phone (320 logical px wide). The identity "Key ID" label row, the
// settings directory-button row and the server-card insets used to push the
// compact content to ~374px wide.
func TestCompactContentFitsPhoneWidth(t *testing.T) {
	a := newMinSizeApp(t) // 920x640, wide

	a.win.Resize(fyne.NewSize(360, 832)) // a phone in portrait

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	const phoneWidth = 320.0

	for name, obj := range map[string]fyne.CanvasObject{
		"window content":  a.win.Canvas().Content(),
		"servers tab":     a.serversTab,
		"my services tab": a.myServicesTab,
		"services tab":    a.servicesTab,
		"identity tab":    a.identityTab,
		"settings tab":    a.settingsTab,
		"log tab":         a.logTab,
	} {
		if w := obj.MinSize().Width; w > phoneWidth {
			t.Errorf("%s MinSize width = %v in the compact layout, want <= %v (fits a phone, no sideways panning)", name, w, phoneWidth)
		}
	}

	// Widening back must not break the wide layout's own minimums (the wide
	// rows get their text back and the wider card insets).
	a.win.Resize(fyne.NewSize(920, 640))

	if a.compact {
		t.Fatal("window did not switch back to the regular layout when widened")
	}
}

// TestServerRowFitsPhone is a regression test for the compact (phone)
// server card overflowing: a server name or the host:port line is one or
// more unbroken tokens, so squeezing them into the column between the icon
// and the action buttons broke them mid-word every few characters; and with
// the "● connected" state plus three buttons the combined minimums exceeded
// the card width, so the text ran off the card's right edge. The card now
// stacks (a header line of icon + buttons, then the name and address, each
// on its own full-width line) and the compact state is the bare dot, so the
// row's minimum must fit the narrowest phone card even when connected.
func TestServerRowFitsPhone(t *testing.T) {
	a := newMinSizeApp(t)

	a.mu.Lock()

	a.entries = []client.ServerEntry{{
		ID: "home-relay", Name: "home-relay", Host: "home-relay.example.com", Port: 8443,
	}}

	a.mu.Unlock()

	a.win.Resize(fyne.NewSize(360, 832))

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	row := newServerRow(a.rowCardInset(), a.rowActionsPad())

	a.applyServerRow(row, a.entries[0], 0, true, true, false)

	// The width the row gets at the narrowest phone (320px): the canvas
	// minus the tab padding (16) and the card side inset (12) on each side -
	// the row's own padding and the card inset are already inside
	// MinSize().Width.
	const rowAvailableWidth = 320 - 2*(16+12)

	if w := row.MinSize().Width; w > rowAvailableWidth {
		t.Errorf("connected row MinSize width = %v, want <= %v (fits the narrowest phone card)", w, rowAvailableWidth)
	}
}

// TestServerRowStacksNameAndAddrFullWidth is a regression test for the card
// layout the phone screen must produce: a header line (icon on the left,
// action buttons on the right), then the name and the host:port line each on
// their OWN full-width line. A name or an address is one or more unbroken
// tokens, so squeezing them into the column between the icon and the buttons
// wrapped them mid-word every few characters on a phone.
func TestServerRowStacksNameAndAddrFullWidth(t *testing.T) {
	a := newMinSizeApp(t)

	a.mu.Lock()

	a.entries = []client.ServerEntry{{
		ID: "home-relay", Name: "home-relay", Host: "home-relay.example.com", Port: 8443,
	}}

	a.mu.Unlock()

	a.win.Resize(fyne.NewSize(360, 832))

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	row := newServerRow(a.rowCardInset(), a.rowActionsPad())

	a.applyServerRow(row, a.entries[0], 0, true, true, false)

	// Lay the row out at the width the list gives it on a 360px phone: the
	// canvas minus the tab padding (16) and the card side inset (12) on each
	// side.
	w := float32(360) - 2*(16+12)

	row.Resize(fyne.NewSize(w, 200))

	row.Refresh()

	pad := theme.Padding()

	innerW := w - 4*pad - 2*row.inset

	// The name and the address span the card's full inner width.
	for label, l := range map[string]*widget.Label{"name": row.name, "address": row.sub} {
		if got := l.Size().Width; got < innerW-4 {
			t.Errorf("%s laid out at width %v, want the card's full inner width %v", label, got, innerW)
		}
	}

	// Both stack below the header line (icon + buttons), in order.
	headerBottom := row.icon.Position().Y + row.icon.Size().Height

	if got := row.name.Position().Y; got < headerBottom {
		t.Errorf("name line at Y=%v is not below the header line (bottom Y=%v)", got, headerBottom)
	}

	if got := row.sub.Position().Y; got < row.name.Position().Y+row.name.Size().Height {
		t.Errorf("address line at Y=%v is not below the name line (bottom Y=%v)",
			got, row.name.Position().Y+row.name.Size().Height)
	}
}

// TestServicesHeaderOneLinePerPeer is a regression test for the compact peer
// header in the Services tab: each member gets ONE line - the online/offline
// status dot plus the name and role. The old stacked header carried a
// "local: IP" line that repeated the address already shown on every service
// row below it, so the dot and the name must share a line and no "local:"
// label may exist.
func TestServicesHeaderOneLinePerPeer(t *testing.T) {
	a := newMinSizeApp(t)

	a.win.Resize(fyne.NewSize(360, 832))

	a.mu.Lock()

	a.cl = client.New(client.Options{Identity: &client.Identity{Name: "me"}})
	a.topo = protocol.Topology{Peers: []protocol.Peer{{
		ID: "oneverylongunbrokenpeernametest", LocalIP: "127.0.42.1",
		IsServer: true, Online: true,
	}}}

	a.mu.Unlock()

	a.rebuildServicesTab()

	var name *widget.Label

	var dot *widget.Icon

	var sawLocal bool

	var walk func(fyne.CanvasObject)

	walk = func(o fyne.CanvasObject) {
		switch c := o.(type) {
		case *widget.Label:
			if strings.HasPrefix(c.Text, "oneverylong") {
				name = c
			}

			if strings.HasPrefix(c.Text, "local:") {
				sawLocal = true
			}
		case *widget.Icon:
			// The dot's resource is a ThemedResource, whose Name() carries a
			// color-name prefix - match the wrapped name's suffix.
			if n := c.Resource.Name(); strings.HasSuffix(n, "peer-online.svg") || strings.HasSuffix(n, "peer-offline.svg") {
				dot = c
			}
		case *fyne.Container:
			for _, ch := range c.Objects {
				walk(ch)
			}
		}
	}

	for _, o := range a.servicesBody.Objects {
		walk(o)
	}

	if name == nil {
		t.Fatal("peer header label not found in the services tab body")
	}

	if dot == nil {
		t.Fatal("peer status dot not found in the services tab body")
	}

	if sawLocal {
		t.Error("a redundant \"local:\" line is still rendered in the services tab")
	}

	// Same line: the name (which may wrap to a second line) must vertically
	// overlap the dot, and sit to its right - not below it (the old stacked
	// header).
	nPos, nSize := name.Position(), name.Size()
	dPos, dSize := dot.Position(), dot.Size()

	if nPos.Y >= dPos.Y+dSize.Height || dPos.Y >= nPos.Y+nSize.Height {
		t.Errorf("status dot (Y=%v H=%v) is not on the name line (Y=%v H=%v), want one line per peer",
			dPos.Y, dSize.Height, nPos.Y, nSize.Height)
	}

	if nPos.X < dPos.X+dSize.Width-1 {
		t.Errorf("name line (X=%v) is not to the right of the status dot (X=%v W=%v)",
			nPos.X, dPos.X, dSize.Width)
	}
}

// TestTabBarIconOnlyInCompact is a regression test for the tab bar on a
// phone: with five tabs ("Servers", "My services", "Services", "Identity",
// "Settings") the labeled tab bar no longer fits the narrow width, so in the
// compact layout the tab items drop their visible label (icon-only) while the
// wide layout keeps the real names. The compact label is a zero-width space
// (tabLabelSpacer), NOT the empty string: Fyne's mobile tab button only
// reserves room for the label when it is non-empty, and an empty label makes
// the bar shorter than its icon, so the icon overflows onto the divider.
func TestTabBarIconOnlyInCompact(t *testing.T) {
	a := newMinSizeApp(t)

	if a.tabItems[0].Text != "Servers" || a.tabItems[1].Text != "My services" {
		t.Fatalf("wide tab labels = %q, %q; want %q, %q",
			a.tabItems[0].Text, a.tabItems[1].Text, "Servers", "My services")
	}

	a.win.Resize(fyne.NewSize(390, 844))

	for i, item := range a.tabItems {
		if item.Text != tabLabelSpacer {
			t.Errorf("compact tab %d label = %q, want the zero-width spacer %q (icon-only but reserving label height)", i, item.Text, tabLabelSpacer)
		}
	}

	a.win.Resize(fyne.NewSize(920, 640))

	for i, item := range a.tabItems {
		if item.Text != a.tabNames[i] {
			t.Errorf("wide tab %d label = %q, want %q", i, item.Text, a.tabNames[i])
		}
	}
}

// TestMyServiceRowNameNotSquashed is a regression test for the "my services"
// row: the service name used to sit in the border's left slot, which Fyne
// sizes at the label's MinSize - a few pixels for a wrapping label - so the
// name wrapped down a 16px column instead of spanning the row. The name is
// now the expanding center content and must lay out at the row's width.
func TestMyServiceRowNameNotSquashed(t *testing.T) {
	a := newMinSizeApp(t)

	a.win.Resize(fyne.NewSize(384, 823))

	a.mu.Lock()

	a.mySvcs = []protocol.Service{{
		Name:  "http-test",
		Ports: []protocol.ServicePort{{Port: 7261, Protocol: "tcp"}},
	}}

	a.mu.Unlock()

	a.buildMyServicesList()

	a.appTabs.SelectTabIndex(1) // the "My services" tab
	a.win.Canvas().Refresh(a.appTabs)

	var name *widget.Label

	var walk func(fyne.CanvasObject)

	walk = func(o fyne.CanvasObject) {
		if name != nil {
			return
		}

		switch c := o.(type) {
		case *widget.Label:
			if c.Text == "http-test" {
				name = c
			}
		case *fyne.Container:
			for _, ch := range c.Objects {
				walk(ch)
			}
		case *scrollInput:
			walk(c.entry)
		}
	}

	for _, o := range a.myServicesBody.Objects {
		walk(o)
	}

	if name == nil {
		t.Fatal("service name label not found in the my-services row")
	}

	if w := name.Size().Width; w < 100 {
		t.Errorf("service name laid out at width %v, want the row's width (a squashed label is < 50px)", w)
	}
}

// TestRootContentRenders is a regression test for the window's root content
// being wrapped in a type the canvas tree walker cannot descend into (only
// *fyne.Container and fyne.Widget nodes are walked). If the wrapper is not a
// walker-visible type, the painter visits it as an empty leaf and the whole
// UI behind it never renders - the window shows only the theme background.
// The canvas capture (which walks the same tree the driver does) must
// therefore contain the rendered widgets and gradient field, not one flat
// background color.
func TestRootContentRenders(t *testing.T) {
	a := newMinSizeApp(t) // builds the UI and shows the window at 920x640

	img := a.win.Canvas().Capture()

	if img == nil {
		t.Fatal("canvas capture returned nil")
	}

	seen := map[color.NRGBA]struct{}{}

	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			seen[img.At(x, y).(color.NRGBA)] = struct{}{}
		}
	}

	// A rendered UI (gradient field + text + icons) has many colors; a blank
	// window is a single uniform background color.
	if n := len(seen); n < 64 {
		t.Fatalf("capture has only %d distinct colors, want a rendered UI - the root content is probably not walker-visible", n)
	}
}
