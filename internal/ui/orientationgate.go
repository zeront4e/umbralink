//go:build !nogui

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/platform"
)

// orientationBlocker is the opaque portrait-only gate shown on Android when
// the OS rotates the app to landscape. Android 17 no longer honours
// screenOrientation even for portrait-only apps, so the app blocks the
// unsupported landscape layout instead of rendering a broken wide UI. It stays
// on top of the tab content and swallows all pointer gestures.
func (a *App) newOrientationBlocker() *fyne.Container {
	rect := canvas.NewRectangle(theme.Current().Color(theme.ColorNameBackground, a.fyneApp.Settings().ThemeVariant()))

	title := widget.NewLabelWithStyle("Rotate your device upright", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	title.Wrapping = fyne.TextWrapWord

	body := widget.NewLabel("umbralink is designed for portrait mode only. Rotate your phone to portrait to continue.")
	body.Alignment = fyne.TextAlignCenter
	body.Wrapping = fyne.TextWrapWord

	var label fyne.CanvasObject = container.NewCenter(stackWith(newWrapStack(8), title, body))

	// The transparent top layer implements Tappable/Draggable so taps cannot
	// reach the tab controls underneath the gate.
	blocker := &orientationGestureBlock{}
	blocker.ExtendBaseWidget(blocker)

	gate := container.NewStack(rect, label, blocker)
	gate.Hide()

	a.orientationGate = gate
	a.orientationGateBG = rect
	return gate
}

func (a *App) updateOrientationGate(size fyne.Size) {
	if a.orientationGate == nil {
		return
	}

	landscape := platform.IsAndroid() && size.Width > size.Height

	if landscape {
		if a.orientationGateBG != nil && a.fyneApp != nil {
			a.orientationGateBG.FillColor = theme.Current().Color(theme.ColorNameBackground, a.fyneApp.Settings().ThemeVariant())
			a.orientationGateBG.Refresh()
		}
		// A hidden stack child is not laid out on rotation. Give the gate the
		// new canvas size explicitly so it covers the whole screen (including
		// the strip below the old content height).
		a.orientationGate.Move(fyne.NewPos(0, 0))
		a.orientationGate.Resize(size)
		a.orientationGate.Show()
		a.orientationGate.Refresh()
	} else {
		a.orientationGate.Hide()
	}
}

type orientationGestureBlock struct {
	widget.BaseWidget
}

func (b *orientationGestureBlock) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(canvas.NewRectangle(color.NRGBA{}))
}

func (*orientationGestureBlock) Tapped(*fyne.PointEvent)    {}
func (*orientationGestureBlock) Dragged(*fyne.DragEvent)    {}
func (*orientationGestureBlock) DragEnd()                   {}
func (*orientationGestureBlock) Scrolled(*fyne.ScrollEvent) {}
