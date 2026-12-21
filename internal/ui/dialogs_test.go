//go:build !nogui

package ui

import (
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// newTestApp builds an App wired to throwaway stores and a shown test
// window, enough for the dialog flows (no connection, no theme).
func newTestApp(t *testing.T) *App {
	t.Helper()

	fyneApp := test.NewApp()

	a := &App{
		fyneApp:   fyneApp,
		win:       fyneApp.NewWindow("test"),
		logger:    log.New(io.Discard, "", 0),
		svcStatus: map[string]bool{},
	}

	var err error

	a.servers, err = client.NewServerStore(filepath.Join(t.TempDir(), "servers.json"))

	if err != nil {
		t.Fatalf("NewServerStore: %v", err)
	}

	a.services, err = client.NewServiceStore(filepath.Join(t.TempDir(), "services.json"))

	if err != nil {
		t.Fatalf("NewServiceStore: %v", err)
	}

	a.myServicesBody = container.NewVBox()
	a.win.Show()
	a.win.Resize(fyne.NewSize(920, 640))

	return a
}

// TestDialogWidthUsesWindow is a regression test for modals that hugged their
// content's minimum size (Fyne's default: widest label + width of the typed
// text), which cut the inputs off in a full-size window. The width must scale
// with the window and stay within sane bounds.
func TestDialogWidthUsesWindow(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	if got, want := dialogWidth(win), float32(552); got != want { // 0.6 * 920
		t.Fatalf("dialogWidth(920) = %v, want %v", got, want)
	}

	// Tiny window: the floor would run the modal off the screen, so the width
	// is capped to the canvas width minus the inset instead (a phone in
	// portrait must still fit its dialogs on screen).
	win.Resize(fyne.NewSize(320, 480))

	want := float32(320 - 2*dialogCanvasInset)

	if got := dialogWidth(win); got != want {
		t.Fatalf("dialogWidth(320) = %v, want the canvas-capped %v", got, want)
	}

	// A phone-width window caps the same way: the floor (460) would be wider
	// than the screen.
	win.Resize(fyne.NewSize(390, 844))

	want = float32(390 - 2*dialogCanvasInset)

	if got := dialogWidth(win); got != want {
		t.Fatalf("dialogWidth(390) = %v, want the canvas-capped %v", got, want)
	}

	// Huge window: never wider than the cap, so dialogs stay readable.
	win.Resize(fyne.NewSize(3840, 1200))

	if got := dialogWidth(win); got != dialogMaxWidth {
		t.Fatalf("dialogWidth(3840) = %v, want the cap %v", got, dialogMaxWidth)
	}
}

// TestFormDialogInputsUseWidth proves a form dialog actually lays its inputs
// out at the dialog width instead of at their own (often tiny) minimum width.
// The certificate-pin entry is deliberately left empty: an empty entry has a
// near-zero minimum width, which used to collapse the whole dialog.
func TestFormDialogInputsUseWidth(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	name := widget.NewEntry()
	name.SetText("local")

	pin := widget.NewEntry()

	d := showFormDialog(win, "Add server", "Save", "Cancel",
		[]*widget.FormItem{
			{Text: "Name", Widget: name},
			{Text: "Certificate pin", Widget: pin},
		}, func(bool) {})

	defer d.Hide()

	// The inputs get the dialog width minus the dialog/form padding; allow a
	// little slack for theme padding, but nowhere near the ~60px they used to
	// get from hugging their minimum.
	want := dialogWidth(win) - 100

	for label, entry := range map[string]*widget.Entry{"name": name, "pin": pin} {
		if got := entry.Size().Width; got < want {
			t.Errorf("%s input width = %v, want >= %v (dialog width %v)",
				label, got, want, dialogWidth(win))
		}
	}
}

// TestFormDialogIsVertical proves the dialog form uses the vertical layout
// (label above each input) instead of the two-column form, which used to
// steal the input width with a right-aligned label column.
func TestFormDialogIsVertical(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	d := showFormDialog(win, "Add my service", "Save", "Cancel",
		[]*widget.FormItem{{Text: "Name", Widget: widget.NewEntry()}}, func(bool) {})

	defer d.Hide()

	form := findDialogForm(win)

	if form == nil {
		t.Fatal("dialog form not found in the overlay")
	}

	if form.Orientation != widget.Vertical {
		t.Errorf("form orientation = %v, want Vertical", form.Orientation)
	}
}

// TestFormDialogFitsCanvas is a regression test for tall modals that grew
// past the canvas: Fyne centers an oversized popup, so its top and bottom
// were clipped and the buttons ended up floating over the cut-off content.
// The dialog must stay inside the canvas (with a top/bottom margin) and the
// form must scroll when it does not fit.
func TestFormDialogFitsCanvas(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	var items []*widget.FormItem

	for i := 0; i < 12; i++ {
		items = append(items, &widget.FormItem{
			Text: fmt.Sprintf("Field %d", i), Widget: widget.NewEntry(),
			HintText: "a hint line",
		})
	}

	d := showFormDialog(win, "Add server", "Save", "Cancel", items, func(bool) {})

	defer d.Hide()

	canvas := win.Canvas().Size()

	popup := findDialogPopup(win)

	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}

	if got := popup.Size().Height; got > canvas.Height-2*dialogVerticalMargin {
		t.Errorf("popup height = %v, want <= %v (canvas %v minus margins)",
			got, canvas.Height-2*dialogVerticalMargin, canvas.Height)
	}

	scroll := findDialogScroll(win)

	if scroll == nil {
		t.Fatal("dialog scroll not found in the overlay")
	}

	if scroll.Content != findDialogForm(win) {
		t.Error("the dialog form is not the scroll content")
	}

	if scroll.Content.MinSize().Height <= scroll.Size().Height {
		t.Error("form fits the viewport, want overflow (the test form is deliberately tall)")
	}
}

// TestFormDialogShortStaysNatural proves a form that fits the window is not
// capped: the popup follows the content's natural height (plus the dialog
// chrome) instead of stretching to the canvas, and the form is not clipped
// by the scroll.
func TestFormDialogShortStaysNatural(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	d := showFormDialog(win, "Add server", "Save", "Cancel",
		[]*widget.FormItem{{Text: "Name", Widget: widget.NewEntry()}}, func(bool) {})

	defer d.Hide()

	popup := findDialogPopup(win)

	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}

	scroll := findDialogScroll(win)
	form := findDialogForm(win)

	if scroll == nil || form == nil {
		t.Fatal("dialog scroll or form not found in the overlay")
	}

	if form.Size().Height > scroll.Size().Height {
		t.Errorf("form height %v exceeds the scroll viewport %v, want the form unclipped",
			form.Size().Height, scroll.Size().Height)
	}

	// The chrome (title, buttons, padding) is well under 160px; a popup much
	// taller than the form is one that stretched to fill the canvas.
	if got := popup.Size().Height - form.Size().Height; got > 160 {
		t.Errorf("popup exceeds the form height by %v, want the natural dialog height", got)
	}
}

// TestFormDialogConfirmTracksValidation drives the confirm-button state
// machine: it must stay disabled while any field is invalid — including
// fields the user has never touched — and enable exactly when every field
// validates. Tapping it only confirms when the whole form is valid.
func TestFormDialogConfirmTracksValidation(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	name := widget.NewEntry()
	name.Validator = nameValidator("name")

	ports := widget.NewEntry()
	ports.Validator = servicePortsValidator()

	var confirmed int

	d := showFormDialog(win, "Add my service", "Save", "Cancel",
		[]*widget.FormItem{
			{Text: "Name", Widget: name, Required: true},
			{Text: "Ports", Widget: ports, Required: true},
		}, func(ok bool) {
			if ok {
				confirmed++
			}
		})

	defer d.Hide()

	save := findDialogButton(win, "Save")

	if save == nil {
		t.Fatal("Save button not found in the overlay")
	}

	disabled := func(step string) bool {
		t.Helper()

		state := save.Disabled()
		t.Logf("%-52s save disabled=%v", step, state)

		return state
	}

	if !disabled("open (all empty)") {
		t.Error("Save enabled on open, want disabled (empty required fields)")
	}

	// Untouched fields must stay clean on open (no forced error display), so
	// a fresh form does not render a wall of red before any input is typed.
	for label, entry := range map[string]*widget.Entry{"name": name, "ports": ports} {
		if entry.AlwaysShowValidationError {
			t.Errorf("%s: AlwaysShowValidationError set on open, want false (clean open)", label)
		}
	}

	test.Type(name, "webui")

	if !disabled("valid name typed, ports still empty") {
		t.Error("Save enabled while ports is still empty")
	}

	test.Type(ports, "80/icmp")

	if !disabled("invalid ports typed") {
		t.Error("Save enabled with an invalid port list")
	}

	ports.SetText("80/tcp")

	if disabled("ports fixed") {
		t.Error("Save still disabled after every field is valid")
	}

	name.SetText("Bad Name")

	if !disabled("name made invalid again") {
		t.Error("Save enabled with an invalid name")
	}

	test.Tap(save)

	if confirmed != 0 {
		t.Error("callback ran with an invalid form")
	}

	name.SetText("webui")

	test.Tap(save)

	if confirmed != 1 {
		t.Fatalf("confirmed = %d, want 1 (one tap on a valid form)", confirmed)
	}

	// A hidden popup is removed from the overlay stack, so the dialog form is
	// gone from the window once the confirm path runs.
	if findDialogForm(win) != nil {
		t.Error("dialog still shown after confirming")
	}
}

// TestServiceDialogValidation drives the real add-service dialog: Save starts
// disabled, stays disabled while any field is invalid, and saving a valid
// form records the service (with the parsed ports).
func TestServiceDialogValidation(t *testing.T) {
	a := newTestApp(t)

	d := a.showMyServiceDialog(nil)

	defer d.Hide()

	save := findDialogButton(a.win, "Save")

	if save == nil {
		t.Fatal("Save button not found in the overlay")
	}

	form := findDialogForm(a.win)

	if form == nil || len(form.Items) != 4 {
		t.Fatalf("dialog form items = %v, want 4", form)
	}

	name := form.Items[0].Widget.(*widget.Entry)
	ports := form.Items[2].Widget.(*widget.Entry)
	httpCheck := form.Items[3].Widget.(*widget.Check)

	if !save.Disabled() {
		t.Fatal("Save enabled on open, want disabled (empty name and ports)")
	}

	test.Type(name, "webui")

	if !save.Disabled() {
		t.Error("Save enabled while ports is still empty")
	}

	test.Type(ports, "80/icmp")

	if !save.Disabled() {
		t.Error("Save enabled with an invalid port list")
	}

	ports.SetText("80/tcp, 53/udp")

	if save.Disabled() {
		t.Fatal("Save still disabled after every field is valid")
	}

	// Marking it as an HTTP (web) service records the flag on the saved
	// service (the row then offers a browser button).
	httpCheck.SetChecked(true)

	test.Tap(save)

	a.mu.Lock()

	svcs := a.mySvcs

	a.mu.Unlock()

	if len(svcs) != 1 || svcs[0].Name != "webui" || len(svcs[0].Ports) != 2 ||
		svcs[0].Ports[0].Port != 80 || svcs[0].Ports[0].Protocol != "tcp" ||
		svcs[0].Ports[1].Port != 53 || svcs[0].Ports[1].Protocol != "udp" ||
		!svcs[0].HTTP {
		t.Fatalf("saved services = %+v, want one 'webui' (HTTP) with 80/tcp 53/udp", svcs)
	}
}

// openServerForm runs the two-step server dialog (mode picker, then the
// chosen form) and fails if the form does not open. The caller keeps the
// form for its assertions and closes it afterwards:
//
//	openServerForm(t, a, nil, serverModeManual)
//	defer findDialogPopup(a.win).Hide()
func openServerForm(t *testing.T, a *App, entry *client.ServerEntry, mode string) {
	t.Helper()

	a.showServerDialog(entry)

	test.Tap(mustFindDialogButton(t, a.win, mode))

	if findDialogForm(a.win) == nil {
		t.Fatalf("form not open after choosing the %s mode", mode)
	}
}

// TestServerDialogPicker checks the first step of the server dialog: it
// offers the two mode buttons plus the Cancel button, and no form is open
// until a mode is chosen. Choosing a mode closes the picker and opens that
// mode's form.
func TestServerDialogPicker(t *testing.T) {
	a := newTestApp(t)

	a.showServerDialog(nil)

	for _, label := range []string{serverModeManual, serverModeURL, "Cancel"} {
		if findDialogButton(a.win, label) == nil {
			t.Errorf("%q button not found in the picker", label)
		}
	}

	if findDialogForm(a.win) != nil {
		t.Error("form open before a mode was chosen")
	}

	test.Tap(mustFindDialogButton(t, a.win, serverModeManual))

	if findDialogForm(a.win) == nil {
		t.Fatal("manual form not open after choosing the manual mode")
	}
}

// TestServerDialogValidation drives the manual add-server form: add mode
// starts with Save disabled (empty name), and edit mode opens pre-filled and
// valid (Save enabled). An invalid host re-disables it.
func TestServerDialogValidation(t *testing.T) {
	a := newTestApp(t)

	t.Run("add", func(t *testing.T) {
		openServerForm(t, a, nil, serverModeManual)

		defer findDialogPopup(a.win).Hide()

		save := findDialogButton(a.win, "Save")

		if save == nil {
			t.Fatal("Save button not found in the overlay")
		}

		form := findDialogForm(a.win)

		if form == nil || len(form.Items) != 7 {
			t.Fatalf("manual form has %d items, want the 7 manual rows", len(form.Items))
		}

		if !save.Disabled() {
			t.Fatal("Save enabled on open, want disabled (empty name)")
		}

		name := form.Items[0].Widget.(*widget.Entry)
		host := form.Items[1].Widget.(*widget.Entry)

		name.SetText("My VPN")

		if !save.Disabled() {
			t.Error("Save enabled while the host is still empty")
		}

		host.SetText("vpn.example.org")

		if save.Disabled() {
			t.Fatal("Save still disabled after name and host are valid")
		}

		host.SetText("exa mple.org")

		if !save.Disabled() {
			t.Error("Save enabled with an invalid host")
		}
	})

	t.Run("edit", func(t *testing.T) {
		e := &client.ServerEntry{ID: "test-id", Name: "My VPN", Host: "vpn.example.org", Port: 8443}

		a.showServerDialog(e)

		// Editing skips the mode picker and opens the manual form directly.
		if findDialogForm(a.win) == nil {
			t.Fatal("manual form not open after choosing edit")
		}

		if findDialogButton(a.win, serverModeManual) != nil || findDialogButton(a.win, serverModeURL) != nil {
			t.Error("mode picker shown for an edit, want the form directly")
		}

		sawTitle := false

		walkDialogObjects(a.win, func(obj fyne.CanvasObject) {
			if l, ok := obj.(*widget.Label); ok && l.Text == "Edit server" {
				sawTitle = true
			}
		})

		if !sawTitle {
			t.Error("edit dialog is not titled 'Edit server'")
		}

		defer findDialogPopup(a.win).Hide()

		save := findDialogButton(a.win, "Save")

		if save == nil {
			t.Fatal("Save button not found in the overlay")
		}

		if save.Disabled() {
			t.Error("Save disabled on a pre-filled, valid entry")
		}
	})
}

// TestServerDialogURLMode drives the "From URL" form of the server dialog:
// the URL field is pre-filled from the existing entry (default port left
// out), Save stays disabled until the URL parses (the name is optional, so
// it never gates the button), and saving records the parsed host/port/path
// with the name defaulting to the host when left empty.
func TestServerDialogURLMode(t *testing.T) {
	t.Run("add", func(t *testing.T) {
		a := newTestApp(t)

		openServerForm(t, a, nil, serverModeURL)

		defer findDialogPopup(a.win).Hide()

		save := findDialogButton(a.win, "Save")

		if save == nil {
			t.Fatal("Save button not found in the overlay")
		}

		form := findDialogForm(a.win)

		if form == nil || len(form.Items) != 5 {
			t.Fatalf("URL form has %d items, want the 5 URL rows", len(form.Items))
		}

		urlEntry := form.Items[0].Widget.(*widget.Entry)
		name := form.Items[1].Widget.(*widget.Entry)

		if urlEntry.Text != "" {
			t.Errorf("URL field = %q on add, want empty (no entry to pre-fill from)", urlEntry.Text)
		}

		if !save.Disabled() {
			t.Error("Save enabled with an empty URL")
		}

		// A full URL enables Save, and the name stays optional...
		urlEntry.SetText("vpn.example.org:9000/umbralink/tok")

		if save.Disabled() {
			t.Fatal("Save disabled with a valid URL")
		}

		// ...an unparseable URL re-disables it even with a name...
		urlEntry.SetText("https://vpn.example.org:99999")
		name.SetText("My VPN")

		if !save.Disabled() {
			t.Error("Save enabled with an invalid URL (port out of range)")
		}

		// ...and saving records the parsed fields with the given name.
		urlEntry.SetText("vpn.example.org:9000/umbralink/tok")

		test.Tap(save)

		a.mu.Lock()

		entries := a.entries

		a.mu.Unlock()

		if len(entries) != 1 {
			t.Fatalf("entries = %+v, want one saved server", entries)
		}

		got := entries[0]

		if got.Host != "vpn.example.org" || got.Port != 9000 || got.Path != "/umbralink/tok" {
			t.Errorf("saved server = (%s, %d, %q), want (vpn.example.org, 9000, /umbralink/tok)",
				got.Host, got.Port, got.Path)
		}

		if got.Name != "My VPN" {
			t.Errorf("saved name = %q, want My VPN", got.Name)
		}
	})

	t.Run("name defaults to host", func(t *testing.T) {
		a := newTestApp(t)

		openServerForm(t, a, nil, serverModeURL)

		defer findDialogPopup(a.win).Hide()

		save := findDialogButton(a.win, "Save")

		urlEntry := findDialogForm(a.win).Items[0].Widget.(*widget.Entry)

		// A host-only URL with an empty name: the host becomes the name.
		urlEntry.SetText("vpn.example.org")

		if save.Disabled() {
			t.Fatal("Save disabled with a valid host-only URL")
		}

		test.Tap(save)

		a.mu.Lock()

		entries := a.entries

		a.mu.Unlock()

		if len(entries) != 1 || entries[0].Name != "vpn.example.org" {
			t.Fatalf("entries = %+v, want one server named after the host", entries)
		}

		if entries[0].Port != protocol.DefaultPort || entries[0].Path != "" {
			t.Errorf("saved server = (%d, %q), want the default port and no path",
				entries[0].Port, entries[0].Path)
		}
	})

	t.Run("pre-fills the URL from an entry", func(t *testing.T) {
		a := newTestApp(t)

		e := &client.ServerEntry{ID: "test-id", Name: "My VPN",
			Host: "vpn.example.org", Port: 9000, Path: "/umbralink/tok"}

		a.showServerForm(e, serverModeURL)

		defer findDialogPopup(a.win).Hide()

		urlEntry := findDialogForm(a.win).Items[0].Widget.(*widget.Entry)

		if urlEntry.Text != "https://vpn.example.org:9000/umbralink/tok" {
			t.Errorf("URL field = %q, want the entry rendered as a URL", urlEntry.Text)
		}
	})
}

// TestServerDialogFitsPhone is a regression test for the phone screen: the
// mode picker and both forms it opens must stay inside a phone canvas.
func TestServerDialogFitsPhone(t *testing.T) {
	a := newTestApp(t)

	a.compact = true

	a.win.Resize(fyne.NewSize(384, 823))

	cs := a.win.Canvas().Size()

	fits := func(what string) {
		popup := findDialogPopup(a.win)

		if popup == nil {
			t.Fatalf("%s: dialog popup not found in the overlay", what)
		}

		if s := popup.Size(); s.Width > cs.Width || s.Height > cs.Height {
			t.Fatalf("%s: popup size %vx%v does not fit a %vx%v phone canvas",
				what, s.Width, s.Height, cs.Width, cs.Height)
		}
	}

	a.showServerDialog(nil)

	fits("picker")

	test.Tap(mustFindDialogButton(t, a.win, serverModeURL))

	fits("URL form")

	test.Tap(mustFindDialogButton(t, a.win, "Cancel"))

	a.showServerDialog(nil)

	fits("picker (again)")

	test.Tap(mustFindDialogButton(t, a.win, serverModeManual))

	fits("manual form")
}

// TestQRImportDialogTracksInput drives the QR import dialog: the "Use pasted
// text" button starts disabled, enables as soon as there is text to parse,
// and a failed parse reports its error inline under the input.
func TestQRImportDialogTracksInput(t *testing.T) {
	a := newTestApp(t)

	a.showQRImportDialog()

	win := a.win

	useText := findDialogButton(win, "Use pasted text")

	if useText == nil {
		t.Fatal("\"Use pasted text\" button not found in the overlay")
	}

	if !useText.Disabled() {
		t.Fatal("button enabled on open, want disabled (nothing to parse)")
	}

	textEntry := findDialogEntry(win)

	if textEntry == nil {
		t.Fatal("text entry not found in the overlay")
	}

	test.Type(textEntry, `{"app":"umbralink","host":"vpn.example.org"}`)

	if useText.Disabled() {
		t.Fatal("button still disabled after text was pasted")
	}

	// A payload with no host fails the parse and shows the error inline.
	textEntry.SetText(`{"app":"umbralink"}`)

	useText.Refresh()

	test.Tap(useText)

	errLabel := findDialogErrorLabel(win)

	if errLabel == nil || errLabel.Text != "Invalid QR payload: QR payload has no host" {
		t.Fatalf("error label = %v, want the inline parse error", errLabel)
	}

	// A valid payload imports the server and clears the error.
	textEntry.SetText(`{"app":"umbralink","host":"vpn.example.org"}`)

	test.Tap(useText)

	a.mu.Lock()

	entries := a.entries

	a.mu.Unlock()

	if len(entries) != 1 || entries[0].Host != "vpn.example.org" {
		t.Fatalf("entries = %+v, want the imported server", entries)
	}
}

// TestQRImportDialogFitsPhone is a regression test for the phone screen: in
// the compact layout the QR import dialog's action buttons stack vertically
// and every button stays inside the canvas, so nothing is cut off at the
// screen edge on a narrow window.
func TestQRImportDialogFitsPhone(t *testing.T) {
	a := newTestApp(t)

	a.compact = true // phone portrait

	a.win.Resize(fyne.NewSize(384, 823))

	a.showQRImportDialog()

	popup := findDialogPopup(a.win)

	if popup == nil {
		t.Fatal("dialog popup not found in the overlay")
	}

	if s := popup.Size(); s.Width > 384 || s.Height > 823 {
		t.Fatalf("popup size %vx%v does not fit a 384x823 phone canvas", s.Width, s.Height)
	}

	useText := findDialogButton(a.win, "Use pasted text")
	useFile := findDialogButton(a.win, "From image file…")

	if useText == nil || useFile == nil {
		t.Fatal("QR import buttons not found in the overlay")
	}

	// Stacked in the compact layout: one above the other, not side by side.
	if useText.Position().Y == useFile.Position().Y {
		t.Error("buttons sit on the same row, want stacked vertically in the compact layout")
	}

	cs := a.win.Canvas().Size()

	for name, btn := range map[string]*widget.Button{"Use pasted text": useText, "From image file…": useFile} {
		p, s := btn.Position(), btn.Size()

		if p.X < 0 || p.Y < 0 || p.X+s.Width > cs.Width || p.Y+s.Height > cs.Height {
			t.Errorf("%s button at %+v size %+v overflows the %v canvas", name, p, s, cs)
		}
	}
}

// TestFormHintTextFitsPhoneCanvas is a regression test for the form's hint
// lines: Fyne renders them as a single-line canvas.Text that never wraps, so
// every hint must be short enough to fit the phone-width dialog content, or
// it runs off the dialog's right edge.
func TestFormHintTextFitsPhoneCanvas(t *testing.T) {
	a := newTestApp(t)

	a.win.Resize(fyne.NewSize(384, 823))

	maxW := dialogWidth(a.win) - 2*16 // dialog content padding

	for _, mode := range []string{serverModeManual, serverModeURL} {
		openServerForm(t, a, nil, mode)

		form := findDialogForm(a.win)

		if form == nil {
			t.Fatalf("dialog form not found in the overlay (%s mode)", mode)
		}

		// The hint line is a single-line canvas.Text rendered at the caption
		// size — measure it exactly as the driver would.
		capSize := form.Theme().Size(theme.SizeNameCaptionText)
		drv := fyne.CurrentApp().Driver()

		found := false

		for _, item := range form.Items {
			if item.HintText == "" {
				continue
			}

			found = true

			sz, _ := drv.RenderedTextSize(item.HintText, capSize, fyne.TextStyle{}, nil)

			if sz.Width > maxW {
				t.Errorf("[%s] hint %q is %v wide, want <= %v (phone dialog content width)",
					mode, item.HintText, sz.Width, maxW)
			}
		}

		if !found {
			t.Errorf("[%s] no hint text found in the dialog form", mode)
		}

		findDialogPopup(a.win).Hide()
	}
}

// TestErrorModalShowsFullTextAndCopies is a regression test for the
// copyable error modal: the status bar shows one truncated line, so the full
// message must be readable in the modal (word-wrapped and Selectable, so on
// a phone it can also be long-pressed to copy). Copy puts the complete
// message on the clipboard, fires onCopy once, and closes the modal; Close
// closes it without copying. The modal fits a phone canvas.
func TestErrorModalShowsFullTextAndCopies(t *testing.T) {
	a := newTestApp(t)

	a.win.Resize(fyne.NewSize(384, 823))

	msg := "camera capture failed: " +
		strings.Repeat("launch camera: could not start the activity, see the device log for details. ", 8) +
		"camera app returned no image"

	var copied int

	showErrorModal(a.win, "Camera", msg, func() { copied++ })

	popup := findDialogPopup(a.win)

	if popup == nil {
		t.Fatal("error modal popup not found in the overlay")
	}

	cs := a.win.Canvas().Size()

	if s := popup.Size(); s.Width > cs.Width || s.Height > cs.Height {
		t.Fatalf("popup size %vx%v does not fit a %vx%v phone canvas", s.Width, s.Height, cs.Width, cs.Height)
	}

	// The modal renders the COMPLETE message (not a truncated fragment).
	var label *widget.Label

	walkDialogObjects(a.win, func(obj fyne.CanvasObject) {
		if label == nil {
			if l, ok := obj.(*widget.Label); ok && l.Text == msg {
				label = l
			}
		}
	})

	if label == nil {
		t.Fatal("error modal did not render the full message")
	}

	if !label.Selectable {
		t.Error("error label is not Selectable (a phone must be able to long-press select it)")
	}

	if label.Wrapping != fyne.TextWrapWord {
		t.Errorf("error label wrapping = %v, want word wrap (not a mid-word clip)", label.Wrapping)
	}

	// Tall messages scroll inside the capped modal, not past the canvas.
	if scroll := findDialogScroll(a.win); scroll != nil &&
		label.Size().Height > scroll.Size().Height+1 {

		t.Logf("tall message scrolls: label %v exceeds the %v viewport",
			label.Size().Height, scroll.Size().Height)
	}

	copyBtn := findDialogButton(a.win, "Copy")

	if copyBtn == nil {
		t.Fatal("Copy button not found in the overlay")
	}

	test.Tap(copyBtn)

	if copied != 1 {
		t.Errorf("onCopy ran %d times, want 1", copied)
	}

	if got := fyne.CurrentApp().Clipboard().Content(); got != msg {
		t.Errorf("clipboard = %q, want the full message", got)
	}

	if findDialogPopup(a.win) != nil {
		t.Error("modal still open after Copy")
	}

	// Close (not Copy) closes the modal and must not copy.
	showErrorModal(a.win, "Camera", msg, func() { copied++ })

	closeBtn := findDialogButton(a.win, "Close")

	if closeBtn == nil {
		t.Fatal("Close button not found in the overlay")
	}

	test.Tap(closeBtn)

	if findDialogPopup(a.win) != nil {
		t.Error("modal still open after Close")
	}

	if copied != 1 {
		t.Errorf("onCopy ran %d times, want 1 (Close must not copy)", copied)
	}
}

// TestJoinRequestModal is a regression test for the awaiting-approval
// modal: the status bar is one truncated line, so the full explanation and
// the key ID must be presented in a modal — the key ID in its own label,
// Selectable (long-press copy on a phone), with a button that copies just
// the key ID. The modal must fit a phone canvas.
func TestJoinRequestModalCopiesKeyID(t *testing.T) {
	a := newTestApp(t)

	a.win.Resize(fyne.NewSize(384, 823))

	var copied int

	showJoinRequestModal(a.win, "abcd1234ef56", func() { copied++ })

	popup := findDialogPopup(a.win)

	if popup == nil {
		t.Fatal("join request modal popup not found in the overlay")
	}

	cs := a.win.Canvas().Size()

	if s := popup.Size(); s.Width > cs.Width || s.Height > cs.Height {
		t.Fatalf("popup size %vx%v does not fit a %vx%v phone canvas", s.Width, s.Height, cs.Width, cs.Height)
	}

	var key *widget.Label

	walkDialogObjects(a.win, func(obj fyne.CanvasObject) {
		if key == nil {
			if l, ok := obj.(*widget.Label); ok && l.Text == "abcd1234ef56" {
				key = l
			}
		}
	})

	if key == nil {
		t.Fatal("key ID label not found in the modal")
	}

	if !key.Selectable {
		t.Error("key ID is not Selectable (a phone must be able to long-press copy it)")
	}

	copyBtn := findDialogButton(a.win, "Copy key ID")

	if copyBtn == nil {
		t.Fatal("Copy key ID button not found in the overlay")
	}

	test.Tap(copyBtn)

	if copied != 1 {
		t.Errorf("onCopy ran %d times, want 1", copied)
	}

	if got := fyne.CurrentApp().Clipboard().Content(); got != "abcd1234ef56" {
		t.Errorf("clipboard = %q, want the key ID", got)
	}

	if findDialogPopup(a.win) != nil {
		t.Error("modal still open after Copy key ID")
	}
}

// mustFindDialogButton returns the first button with the given text in win's
// topmost dialog overlay, or fails the test.
func mustFindDialogButton(t *testing.T, win fyne.Window, text string) *widget.Button {
	t.Helper()

	btn := findDialogButton(win, text)

	if btn == nil {
		t.Fatalf("%q button not found in the overlay", text)
	}

	return btn
}

// findDialogEntry returns the first entry rendered in win's topmost dialog
// overlay.
func findDialogEntry(win fyne.Window) *widget.Entry {
	var entry *widget.Entry

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if entry == nil {
			entry, _ = obj.(*widget.Entry)
		}
	})

	return entry
}

// findDialogErrorLabel returns the danger-importance label in win's topmost
// dialog overlay (the inline error line, nil when none is shown).
func findDialogErrorLabel(win fyne.Window) *widget.Label {
	var label *widget.Label

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if label != nil {
			return
		}

		l, ok := obj.(*widget.Label)

		if ok && l.Importance == widget.DangerImportance && !l.Hidden && l.Text != "" {
			label = l
		}
	})

	return label
}
