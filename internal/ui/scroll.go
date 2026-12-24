//go:build !nogui

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
)

// shadowlessTheme delegates every theme lookup to the app theme except
// ColorNameShadow, which it resolves to fully transparent.
//
// Fyne 2.8 paints a built-in "submerged content" scrim in every scroll whose
// content is scrolled away from an edge: an 8px ColorNameShadow gradient at
// the top once offset > 0, and the mirror at the bottom until the end is
// reached. Under the fixed tab headers (which already end in a separator)
// that band reads as a stray grey smudge under the header, so every scroll
// in the app is wrapped in a container.ThemeOverride carrying this theme,
// which makes the scrim resolve to nothing. The app theme itself is left
// untouched: dialogs keep their modal dim and elevation shadow, and menus
// and cards keep theirs.
type shadowlessTheme struct {
	parent fyne.Theme
}

func (t *shadowlessTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameShadow {
		return color.NRGBA{} // transparent: no scroll scrim
	}

	return t.parent.Color(name, v)
}

func (t *shadowlessTheme) Font(s fyne.TextStyle) fyne.Resource {
	return t.parent.Font(s)
}

func (t *shadowlessTheme) Icon(name fyne.ThemeIconName) fyne.Resource {
	return t.parent.Icon(name)
}

func (t *shadowlessTheme) Size(name fyne.ThemeSizeName) float32 {
	return t.parent.Size(name)
}

// shadowlessScroll wraps content so Fyne's built-in edge scrim (see
// shadowlessTheme) resolves to transparent. The wrapper is what the layout
// embeds; anything that needs the inner scroll or content itself
// (fitDialogToCanvas sizes a modal from its MinSize) keeps the original
// handle. content is normally a *container.Scroll but is a fyne.CanvasObject
// so callers can first wrap the scroll in another widget (e.g. a width cap).
func shadowlessScroll(content fyne.CanvasObject) *container.ThemeOverride {
	return container.NewThemeOverride(content, &shadowlessTheme{parent: theme.Current()})
}

// scrollContentInset is the horizontal margin applied around the content
// inside the tab scroll views, so rows do not run into the window edges.
const scrollContentInset = 16.0

// hInsetLayout lays out its single child inset by a fixed margin on the left
// and right (no top/bottom inset - the surrounding NewPadded handles those).
type hInsetLayout struct {
	inset float32
}

func (l *hInsetLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) == 0 {
		return
	}

	objects[0].Move(fyne.NewPos(l.inset, 0))
	objects[0].Resize(fyne.NewSize(size.Width-2*l.inset, size.Height))
}

func (l *hInsetLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) == 0 {
		return fyne.NewSize(0, 0)
	}

	s := objects[0].MinSize()
	return fyne.NewSize(s.Width+2*l.inset, s.Height)
}

// marginsScroll returns a vertically scrolling container (with the shadow
// scrim suppressed, as for every scroll in the app) whose content carries a
// symmetric left/right margin of scrollContentInset. The margin scrolls with
// the content, so the scrollbar still sits at the window edge.
func marginsScroll(content fyne.CanvasObject) (*container.ThemeOverride, *container.Scroll) {
	scroll := container.NewVScroll(container.New(&hInsetLayout{inset: scrollContentInset}, content))
	return shadowlessScroll(scroll), scroll
}

// newWrapStack returns a vertical container that measures each child AFTER
// giving it the final width. Fyne's stock VBox measures children first: a
// wrapping label then reports a one-line height, expands after the width is
// assigned, and the following widgets are drawn over it. This layout positions
// each child using the height it reports at the width it will actually occupy,
// and recalculates that height whenever the available width changes.
func newWrapStack(gap float32) *fyne.Container {
	c := &fyne.Container{}
	c.Layout = &wrapStackLayout{gap: gap, parent: c}
	return c
}

func stackWith(s *fyne.Container, objects ...fyne.CanvasObject) *fyne.Container {
	s.Objects = append(s.Objects, objects...)
	stackRefresh(s)
	return s
}

func stackAdd(s *fyne.Container, objects ...fyne.CanvasObject) {
	s.Objects = append(s.Objects, objects...)
	stackRefresh(s)
}

func stackRefresh(s *fyne.Container) {
	s.Refresh()
	if l, ok := s.Layout.(*wrapStackLayout); ok && s.Size().Width > 0 {
		l.Layout(s.Objects, s.Size())
	}
}

type wrapStackLayout struct {
	gap    float32
	width  float32
	parent *fyne.Container

	laying bool
}

func (l *wrapStackLayout) naturalHeight(objects []fyne.CanvasObject, width float32) float32 {
	y := float32(0)
	first := true

	for _, o := range objects {
		if !o.Visible() {
			continue
		}

		if !first {
			y += l.gap
		}

		o.Resize(fyne.NewSize(width, o.MinSize().Height))
		y += o.MinSize().Height
		first = false
	}

	return y
}

func (l *wrapStackLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	l.width = size.Width

	y := float32(0)
	first := true

	for _, o := range objects {
		if !o.Visible() {
			continue
		}

		if !first {
			y += l.gap
		}

		o.Resize(fyne.NewSize(size.Width, o.MinSize().Height))

		h := o.MinSize().Height

		o.Move(fyne.NewPos(0, y))
		o.Resize(fyne.NewSize(size.Width, h))

		y += h
		first = false
	}

	if l.parent == nil || l.laying || size.Width <= 0 || size.Height == y {
		return
	}

	// The parent gave us a height measured at another width. Resize to the
	// height the children need at this width; the nested Layout pass sees
	// size.Height == y and returns without recursing.
	l.laying = true
	l.parent.Resize(fyne.NewSize(size.Width, y))
	l.laying = false
}

func (l *wrapStackLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	w := float32(0)
	for _, o := range objects {
		if o.Visible() {
			w = fyne.Max(w, o.MinSize().Width)
		}
	}

	if l.width > 0 {
		return fyne.NewSize(w, l.naturalHeight(objects, l.width))
	}

	h := float32(0)
	n := 0
	for _, o := range objects {
		if !o.Visible() {
			continue
		}
		h += o.MinSize().Height
		n++
	}
	if n > 1 {
		h += l.gap * float32(n-1)
	}

	return fyne.NewSize(w, h)
}
