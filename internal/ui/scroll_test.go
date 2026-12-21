//go:build !nogui

package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// transparent reports whether c resolves to a fully transparent color.
func transparent(c color.Color) bool {
	if n, ok := c.(color.NRGBA); ok {
		return n.A == 0
	}

	r, g, b, a := c.RGBA()

	return a == 0 && r == 0 && g == 0 && b == 0
}

// TestShadowlessThemeHidesOnlyTheShadow proves the wrapper theme resolves
// ColorNameShadow to fully transparent (which is what makes Fyne 2.8's stock
// scroll edge scrim invisible) while delegating every other lookup to the
// parent theme.
func TestShadowlessThemeHidesOnlyTheShadow(t *testing.T) {
	parent := theme.DefaultTheme()

	th := &shadowlessTheme{parent: parent}

	if !transparent(th.Color(theme.ColorNameShadow, theme.VariantLight)) {
		t.Errorf("Color(ColorNameShadow) = %v, want fully transparent", th.Color(theme.ColorNameShadow, theme.VariantLight))
	}

	if got, want := th.Color(theme.ColorNameBackground, theme.VariantLight), parent.Color(theme.ColorNameBackground, theme.VariantLight); got != want {
		t.Errorf("Color(ColorNameBackground) = %v, want the parent's %v", got, want)
	}

	if th.Font(fyne.TextStyle{}) != parent.Font(fyne.TextStyle{}) {
		t.Error("Font does not delegate to the parent theme")
	}

	if th.Icon(theme.IconNameSearch) != parent.Icon(theme.IconNameSearch) {
		t.Error("Icon does not delegate to the parent theme")
	}

	if th.Size(theme.SizeNameText) != parent.Size(theme.SizeNameText) {
		t.Error("Size does not delegate to the parent theme")
	}
}

// TestTabScrollsWrapTheStockScrim is a regression test for the stray shadow
// band that Fyne 2.8 paints at the top of a scrolled tab body (the
// ColorNameShadow "submerged content" scrim), which read as a smudge under
// the fixed header separator. The center of each scrolling tab (the border's
// first object, a padded container) must be a ThemeOverride whose theme
// makes the scrim transparent.
func TestTabScrollsWrapTheStockScrim(t *testing.T) {
	a := newMinSizeApp(t)

	for name, tab := range map[string]*fyne.Container{
		"my services": a.myServicesTab,
		"services":    a.servicesTab,
		"identity":    a.identityTab,
		"settings":    a.settingsTab,
	} {
		t.Run(name, func(t *testing.T) {
			if tab == nil || len(tab.Objects) == 0 {
				t.Fatal("tab not built")
			}

			pad, ok := tab.Objects[0].(*fyne.Container)

			if !ok || len(pad.Objects) == 0 {
				t.Fatal("tab center (the padded scroll) not found")
			}

			ov, ok := pad.Objects[0].(*container.ThemeOverride)

			if !ok {
				t.Fatal("the tab scroll is not wrapped in a ThemeOverride; the stock scroll scrim would show")
			}

			if !transparent(ov.Theme.Color(theme.ColorNameShadow, theme.VariantLight)) {
				t.Error("the wrapper theme does not resolve ColorNameShadow to transparent")
			}
		})
	}
}

// TestScrollScrimResolvesTransparent is the end-to-end proof of the fix:
// the scroll's built-in edge scrims are Shadow widgets inside the scroll's
// own renderer, and their gradient colors are resolved per widget. Once the
// scroll is wrapped shadowless, both scrims must resolve to fully
// transparent gradients (stock Fyne resolves the one against the scrolled
// edge to the theme's ColorNameShadow — the visible grey-purple band under
// the tab header).
func TestScrollScrimResolvesTransparent(t *testing.T) {
	a := newMinSizeApp(t)

	pad, ok := a.identityTab.Objects[0].(*fyne.Container)

	if !ok {
		t.Fatal("tab center not found")
	}

	ov, ok := pad.Objects[0].(*container.ThemeOverride)

	if !ok {
		t.Fatal("the tab scroll is not wrapped in a ThemeOverride")
	}

	scroll, ok := ov.Content.(*container.Scroll)

	if !ok {
		t.Fatal("the ThemeOverride content is not a scroll")
	}

	// The stock scroll renderer objects: [content, topScrim, bottomScrim,
	// leftScrim, rightScrim, verticalBar, horizontalBar].
	objects := test.WidgetRenderer(scroll).Objects()

	if len(objects) < 3 {
		t.Fatalf("scroll renderer has %d objects, want the stock layout (content + scrims)", len(objects))
	}

	for name, obj := range map[string]fyne.CanvasObject{
		"top scrim":    objects[1],
		"bottom scrim": objects[2],
	} {
		t.Run(name, func(t *testing.T) {
			w, ok := obj.(fyne.Widget)

			if !ok {
				t.Fatalf("scrim object is %T, want a widget", obj)
			}

			objects := test.WidgetRenderer(w).Objects()

			if len(objects) != 1 {
				t.Fatalf("scrim renders %d objects, want one gradient", len(objects))
			}

			grad, ok := objects[0].(*canvas.LinearGradient)

			if !ok {
				t.Fatalf("scrim renders %T, want a gradient", objects[0])
			}

			for name, c := range map[string]color.Color{"start": grad.StartColor, "end": grad.EndColor} {
				if !transparent(c) {
					t.Errorf("scrim %s color = %v, want transparent (the stock scrim paints here)", name, c)
				}
			}
		})
	}
}

// TestFormDialogScrollIsShadowless proves the form-dialog scroll is wrapped
// the same way (a tall form scrolled inside the modal must not paint the
// stock edge scrim either).
func TestFormDialogScrollIsShadowless(t *testing.T) {
	fyneApp := test.NewApp()

	win := fyneApp.NewWindow("test")
	win.Show()
	win.Resize(fyne.NewSize(920, 640))

	d := showFormDialog(win, "Add server", "Save", "Cancel",
		[]*widget.FormItem{{Text: "Name", Widget: widget.NewEntry()}}, func(bool) {})

	defer d.Hide()

	if findDialogScroll(win) == nil {
		t.Fatal("dialog scroll not found in the overlay")
	}

	var ov *container.ThemeOverride

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if ov == nil {
			ov, _ = obj.(*container.ThemeOverride)
		}
	})

	if ov == nil {
		t.Fatal("the dialog scroll is not wrapped in a ThemeOverride; the stock scroll scrim would show")
	}

	if !transparent(ov.Theme.Color(theme.ColorNameShadow, theme.VariantLight)) {
		t.Error("the wrapper theme does not resolve ColorNameShadow to transparent")
	}
}
