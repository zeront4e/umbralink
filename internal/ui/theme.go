//go:build !nogui

// DDS "Prism" design theme for the umbralink Fyne GUI.
//
// The token values come from the DDS design system (the skill reference
// dds-tokens.json): a deep multi-hue gradient field, an accent glow on the
// primary CTA, subtle 3px radius, calm motion, and dark + light mode. The
// three brand accent tokens are the "Umbral" preset, sampled from
// umbralink-icon.png: violet (the cloud), magenta (the glowing "U") and
// indigo blue (the starfield depth). Everything else (signals, scale, mode
// neutrals) follows the stock DDS values.
package ui

import (
	"embed"
	"image"
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"

	"github.com/zeront4e/umbralink/internal/client"
)

// --- brand tokens (the re-theming knob: change these 3 to re-theme) --------

var (
	ddAccent  = color.NRGBA{R: 0x8a, G: 0x5c, B: 0xff, A: 0xff} // violet
	ddAccent2 = color.NRGBA{R: 0xe0, G: 0x60, B: 0xe0, A: 0xff} // magenta
	ddAccent3 = color.NRGBA{R: 0x4f, G: 0x8c, B: 0xff, A: 0xff} // indigo
)

// --- signal palette (constant — meaning never drifts) ----------------------

var (
	ddSigGreen = color.NRGBA{R: 0x39, G: 0xe0, B: 0x8a, A: 0xff}
	ddSigCoral = color.NRGBA{R: 0xff, G: 0x5e, B: 0x5e, A: 0xff}
	ddSigAmber = color.NRGBA{R: 0xff, G: 0xb0, B: 0x20, A: 0xff}
	ddSigBlue  = color.NRGBA{R: 0x4f, G: 0x8c, B: 0xff, A: 0xff}
)

// sizeNameBrandTitle is a custom size token for the brand header title
// ("umbralink"). Fyne resolves RichText sizes only through theme size names,
// so a dedicated token keeps the title larger (24px) than the standard
// heading (18px) without rescaling every heading in the app.
const sizeNameBrandTitle fyne.ThemeSizeName = "brandTitle"

// mode selects which DDS neutral set to resolve.
type mode int

const (
	modeDark mode = iota
	modeLight
)

// nd is the resolved neutral palette for one mode (values from
// dds-tokens.json modes.dark / modes.light).
type nd struct {
	bg        color.NRGBA
	surface   color.NRGBA
	surface2  color.NRGBA
	card      color.NRGBA
	border    color.NRGBA
	border2   color.NRGBA
	text      color.NRGBA
	textMuted color.NRGBA
	textDim   color.NRGBA
	hover     color.NRGBA
	pressed   color.NRGBA
	inputBg   color.NRGBA
	menuBg    color.NRGBA
	overlay   color.NRGBA
	shadow    color.NRGBA
	// onPrimary is the label/icon color painted on top of a solid
	// full-strength accent (HighImportance buttons: Fyne fills them with
	// ColorNamePrimary and colors their text with
	// ColorNameForegroundOnPrimary). It must be high-contrast against the
	// accent in every mode.
	onPrimary color.NRGBA
}

func nDark() nd {
	return nd{
		bg:       color.NRGBA{R: 0x16, G: 0x18, B: 0x44, A: 0xff},
		surface:  color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x0d}, // 5%
		surface2: color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x18}, // 9.5%
		card:     color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x17}, // 9%
		border:   color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x1f}, // 12%
		border2:  color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x42}, // 26%
		text:     color.NRGBA{R: 0xee, G: 0xf1, B: 0xff, A: 0xff},
		// Muted/dim are deliberately brighter than the stock DDS values:
		// small UI labels (host:port, version) must stay readable over the
		// dark field.
		textMuted: color.NRGBA{R: 0xbc, G: 0xc3, B: 0xe4, A: 0xff},
		textDim:   color.NRGBA{R: 0x98, G: 0xa1, B: 0xca, A: 0xff},
		hover:     color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x24}, // 14%
		pressed:   color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x33}, // 20%
		inputBg:   color.NRGBA{R: 0x0d, G: 0x0f, B: 0x2e, A: 0x99}, // 60%
		menuBg:    color.NRGBA{R: 0x14, G: 0x16, B: 0x3c, A: 0xf7}, // 97%
		// Fyne paints ColorNameOverlayBackground as the (nearly) opaque
		// dialog/popup panel and discards its alpha — so this is a solid
		// panel color, not a translucent scrim.
		overlay: color.NRGBA{R: 0x06, G: 0x08, B: 0x1a, A: 0xff},
		// Kept faint: the GL shadow shader renders a full-strength color as
		// a hard dark band hugging the card edge (softer in the software
		// painter, but must read well on GL).
		shadow:    color.NRGBA{R: 0x06, G: 0x08, B: 0x1a, A: 0x4d}, // 30%
		onPrimary: color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	}
}

func nLight() nd {
	// Note: the DDS "on-soft" token (light) is accent @ 68% mixed with
	// #17132e — that mid-purple is for text on *soft accent tints* and has
	// almost no contrast against a solid accent, so it must NOT be mapped
	// onto the high-importance button label (it reads as a disabled button).
	return nd{
		bg:        color.NRGBA{R: 0xe6, G: 0xe8, B: 0xf3, A: 0xff},
		surface:   color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xd1}, // 82%
		surface2:  color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xfa}, // 98%
		card:      color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xf5}, // 96%
		border:    color.NRGBA{R: 0x18, G: 0x1a, B: 0x2c, A: 0x21}, // 13%
		border2:   color.NRGBA{R: 0x18, G: 0x1a, B: 0x2c, A: 0x42}, // 26%
		text:      color.NRGBA{R: 0x18, G: 0x1a, B: 0x2e, A: 0xff},
		textMuted: color.NRGBA{R: 0x45, G: 0x4a, B: 0x63, A: 0xff},
		textDim:   color.NRGBA{R: 0x6d, G: 0x74, B: 0x90, A: 0xff},
		hover:     color.NRGBA{R: 0x18, G: 0x1a, B: 0x2c, A: 0x14}, // 8%
		pressed:   color.NRGBA{R: 0x18, G: 0x1a, B: 0x2c, A: 0x1f}, // 12%
		inputBg:   color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xf2}, // 95%
		menuBg:    color.NRGBA{R: 0xf6, G: 0xf7, B: 0xfc, A: 0xff},
		// As in dark mode this is the solid dialog/popup panel color: a dark
		// scrim would leave light-mode dialog text (dark foreground)
		// unreadable on a dark panel.
		overlay: color.NRGBA{R: 0xf6, G: 0xf7, B: 0xfc, A: 0xff},
		// Faint as in dark mode (see the note on the dark shadow token).
		shadow: color.NRGBA{R: 0x2e, G: 0x32, B: 0x6e, A: 0x40}, // 25%
		// White, as in dark mode: on a solid violet fill it keeps the label
		// (and icon) clearly readable — the CTA rule from the design system
		// (white text on the accent gradient, both modes).
		onPrimary: color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	}
}

// mix returns a*wa + b*(1-wa).
func mix(a, b color.NRGBA, wa float64) color.NRGBA {
	wb := 1 - wa

	return color.NRGBA{
		R: uint8(float64(a.R)*wa + float64(b.R)*wb),
		G: uint8(float64(a.G)*wa + float64(b.G)*wb),
		B: uint8(float64(a.B)*wa + float64(b.B)*wb),
		A: 0xff,
	}
}

// prismTheme is the DDS "Prism" design system mapped onto Fyne's theme
// interface. It is variant-independent by design: Fyne 2.8 exposes no setter
// for the theme variant, so the mode is owned here (a.mode) and toggled by
// the status-bar button; Color resolves the neutrals from a.mode.
type prismTheme struct {
	mode     mode
	fallback fyne.Theme
}

// newPrismTheme starts in the mode given by the persisted preference
// (client.ThemeDark / client.ThemeLight). An empty or unknown value falls
// back to the mode the desktop prefers (dark when unknown).
func newPrismTheme(persisted string) *prismTheme {
	t := &prismTheme{fallback: theme.DefaultTheme()}

	switch persisted {
	case client.ThemeLight:
		t.mode = modeLight
	case client.ThemeDark:
		t.mode = modeDark
	default:
		if fyne.CurrentApp() != nil {
			if fyne.CurrentApp().Settings().ThemeVariant() == theme.VariantLight {
				t.mode = modeLight
			}
		}
	}

	return t
}

func (t *prismTheme) nd() nd {
	if t.mode == modeLight {
		return nLight()
	}

	return nDark()
}

// Color implements fyne.Theme.
func (t *prismTheme) Color(name fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	n := t.nd()

	switch name {
	case theme.ColorNamePrimary:
		return ddAccent
	case theme.ColorNameForegroundOnPrimary:
		return n.onPrimary
	case theme.ColorNameBackground:
		return n.bg
	case theme.ColorNameButton:
		return n.surface2
	case theme.ColorNameDisabledButton:
		return n.surface
	case theme.ColorNameDisabled:
		return n.textDim
	case theme.ColorNameError:
		return ddSigCoral
	case theme.ColorNameForegroundOnError:
		return color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	case theme.ColorNameFocus:
		return ddAccent
	case theme.ColorNameForeground:
		return n.text
	case theme.ColorNameHeaderBackground:
		return mix(color.NRGBA{R: 0x0e, G: 0x10, B: 0x2a, A: 0xff}, n.bg, 0.5)
	case theme.ColorNameHover:
		return n.hover
	case theme.ColorNameHyperlink:
		return ddSigBlue
	case theme.ColorNameInnerWindowBorder:
		return n.border
	case theme.ColorNameInputBackground:
		return n.inputBg
	case theme.ColorNameInputBorder:
		return n.border
	case theme.ColorNameMenuBackground:
		return n.menuBg
	case theme.ColorNameOverlayBackground:
		return n.overlay
	case theme.ColorNamePlaceHolder:
		return n.textDim
	case theme.ColorNamePressed:
		return n.pressed
	case theme.ColorNameScrollBar:
		return n.border2
	case theme.ColorNameScrollBarBackground:
		return color.NRGBA{}
	case theme.ColorNameSelection:
		return color.NRGBA{R: ddAccent.R, G: ddAccent.G, B: ddAccent.B, A: 0x59} // 35%
	case theme.ColorNameSeparator:
		return n.border
	case theme.ColorNameShadow:
		return n.shadow
	case theme.ColorNameSuccess:
		return ddSigGreen
	case theme.ColorNameForegroundOnSuccess:
		return color.NRGBA{R: 0x0b, G: 0x24, B: 0x18, A: 0xff}
	case theme.ColorNameWarning:
		return ddSigAmber
	case theme.ColorNameForegroundOnWarning:
		return color.NRGBA{R: 0x24, G: 0x1a, B: 0x04, A: 0xff}
	default:
		return t.fallback.Color(name, theme.VariantDark)
	}
}

// --- fonts (bundled Hind + JetBrains Mono, OFL-licensed) --------------------

//go:embed fonts/Hind-Regular.ttf fonts/Hind-Bold.ttf fonts/JetBrainsMono-Regular.ttf fonts/JetBrainsMono-Bold.ttf
var fontFS embed.FS

func fontResource(path, name string) fyne.Resource {
	data, err := fontFS.ReadFile(path)

	if err != nil {
		panic(err) // embedded file is missing at build time; never happens at runtime
	}

	return fyne.NewStaticResource(name, data)
}

var (
	fontHindRegular    = fontResource("fonts/Hind-Regular.ttf", "Hind-Regular.ttf")
	fontHindBold       = fontResource("fonts/Hind-Bold.ttf", "Hind-Bold.ttf")
	fontJetBrainsMono  = fontResource("fonts/JetBrainsMono-Regular.ttf", "JetBrainsMono-Regular.ttf")
	fontJetBrainsMonoB = fontResource("fonts/JetBrainsMono-Bold.ttf", "JetBrainsMono-Bold.ttf")
)

// Font implements fyne.Theme: Hind for sans, JetBrains Mono for monospace.
func (t *prismTheme) Font(s fyne.TextStyle) fyne.Resource {
	if s.Monospace {
		if s.Bold {
			return fontJetBrainsMonoB
		}

		return fontJetBrainsMono
	}

	if s.Bold {
		return fontHindBold
	}

	return fontHindRegular
}

// Icon implements fyne.Theme: Line Awesome SVGs for every known icon name
// (see laThemeIcons in icons.go), the default Fyne icons for the rest. The
// resource is themed (foreground by default) exactly like the default
// theme's, so widgets that re-wrap it in their own color (checkboxes,
// validation icons) still tint it correctly.
func (t *prismTheme) Icon(name fyne.ThemeIconName) fyne.Resource {
	if data, ok := laThemeIcons[name]; ok {
		return theme.NewThemedResource(fyne.NewStaticResource(string(name)+".svg", data))
	}

	return t.fallback.Icon(name)
}

// Size implements fyne.Theme: the DDS radius scale (3px default, 4px cards,
// 2px handled at widget level) plus larger base text and icons than Fyne's
// defaults (14px / 18px), so host:port labels and row icons stay readable.
func (t *prismTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case sizeNameBrandTitle:
		return 24
	case theme.SizeNameText:
		return 16
	case theme.SizeNameHeadingText:
		return 18
	case theme.SizeNameSubHeadingText:
		return 16
	case theme.SizeNameInlineIcon:
		return 20
	case theme.SizeNamePadding:
		return 6
	case theme.SizeNameButtonRadius:
		return 3
	case theme.SizeNameInputRadius:
		return 3
	case theme.SizeNameSelectionRadius:
		return 3
	case theme.SizeNameCardRadius:
		return 4
	case theme.SizeNameDialogRadius:
		return 4
	case theme.SizeNameMenuRadius:
		return 4
	case theme.SizeNamePopupRadius:
		return 4
	case theme.SizeNameInnerWindowRadius:
		return 4
	default:
		return t.fallback.Size(name)
	}
}

// --- the gradient field -----------------------------------------------------

// wash is one radial accent wash of the 5-layer field (the other 4 are the
// 150deg linear base). Geometry per dds-tokens.json: wash anchors
// 12% -8% / 98% 2% / 84% 108% / 2% 94% over a 150deg base; dark alphas
// 0.55 / 0.50 / 0.46 / 0.32, light 0.42 / 0.38 / 0.34 / 0.24.
type wash struct {
	cx, cy float64 // center as a fraction of the image size
	rx, ry float64 // radii as a fraction of the image size
	alpha  float64
	color  color.NRGBA
}

func fieldWashes(m mode) []wash {
	// Dark uses the full token alphas (0.55 / 0.50 / 0.46 / 0.32); light is
	// scaled down proportionally (0.42 / 0.38 / 0.34 / 0.24).
	scale := 1.0

	if m == modeLight {
		scale = 0.42 / 0.55
	}

	return []wash{
		{cx: 0.12, cy: -0.08, rx: 0.72, ry: 0.88, alpha: 0.55 * scale, color: ddAccent},
		{cx: 0.98, cy: 0.02, rx: 0.66, ry: 0.88, alpha: 0.50 * scale, color: ddAccent2},
		{cx: 0.84, cy: 1.08, rx: 0.75, ry: 0.92, alpha: 0.46 * scale, color: ddAccent3},
		{cx: 0.02, cy: 0.94, rx: 0.58, ry: 0.76, alpha: 0.32 * scale, color: ddAccent},
	}
}

// baseStops is the 150deg linear base (stops at 0% / 42% / 72% / 100%).
func baseStops(m mode) [4]color.NRGBA {
	if m == modeLight {
		return [4]color.NRGBA{
			{R: 0xed, G: 0xef, B: 0xf8, A: 0xff},
			{R: 0xe7, G: 0xe8, B: 0xf4, A: 0xff},
			{R: 0xdd, G: 0xe3, B: 0xf0, A: 0xff},
			{R: 0xe9, G: 0xdf, B: 0xf3, A: 0xff},
		}
	}

	return [4]color.NRGBA{
		{R: 0x1c, G: 0x20, B: 0x5c, A: 0xff},
		{R: 0x15, G: 0x17, B: 0x4a, A: 0xff},
		{R: 0x1a, G: 0x11, B: 0x40, A: 0xff},
		{R: 0x22, G: 0x1a, B: 0x4e, A: 0xff},
	}
}

func lerp(a, b color.NRGBA, t float64) color.NRGBA {
	wb := 1 - t

	return color.NRGBA{
		R: uint8(float64(a.R)*wb + float64(b.R)*t),
		G: uint8(float64(a.G)*wb + float64(b.G)*t),
		B: uint8(float64(a.B)*wb + float64(b.B)*t),
		A: 0xff,
	}
}

func baseColor(stops [4]color.NRGBA, t float64) color.NRGBA {
	if t <= 0 {
		return stops[0]
	}

	if t >= 1 {
		return stops[3]
	}

	seg := t * 3

	i := int(seg)

	if i > 2 {
		i = 2
	}

	return lerp(stops[i], stops[i+1], seg-float64(i))
}

// ditherN returns deterministic per-pixel noise (one value per channel,
// each in [-2, +2]) from a cheap integer hash, so the field renders
// identically on every repaint. The per-channel values come from different
// bit ranges of the hash, so the noise is fine-grained rather than a
// correlated luminance shift.
func ditherN(x, y int) (int, int, int) {
	h := uint32(x)*73856093 ^ uint32(y)*19349663
	h ^= h >> 16
	h *= 0x7feb352d
	h ^= h >> 15
	return int(h%5) - 2, int((h>>4)%5) - 2, int((h>>8)%5) - 2
}

func clamp8(v int) uint8 {
	if v < 0 {
		return 0
	}

	if v > 255 {
		return 255
	}

	return uint8(v)
}

// fieldImage renders the 5-layer DDS gradient field (150deg base + 4 radial
// accent washes) at the given pixel size. It is painted once per mode change
// and set as the canvas background (Fyne stretches it to fill the window).
//
// The field is 8-bit while the base ramp only varies by ±20 per channel, so
// without dithering the 1/255 quantization steps show up as wide diagonal
// bands. A deterministic ±2 LSB per-pixel noise breaks the bands apart (the
// same reason CSS gradients render band-free: they resolve per pixel at full
// display size).
func fieldImage(m mode, w, h int) image.Image {
	if w < 16 {
		w = 960
	}

	if h < 16 {
		h = 640
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))

	stops := baseStops(m)
	washes := fieldWashes(m)

	// Direction of a CSS 150deg linear gradient in screen coordinates
	// (y down): (sin 150, -cos 150) = (0.5, 0.866).
	dx, dy := 0.5, math.Cos(math.Pi*150/180)*-1

	cx, cy := float64(w)/2, float64(h)/2
	denom := cx*math.Abs(dx) + cy*math.Abs(dy)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// t in 0..1 along the 150deg axis, centered on the image.
			t := ((float64(x)-cx)*dx+(float64(y)-cy)*dy)/denom + 0.5

			c := baseColor(stops, t)

			for i := range washes {
				wh := washes[i]

				nx := (float64(x) - wh.cx*float64(w)) / (wh.rx * float64(w))
				ny := (float64(y) - wh.cy*float64(h)) / (wh.ry * float64(h))

				d := math.Sqrt(nx*nx + ny*ny)

				// CSS stops the wash at 58% of the ellipse radius.
				a := wh.alpha * (1 - d/0.58)

				if a <= 0 {
					continue
				}

				if a > 1 {
					a = 1
				}

				c = mix(wh.color, c, a)
			}

			// Break up the 8-bit quantization bands (see above).
			nr, ng, nb := ditherN(x, y)

			c.R = clamp8(int(c.R) + nr)
			c.G = clamp8(int(c.G) + ng)
			c.B = clamp8(int(c.B) + nb)

			img.SetNRGBA(x, y, c)
		}
	}

	return img
}
