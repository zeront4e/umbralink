//go:build !nogui

package ui

import (
	"math"
	"reflect"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// Modal dialogs take a generous share of the window so inputs are never
// squeezed into a few pixels: width = clamp(fraction * window width,
// dialogMinWidth, dialogMaxWidth). dialogVerticalMargin is the breathing room
// kept between the modal's edge and the canvas edge when the dialog height is
// capped, so tall modals float inside the window instead of running off its
// edges.
const (
	dialogWidthFraction  float32 = 0.6
	dialogMinWidth       float32 = 460
	dialogMaxWidth       float32 = 760
	dialogVerticalMargin float32 = 24
	// dialogCanvasInset is the breathing room kept between a modal's edge and
	// the canvas edge on a narrow screen, where the dialog must never run off
	// the window (a phone in portrait is only a few hundred px wide).
	dialogCanvasInset float32 = 16
)

// dialogWidth returns the width a modal opened on win should use. Fyne sizes
// a dialog at its content's minimum, which for a form means "widest label +
// width of the typed text" - far too narrow for a real window. The width
// therefore scales with the window, clamped so it stays readable on tiny
// screens and does not become absurd on very wide ones. On a narrow screen
// (a phone in portrait) the result is additionally capped to the canvas width
// minus an inset, so a modal never runs off the window's edges.
func dialogWidth(win fyne.Window) float32 {
	var w float32

	if win != nil && win.Canvas() != nil {
		w = win.Canvas().Size().Width * dialogWidthFraction
	}

	w = clampRange(w, dialogMinWidth, dialogMaxWidth)

	if win != nil && win.Canvas() != nil {
		if max := win.Canvas().Size().Width - 2*dialogCanvasInset; w > max && max > 0 {
			w = max
		}
	}

	return w
}

// showErrorModal shows the full text of an error in a modal the user can read
// in full and copy. The status bar is a single truncated line, so a long
// error (a failed camera launch, a keychain failure) would otherwise be only
// a clipped fragment; the modal presents the complete message word-wrapped in
// a vertical scroll (its height capped by the canvas, like the form dialogs)
// with a Copy button for the clipboard. The text is also Selectable, so on a
// phone it can be long-pressed to select and copy directly. onCopy (may be
// nil) runs after a successful copy - the dialog is already closing. UI
// thread.
func showErrorModal(win fyne.Window, title, msg string, onCopy func()) {
	label := widget.NewLabel(msg)

	label.Wrapping = fyne.TextWrapWord
	label.Selectable = true

	vbox := container.NewVBox(label)
	scroll := container.NewVScroll(vbox)

	d := dialog.NewCustomConfirm(title, "Copy", "Close", shadowlessScroll(scroll), func(confirmed bool) {
		if !confirmed {
			return
		}

		if app := fyne.CurrentApp(); app != nil {
			if cb := app.Clipboard(); cb != nil {
				cb.SetContent(msg)
			}
		}

		if onCopy != nil {
			onCopy()
		}
	}, win)

	fitDialogToCanvas(win, d, scroll, wrappedTextHeight(msg, dialogWidth(win)-32 /* dialog content padding */))
	d.Show()
}

// showJoinRequestModal tells the user that their (not yet registered) key was
// recorded as a join request instead of being connected: the admin must
// approve it. The key ID is the one thing the user has to communicate, so it
// is shown in its own bold monospace line - Selectable (long-press copy on a
// phone) - and the confirm button copies it to the clipboard. Like the other
// modals it is sized to the canvas (word-wrapped content in a capped scroll).
// The status bar is one truncated line, so this modal is the place the user
// acts from, not a clipped fragment. onCopy (may be nil) runs after a
// successful copy. UI thread.
func showJoinRequestModal(win fyne.Window, keyID string, onCopy func()) {
	body := wrappingLabel("Your key is not registered on this server, so the connection was refused and a join request was recorded instead.\n\nThe admin can approve it in the server's web UI. Tell the admin your key ID:")

	key := widget.NewLabelWithStyle(keyID, fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true})

	key.Selectable = true

	vbox := container.NewVBox(body, key)
	scroll := container.NewVScroll(vbox)

	d := dialog.NewCustomConfirm("Awaiting approval", "Copy key ID", "Close",
		shadowlessScroll(scroll), func(confirmed bool) {
			if !confirmed {
				return
			}

			if app := fyne.CurrentApp(); app != nil {
				if cb := app.Clipboard(); cb != nil {
					cb.SetContent(keyID)
				}
			}

			if onCopy != nil {
				onCopy()
			}
		}, win)

	fitDialogToCanvas(win, d, scroll, vbox.MinSize().Height)
	d.Show()
}

// wrappedTextHeight estimates how tall text renders in a word-wrapped label
// at width: the single-line rendered width divided by the available line
// width, times the line height. It sizes the error modal so it opens tall
// enough to show the text (scrolling only when the canvas cap kicks in)
// instead of at one line's height.
func wrappedTextHeight(text string, width float32) float32 {
	app := fyne.CurrentApp()

	if app == nil || app.Driver() == nil || width <= 0 {
		return 0
	}

	textSize := app.Settings().Theme().Size(theme.SizeNameText)

	line, _ := app.Driver().RenderedTextSize("A", textSize, fyne.TextStyle{}, nil)

	full, _ := app.Driver().RenderedTextSize(text, textSize, fyne.TextStyle{}, nil)

	lines := float32(1)

	if full.Width > 0 && line.Height > 0 {
		lines = float32(math.Ceil(float64(full.Width) / float64(width)))
	}

	return lines * line.Height
}

// filePickerSize returns a generous size for a file dialog opened on win.
// Fyne sizes a file dialog at its content minimum (the sidebar plus a short
// file list), which reads cramped when the picker stacks on top of another
// modal, so the picker is explicitly sized to a large share of the window,
// clamped so it stays usable on small screens.
func filePickerSize(win fyne.Window) fyne.Size {
	var w, h float32

	if win != nil && win.Canvas() != nil {
		s := win.Canvas().Size()
		w = s.Width * 0.7
		h = s.Height * 0.65
	}

	w = clampRange(w, 520, 980)
	h = clampRange(h, 380, 680)

	// Never exceed the canvas (a phone in portrait is smaller than the 520x380
	// floor), so the picker floats inside the window instead of running off
	// its edges.
	if win != nil && win.Canvas() != nil {
		s := win.Canvas().Size()

		if max := s.Width - 2*dialogCanvasInset; w > max && max > 0 {
			w = max
		}

		if max := s.Height - 2*dialogCanvasInset; h > max && max > 0 {
			h = max
		}
	}

	return fyne.NewSize(w, h)
}

// clampRange clamps v to [lo, hi].
func clampRange(v, lo, hi float32) float32 {
	switch {
	case v < lo:
		return lo
	case v > hi:
		return hi
	}

	return v
}

// dialogContentPadding is the horizontal padding a Fyne dialog applies around
// its content (the dialog package's private padWidth). The dialog lays its
// content out at (dialog width - dialogContentPadding), so that is the width
// the content (and a form inside it) actually gets.
const dialogContentPadding float32 = 32

// maxWidthContent wraps content so its reported minimum WIDTH never exceeds
// maxW, while laying the content out at whatever size it is given.
//
// A dialog/popup is sized to its content's minimum, and a widget.Form's
// minimum width is pinned by its widest single-line element: each hint is a
// canvas.Text that never reflows, and a label or check-box label is a single
// unbreakable line. A form with a long hint or a long check-box therefore
// reports a minimum wider than the window, Fyne grows the popup to it, and
// the oversized modal is centered and clipped at both edges on a phone.
// Capping the reported minimum to the dialog's own content width keeps the
// modal inside the window no matter how long the form's text is; the app's
// own hints and labels are kept short enough to fit that width so nothing is
// clipped in the process.
//
// It is a fyne.Widget (embedding widget.BaseWidget with a CreateRenderer),
// not a bare struct: the canvas tree-walker only descends into
// *fyne.Container and fyne.Widget nodes. The Content field is exported and of
// type fyne.CanvasObject so walkDialogObjects also descends into it.
type maxWidthContent struct {
	widget.BaseWidget
	Content fyne.CanvasObject
	maxW    float32
}

func newMaxWidthContent(content fyne.CanvasObject, maxW float32) *maxWidthContent {
	c := &maxWidthContent{Content: content, maxW: maxW}
	c.ExtendBaseWidget(c)

	return c
}

func (c *maxWidthContent) CreateRenderer() fyne.WidgetRenderer {
	return &maxWidthContentRenderer{content: c.Content, maxW: c.maxW}
}

type maxWidthContentRenderer struct {
	content fyne.CanvasObject
	maxW    float32
}

func (r *maxWidthContentRenderer) Layout(size fyne.Size) {
	// Lay the content out at the full size it is given. The cap only bounds
	// the reported minimum width (so the modal sizes to the cap, not to a
	// child that would push it past the canvas); it does not shrink a wide
	// layout.
	r.content.Resize(size)
}

func (r *maxWidthContentRenderer) MinSize() fyne.Size {
	ms := r.content.MinSize()

	if r.maxW > 0 && ms.Width > r.maxW {
		ms.Width = r.maxW
	}

	return ms
}

func (r *maxWidthContentRenderer) Refresh() {
	r.content.Refresh()
}

func (r *maxWidthContentRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.content}
}

func (r *maxWidthContentRenderer) Destroy() {
}

// fitDialogToCanvas resizes d to fit win: the width follows dialogWidth and
// the height follows the content's natural height plus the dialog's own
// chrome (title, buttons, padding) - capped at the canvas height minus the
// top/bottom margin so the modal always floats inside the window. The
// content must be a vertical scroll wrapping the natural content (of height
// naturalHeight): when the cap kicks in the content scrolls inside the modal
// instead of growing the popup past the canvas - where Fyne would center the
// oversized popup, clip its top and bottom, and float the buttons over the
// cut-off fields.
func fitDialogToCanvas(win fyne.Window, d dialog.Dialog,
	scroll *container.Scroll, naturalHeight float32) {

	// The dialog's own chrome (title, buttons, padding): its minimum total
	// height minus the scroll's (small) content share.
	chrome := d.MinSize().Height - scroll.MinSize().Height

	h := naturalHeight + chrome

	if win != nil && win.Canvas() != nil {
		if c := win.Canvas().Size().Height; c > 2*dialogVerticalMargin {
			if max := c - 2*dialogVerticalMargin; h > max {
				h = max
			}
		}
	}

	d.Resize(fyne.NewSize(dialogWidth(win), h))
}

// fitScrollDialogToCanvas sizes a dialog whose scroll content is a wrapStack.
// The body is first measured at the width the dialog will give it, so a short
// message is not mistaken for a very tall one (measuring at width zero wraps
// every word).
func fitScrollDialogToCanvas(win fyne.Window, d dialog.Dialog,
	scroll *container.Scroll, body *fyne.Container) {

	w := dialogWidth(win) - dialogContentPadding
	if w > 0 {
		body.Resize(fyne.NewSize(w, 0))
	}

	fitDialogToCanvas(win, d, scroll, body.MinSize().Height)
}

// showFormDialog opens a modal form dialog over win: sized to a good share of
// the window, laid out vertically (label above each input, so the input spans
// the full dialog width instead of a two-column form stealing it with a
// right-aligned label column). The form sits in a vertical scroll and the
// height is capped by the canvas (see fitDialogToCanvas): a short form sizes
// the dialog to its natural height, and a tall one scrolls inside the modal
// instead of clipping it.
//
// The items are expected to carry their own validation (Entry.Validator,
// FormItem.Required / HintText). The confirm button is disabled while any
// field is invalid and is tracked live, so it follows the input in real time
// (even while a field is focused, which Fyne's own tracking suppresses). Each
// offending input shows its own error once the user has edited it - the hint
// becomes red error text after the first blur and the field draws a red
// border and error icon while no longer focused - while untouched fields stay
// clean (a fresh form does not open with a wall of red). The callback is only
// invoked with confirmed=true after the whole form re-validates cleanly, so it
// can trust the entries. UI thread.
func showFormDialog(win fyne.Window, title, confirm, dismiss string,
	items []*widget.FormItem, callback func(bool)) *dialog.ConfirmDialog {

	// The form lives in a vertical scroll (wrapped shadowless so Fyne's
	// stock edge scrim stays out of the modal): a short form fills the
	// dialog exactly (no scrollbar), and a tall one scrolls inside the
	// capped modal instead of growing the popup past the canvas. Entries
	// get a gesture layer so a scroll starting on an input still moves the
	// form, on both touch screens and with the mouse wheel.
	scroll := container.NewVScroll(nil)

	for _, item := range items {
		if e, ok := item.Widget.(*widget.Entry); ok {
			item.Widget = newScrollInput(scroll, e)
		}
	}

	form := widget.NewForm(items...)
	form.Orientation = widget.Vertical

	scroll.Content = form

	// Cap the modal's minimum width to the dialog's own content width. The
	// form's minimum width is pinned by its widest single-line element - a
	// hint is a canvas.Text that never reflows, and a label or check-box
	// label is one unbreakable line - so without the cap a long hint or a
	// long check-box would report a minimum wider than the window, Fyne
	// would grow the popup to it and center it, clipping both edges on a
	// phone. (The app's own hints and labels are kept short enough to fit
	// this width, so capping never clips them.)
	d := dialog.NewCustomConfirm(title, confirm, dismiss,
		shadowlessScroll(newMaxWidthContent(scroll, dialogWidth(win)-dialogContentPadding)),
		func(confirmed bool) {
			if !confirmed {
				callback(false)
				return
			}

			if form.Validate() != nil {
				return // defensive: re-ran the validators, so the field errors are shown
			}

			callback(true)
		}, win)

	fitDialogToCanvas(win, d, scroll, form.MinSize().Height)
	d.Show()

	btn := findDialogButton(win, confirm)

	// Take over the confirm button's state: recompute it directly from the
	// current field values. Fyne's own tracking (checkValidation) only runs
	// when an entry *reports* a validation change, and an entry suppresses
	// that report while it is focused or while it is still untouched-and-
	// empty - so the button would otherwise start enabled and go stale while
	// the user is editing. Recomputing from the actual values keeps it live
	// and correct, and mirrors exactly what the per-field validators show.
	sync := func() {
		if btn == nil {
			return
		}

		valid := true

		for _, item := range items {
			if e := formEntry(item.Widget); e != nil && e.Validator != nil {
				if e.Validator(e.Text) != nil {
					valid = false
					break
				}

				continue
			}

			// A required field with no validator of its own must still be
			// non-empty to count as valid.
			if item.Required {
				if r, ok := item.Widget.(fyne.Requireable); ok && !r.HasValue() {
					valid = false
					break
				}
			}
		}

		if valid {
			btn.Enable()
		} else {
			btn.Disable()
		}
	}

	// Drive the button on every keystroke: an entry only reports its
	// validation change to the form on blur, not while it is focused, so a
	// plain validation-changed hook would leave the button stale mid-edit.
	for _, item := range items {
		if e := formEntry(item.Widget); e != nil && e.Validator != nil {
			prev := e.OnChanged

			e.OnChanged = func(text string) {
				if prev != nil {
					prev(text)
				}

				sync()
			}
		}
	}

	form.SetOnValidationChanged(func(error) { sync() })
	sync() // initial state, now that the form is rendered

	return d
}

// canvasObjectType is the reflect.Type of fyne.CanvasObject, used to descend
// into popup-like wrappers that expose a public Content field.
var canvasObjectType = reflect.TypeOf((*fyne.CanvasObject)(nil)).Elem()

// walkDialogObjects walks every object rendered in win's topmost overlay (the
// dialog's popup), calling f for each. Fyne nests the dialog content in an
// internal overlay container and a widget.PopUp; both expose the content in a
// public Content field, so the walk follows *fyne.Container objects, PopUp
// Content, and a public Content field on other wrappers.
func walkDialogObjects(win fyne.Window, f func(fyne.CanvasObject)) {
	if win == nil || win.Canvas() == nil {
		return
	}

	var walk func(fyne.CanvasObject)

	walk = func(obj fyne.CanvasObject) {
		if obj == nil {
			return
		}

		f(obj)

		switch o := obj.(type) {
		case *fyne.Container:
			for _, c := range o.Objects {
				walk(c)
			}
		case *widget.PopUp:
			walk(o.Content)
		default:
			if v := reflect.ValueOf(obj); v.Kind() == reflect.Pointer {
				if fld := v.Elem().FieldByName("Content"); fld.IsValid() && fld.Type() == canvasObjectType {
					walk(fld.Interface().(fyne.CanvasObject))
				}
			}
		}
	}

	if ov := win.Canvas().Overlays().Top(); ov != nil {
		walk(ov)
	}
}

// findDialogForm returns the widget.Form shown in win's topmost dialog
// overlay (nil when the overlay is missing or holds no form).
func findDialogForm(win fyne.Window) *widget.Form {
	var form *widget.Form

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if form == nil {
			form, _ = obj.(*widget.Form)
		}
	})

	return form
}

// findDialogButton returns the button with the exact text in win's topmost
// dialog overlay (nil when the overlay is missing or holds no such button).
func findDialogButton(win fyne.Window, text string) *widget.Button {
	var btn *widget.Button

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if btn == nil {
			if b, ok := obj.(*widget.Button); ok && b.Text == text {
				btn = b
			}
		}
	})

	return btn
}

// findDialogPopup returns the widget.PopUp in win's topmost overlay (the
// dialog frame itself, nil when the overlay is missing or holds no popup).
func findDialogPopup(win fyne.Window) *widget.PopUp {
	var popup *widget.PopUp

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if popup == nil {
			popup, _ = obj.(*widget.PopUp)
		}
	})

	return popup
}

// findDialogScroll returns the scroll wrapping the content in win's topmost
// dialog overlay (nil when the overlay is missing or holds no scroll).
func findDialogScroll(win fyne.Window) *container.Scroll {
	var scroll *container.Scroll

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if scroll == nil {
			scroll, _ = obj.(*container.Scroll)
		}
	})

	return scroll
}

// formEntry returns the real Entry behind a scrollInput, or nil when the
// form item is not an entry.
func formEntry(w fyne.CanvasObject) *widget.Entry {
	if e, ok := w.(*widget.Entry); ok {
		return e
	}
	if s, ok := w.(*scrollInput); ok {
		return s.entry
	}
	return nil
}
