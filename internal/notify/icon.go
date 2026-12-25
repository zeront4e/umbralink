package notify

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

// defaultNotificationIconPNG is the built-in fallback status-bar silhouette:
// a transparent PNG with a white bell, so an icon-less notification never
// becomes a solid white rectangle on Android.
//
//go:embed assets/notification-icon.png
var defaultNotificationIconPNG []byte

// Icon limits mirror the service-icon bounds used elsewhere in the project.
const (
	// MaxIconBytes bounds the raw PNG icon payload.
	MaxIconBytes = 256 << 10
	// MaxIconDimension is the largest accepted icon width or height.
	MaxIconDimension = 512
	// MaxIconPixels bounds width*height in addition to the per-dimension cap.
	MaxIconPixels = MaxIconDimension * MaxIconDimension
)

// ValidateIconPNG checks that data is a valid PNG icon within the notification
// size and dimension limits.
func ValidateIconPNG(data []byte) error {
	_, err := validateIcon(data)
	return err
}

// validateIcon decodes and bounds-checks a PNG icon. It returns the original
// bytes when valid.
func validateIcon(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("icon is empty")
	}

	if len(data) > MaxIconBytes {
		return nil, fmt.Errorf("icon too large (%d > %d bytes)", len(data), MaxIconBytes)
	}

	cfg, err := png.DecodeConfig(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("icon must be a PNG: %w", err)
	}

	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > MaxIconDimension || cfg.Height > MaxIconDimension ||
		cfg.Width*cfg.Height > MaxIconPixels {
		return nil, fmt.Errorf("icon dimensions %dx%d exceed %dx%d",
			cfg.Width, cfg.Height, MaxIconDimension, MaxIconDimension)
	}

	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("icon must be a valid PNG: %w", err)
	}

	return data, nil
}

// silhouettePNG turns a PNG into a white-on-transparent mask suitable for
// Android's status-bar small notification icon. Transparent icons use their
// alpha channel directly. Opaque icons are keyed against their border
// background colour so a logo on a solid background still becomes a proper
// silhouette. When that is not possible (uniform/complex image) the built-in
// bell silhouette is used instead of a solid white block.
func silhouettePNG(data []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("decode icon: %w", err)
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()

	if w <= 0 || h <= 0 {
		return nil, errors.New("icon has no pixels")
	}

	transparent := 0

	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()

			if a < 0xf000 {
				transparent++
			}
		}
	}

	total := w * h
	out := image.NewNRGBA(image.Rect(0, 0, w, h))

	if transparent*100 >= total { // at least 1% transparent pixels: use alpha mask
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				_, _, _, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				out.SetNRGBA(x, y, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: uint8(a >> 8)})
			}
		}
	} else if !keyOpaqueIcon(img, out) {
		return append([]byte(nil), defaultNotificationIconPNG...), nil
	}

	var buf bytes.Buffer

	if err := png.Encode(&buf, out); err != nil {
		return nil, fmt.Errorf("encode icon silhouette: %w", err)
	}

	return buf.Bytes(), nil
}

// keyOpaqueIcon builds a white mask from an opaque icon by selecting pixels
// that differ from the average border (background) colour. It returns false
// when the image has no usable foreground/background separation.
func keyOpaqueIcon(img image.Image, out *image.NRGBA) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()

	var sr, sg, sb, n int

	add := func(x, y int) {
		r, g, bl, _ := img.At(x, y).RGBA()
		sr += int(r >> 8)
		sg += int(g >> 8)
		sb += int(bl >> 8)
		n++
	}

	for x := b.Min.X; x < b.Max.X; x++ {
		add(x, b.Min.Y)
		add(x, b.Max.Y-1)
	}

	for y := b.Min.Y + 1; y < b.Max.Y-1; y++ {
		add(b.Min.X, y)
		add(b.Max.X-1, y)
	}

	bgR, bgG, bgB := sr/n, sg/n, sb/n

	diffs := make([]int, w*h)
	maxDiff := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			dr, dg, db := int(r>>8)-bgR, int(g>>8)-bgG, int(bl>>8)-bgB
			d := absInt(dr) + absInt(dg) + absInt(db)

			diffs[y*w+x] = d

			if d > maxDiff {
				maxDiff = d
			}
		}
	}

	if maxDiff < 45 {
		return false
	}

	threshold := maxDiff * 45 / 100

	if threshold < 45 {
		threshold = 45
	}

	count := 0

	for _, d := range diffs {
		if d > threshold {
			count++
		}
	}

	// Too complex (nearly everything selected) or nothing clearly selected.
	if count*100 < total(w, h)*2 || count*100 > total(w, h)*75 {
		return false
	}

	for i, d := range diffs {
		if d > threshold {
			x, y := i%w, i/w
			out.SetNRGBA(x, y, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
		}
	}

	return true
}

func total(w, h int) int { return w * h }

func absInt(v int) int {
	if v < 0 {
		return -v
	}

	return v
}
