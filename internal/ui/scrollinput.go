//go:build !nogui

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// scrollInput puts a transparent gesture layer over an Entry so a scroll that
// starts on the input still moves the surrounding viewport. Without it Fyne
// hands a touch drag to the Entry (text selection/cursor movement) and the
// scroll never sees the gesture. A wheel over the focused input is likewise
// consumed by the input instead of the page.
//
// Taps are forwarded to the real Entry (including focusing it), horizontal
// drags stay with the Entry for text selection, and vertical drags move the
// scroll. The Entry may still be focused and typed into normally.
type scrollInput struct {
	widget.BaseWidget

	entry  *widget.Entry
	scroll *container.Scroll
}

func newScrollInput(scroll *container.Scroll, entry *widget.Entry) *scrollInput {
	s := &scrollInput{entry: entry, scroll: scroll}
	s.ExtendBaseWidget(s)
	return s
}

func (s *scrollInput) CreateRenderer() fyne.WidgetRenderer {
	catcher := newScrollGestureCatcher(s)
	return &scrollInputRenderer{input: s, objects: []fyne.CanvasObject{s.entry, catcher}}
}

func (s *scrollInput) UnwrapEntry() *widget.Entry { return s.entry }

// The form and validation interfaces delegate to the real Entry so wrapping
// an input does not change required/validator handling.
func (s *scrollInput) Validate() error                       { return s.entry.Validate() }
func (s *scrollInput) SetOnValidationChanged(cb func(error)) { s.entry.SetOnValidationChanged(cb) }
func (s *scrollInput) HasValue() bool                        { return s.entry.HasValue() }
func (s *scrollInput) SetOnRequiredChanged(cb func(bool))    { s.entry.SetOnRequiredChanged(cb) }
func (s *scrollInput) Enable()                               { s.entry.Enable() }
func (s *scrollInput) Disable()                              { s.entry.Disable() }
func (s *scrollInput) Disabled() bool                        { return s.entry.Disabled() }

type scrollInputRenderer struct {
	input   *scrollInput
	objects []fyne.CanvasObject
}

func (r *scrollInputRenderer) Layout(size fyne.Size) {
	for _, o := range r.objects {
		o.Resize(size)
		o.Move(fyne.NewPos(0, 0))
	}
}

func (r *scrollInputRenderer) MinSize() fyne.Size { return r.input.entry.MinSize() }
func (r *scrollInputRenderer) Refresh() {
	r.Layout(r.input.Size())
	for _, o := range r.objects {
		o.Refresh()
	}
}
func (r *scrollInputRenderer) Objects() []fyne.CanvasObject { return r.objects }
func (r *scrollInputRenderer) Destroy()                     {}

// scrollGestureCatcher is the transparent layer that owns the pointer
// gestures over an Entry. It arbitrates between scrolling and text editing.
type scrollGestureCatcher struct {
	widget.BaseWidget

	input *scrollInput

	mode int // 0 = undecided, 1 = scrolling, 2 = control drag
	sumX float32
	sumY float32
}

func newScrollGestureCatcher(input *scrollInput) *scrollGestureCatcher {
	c := &scrollGestureCatcher{input: input}
	c.ExtendBaseWidget(c)
	return c
}

func (c *scrollGestureCatcher) CreateRenderer() fyne.WidgetRenderer {
	r := canvas.NewRectangle(color.NRGBA{})
	return &catcherRenderer{catcher: c, rect: r}
}

// Scrolled handles the mouse wheel / trackpad: always scroll the page, never
// let an input swallow it.
func (c *scrollGestureCatcher) Scrolled(ev *fyne.ScrollEvent) {
	c.input.scroll.Scrolled(ev)
}

func (c *scrollGestureCatcher) Tapped(ev *fyne.PointEvent) {
	if c.input.entry.Disabled() {
		return
	}
	// Focus the real Entry first: the tap is delivered to this transparent
	// layer, not to the Entry, so the driver would not focus it for us.
	if app := fyne.CurrentApp(); app != nil {
		if cv := app.Driver().CanvasForObject(c); cv != nil {
			cv.Focus(c.input.entry)
		}
	}
	c.input.entry.Tapped(ev)
}

func (c *scrollGestureCatcher) DoubleTapped(ev *fyne.PointEvent) {
	if !c.input.entry.Disabled() {
		if app := fyne.CurrentApp(); app != nil {
			if cv := app.Driver().CanvasForObject(c); cv != nil {
				cv.Focus(c.input.entry)
			}
		}
		c.input.entry.DoubleTapped(ev)
	}
}

func (c *scrollGestureCatcher) Dragged(ev *fyne.DragEvent) {
	c.sumX += ev.Dragged.DX
	c.sumY += ev.Dragged.DY

	const threshold = 10.0
	if c.mode == 0 {
		if absF32(c.sumX) < threshold && absF32(c.sumY) < threshold {
			return
		}
		if absF32(c.sumY) > absF32(c.sumX) {
			c.mode = 1
		} else {
			c.mode = 2
		}
	}

	if c.mode == 1 {
		c.input.scroll.Scrolled(&fyne.ScrollEvent{
			Scrolled:         fyne.NewDelta(0, ev.Dragged.DY),
			Position:         ev.Position,
			AbsolutePosition: ev.AbsolutePosition,
		})
		return
	}

	if c.input.entry.Disabled() {
		return
	}
	c.input.entry.Dragged(ev)
}

func (c *scrollGestureCatcher) DragEnd() {
	if c.mode == 2 && !c.input.entry.Disabled() {
		c.input.entry.DragEnd()
	}
	c.mode = 0
	c.sumX, c.sumY = 0, 0
}

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

type catcherRenderer struct {
	catcher *scrollGestureCatcher
	rect    *canvas.Rectangle
}

func (r *catcherRenderer) Layout(size fyne.Size)        { r.rect.Resize(size) }
func (r *catcherRenderer) MinSize() fyne.Size           { return fyne.NewSize(1, 1) }
func (r *catcherRenderer) Refresh()                     { r.rect.FillColor = color.NRGBA{}; r.rect.Refresh() }
func (r *catcherRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.rect} }
func (r *catcherRenderer) Destroy()                     {}
