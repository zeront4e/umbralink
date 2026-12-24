//go:build !nogui

package ui

import (
	"image/color"
	"io"
	"log"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// TestWrapStackMeasuresAfterWidth proves the stack gives wrapping labels the
// real width before positioning the next child, including when the width
// shrinks later (the Settings/HTTP API overlap).
func TestWrapStackMeasuresAfterWidth(t *testing.T) {
	test.NewApp().Settings().SetTheme(nil)

	first := widget.NewLabel("A long description that needs several lines at phone width, with words that wrap naturally.")
	first.Wrapping = fyne.TextWrapWord
	second := widget.NewLabel("Following control")

	stack := stackWith(newWrapStack(6), first, second)
	scroll := container.NewVScroll(stack)
	scroll.Resize(fyne.NewSize(300, 500))
	stack.Resize(fyne.NewSize(300, stack.MinSize().Height))
	scroll.Refresh()

	if first.Size().Width != 300 {
		t.Fatalf("label width = %v, want 300", first.Size().Width)
	}

	if second.Position().Y < first.Position().Y+first.Size().Height+5 {
		t.Fatalf("second child at y=%v overlaps first ending at y=%v (label height %v)",
			second.Position().Y, first.Position().Y+first.Size().Height, first.Size().Height)
	}

	tallAt300 := stack.MinSize().Height

	// Shrinking the viewport must increase the measured content height instead
	// of leaving stale positions/heights behind.
	scroll.Resize(fyne.NewSize(180, 500))
	stack.Resize(fyne.NewSize(180, 0))
	scroll.Refresh()

	if stack.MinSize().Height <= tallAt300 {
		t.Fatalf("height at 180 = %v, want > height at 300 = %v", stack.MinSize().Height, tallAt300)
	}

	if second.Position().Y < first.Position().Y+first.Size().Height+5 {
		t.Fatalf("second child overlaps after narrow resize: second y=%v first bottom=%v",
			second.Position().Y, first.Position().Y+first.Size().Height)
	}
}

// TestVerifyPeerDialogWrapsAtPhoneWidth covers the cut-off identity modal:
// the body must be laid out no wider than the scroll viewport and the peer /
// server lines must wrap instead of widening the content sideways.
func TestVerifyPeerDialogWrapsAtPhoneWidth(t *testing.T) {
	a := newTestApp(t)
	a.win.Resize(fyne.NewSize(360, 800))

	a.showVerifyPeerDialog(client.PeerInfo{
		Name:        "open-ring-pi-with-a-very-long-peer-name-that-used-to-overflow",
		Server:      "copi24.dgs-developm.example.test:8443",
		Fingerprint: "X/Dq3hqgwLUWffbWUSSb9yT51QcscUfr1Q2x5Tg8o3U=",
	})

	scroll := findDialogScroll(a.win)
	if scroll == nil {
		t.Fatal("verify dialog scroll not found")
	}

	scroll.Refresh()

	if scroll.Content.Size().Width > scroll.Size().Width+0.5 {
		t.Fatalf("dialog body width = %v, scroll viewport = %v (content is wider than the modal and would scroll sideways)",
			scroll.Content.Size().Width, scroll.Size().Width)
	}

	stack, ok := scroll.Content.(*fyne.Container)
	if !ok {
		t.Fatalf("dialog body is %T, want *fyne.Container", scroll.Content)
	}

	for _, o := range stack.Objects {
		if o.Size().Width > scroll.Size().Width+0.5 {
			t.Errorf("%T width = %v exceeds scroll viewport %v", o, o.Size().Width, scroll.Size().Width)
		}
	}
}

// TestScrollInputForwardsWheelAndVerticalDrag proves an Entry no longer
// consumes the page scroll: both the mouse wheel and a vertical touch drag
// starting on the input move its surrounding viewport.
func TestScrollInputForwardsWheelAndVerticalDrag(t *testing.T) {
	entry := widget.NewEntry()
	spacer := canvas.NewRectangle(color.NRGBA{})
	spacer.SetMinSize(fyne.NewSize(10, 800))

	scroll := container.NewVScroll(container.NewVBox(spacer, entry))
	scroll.Resize(fyne.NewSize(300, 200))
	input := newScrollInput(scroll, entry)
	input.Resize(fyne.NewSize(300, 40))
	catcher := newScrollGestureCatcher(input)

	scroll.ScrollToOffset(fyne.NewPos(0, 0))
	catcher.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, -60)})

	if scroll.Offset.Y <= 0 {
		t.Fatalf("wheel over input left scroll offset at %v, want > 0", scroll.Offset.Y)
	}

	scroll.ScrollToOffset(fyne.NewPos(0, 0))
	catcher.Dragged(&fyne.DragEvent{Dragged: fyne.NewDelta(0, -30)})

	if scroll.Offset.Y <= 0 {
		t.Fatalf("vertical drag starting on input left scroll offset at %v, want > 0", scroll.Offset.Y)
	}
}

// TestMyServicesTabUsesSingleScroll guards the duplicated-row bug: passing
// marginsScroll's two return values straight into variadic NewPadded embedded
// both the themed wrapper and the raw scroll, painting every row twice.
func TestMyServicesTabUsesSingleScroll(t *testing.T) {
	a := newTestApp(t)
	a.buildMyServicesTab()

	if a.myServicesScroll == nil {
		t.Fatal("my-services scroll handle not recorded")
	}

	scrollCount := 0

	var walk func(o fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		if o == fyne.CanvasObject(a.myServicesScroll) {
			scrollCount++
		}

		if w, ok := o.(fyne.Widget); ok {
			for _, ro := range test.WidgetRenderer(w).Objects() {
				walk(ro)
			}

			return
		}

		if c, ok := o.(*fyne.Container); ok {
			for _, ch := range c.Objects {
				walk(ch)
			}
		}
	}
	walk(a.myServicesTab)

	if scrollCount != 1 {
		t.Fatalf("my-services scroll appears %d times in the tab tree, want 1", scrollCount)
	}
}

// TestMyServicesAnnounceButtonRequiresServices guards the announce button
// being enabled with an empty service list (and while disconnected).
func TestMyServicesAnnounceButtonRequiresServices(t *testing.T) {
	a := newTestApp(t)
	a.buildMyServicesTab()

	if a.announceBtn == nil || !a.announceBtn.Disabled() {
		t.Fatal("announce button enabled with no services")
	}

	a.mySvcs = []protocol.Service{{Name: "web", Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}}}}
	a.buildMyServicesList()

	if !a.announceBtn.Disabled() {
		t.Fatal("announce button enabled while disconnected")
	}

	a.cl = client.New(client.Options{
		Host:     "127.0.0.1",
		Identity: &client.Identity{Name: "alice"},
		Logger:   log.New(io.Discard, "", 0),
	})
	a.buildMyServicesList()

	if a.announceBtn.Disabled() {
		t.Fatal("announce button disabled with a service while connected")
	}

	a.mySvcs = nil
	a.buildMyServicesList()

	if !a.announceBtn.Disabled() {
		t.Fatal("announce button enabled after services were removed")
	}
}

func TestMyServicesServerStatusLabel(t *testing.T) {
	a := newTestApp(t)

	a.serverConfigStatusSupport = false
	a.serviceConfigStatusKnown = false

	if got := a.serverConfigStatusLabel("web").Text; got != "Server: status unavailable" {
		t.Fatalf("unavailable status = %q", got)
	}

	a.serverConfigStatusSupport = true
	a.serviceConfigStatusKnown = true
	a.serviceConfigStates = map[string]protocol.ServiceConfigState{
		"web":  {Name: "web", State: protocol.ServiceConfigPending},
		"deny": {Name: "deny", State: protocol.ServiceConfigConflict, Detail: "port 8080/tcp is already assigned"},
	}

	if got := a.serverConfigStatusLabel("web").Text; got != "Server: pending approval" {
		t.Fatalf("pending status = %q", got)
	}

	if got := a.serverConfigStatusLabel("deny").Text; got != "Server: conflict - port 8080/tcp is already assigned" {
		t.Fatalf("conflict status = %q", got)
	}

	if got := a.serverConfigStatusLabel("other").Text; got != "Server: not configured" {
		t.Fatalf("missing status = %q", got)
	}
}

// TestMyServicesEmptyRenderDoesNotDuplicate guards the stale-child bug where
// rebuilding the empty list left two overlapping "(none)" labels on screen.
func TestMyServicesEmptyRenderDoesNotDuplicate(t *testing.T) {
	a := newTestApp(t)
	a.buildMyServicesTab()

	a.renderMyServicesList(nil, "", map[string]bool{})
	a.renderMyServicesList(nil, "", map[string]bool{})
	a.renderMyServicesList(nil, "", map[string]bool{})

	if len(a.myServicesBody.Objects) != 0 {
		t.Fatalf("empty my-services body has %d objects, want none (no duplicate '(none)' text)", len(a.myServicesBody.Objects))
	}
}
