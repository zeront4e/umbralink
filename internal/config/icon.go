package config

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Service icon limits. Icons are base64 PNGs that the server copies into the
// topology it broadcasts to every client, where the GUI hands them to an
// image decoder. The dimensions (not just the encoded size) are bounded so a
// tiny compressed image cannot expand into gigabytes of pixel memory on every
// connected client.
const (
	// MaxIconDimension is the largest accepted icon width or height.
	MaxIconDimension = 512
	// MaxIconPixels bounds width*height in addition to the per-dimension cap.
	MaxIconPixels = MaxIconDimension * MaxIconDimension
	// MaxIconSourceBytes bounds a source image accepted by the icon picker or
	// normalizer (1.5 MiB raw bytes), before scaling/re-encoding.
	MaxIconSourceBytes = 1536 << 10
	// MaxIconBytes bounds the base64 icon payload per service (1.5 MiB).
	MaxIconBytes = 1536 << 10
	// MaxIconSourceDimension and MaxIconSourcePixels bound source images
	// before full decode so a small compressed decompression bomb cannot
	// exhaust memory during normalization.
	MaxIconSourceDimension = 8192
	MaxIconSourcePixels    = 16 << 20
)

// ValidateIcon checks that a base64 service icon is a PNG within the size and
// dimension limits. An empty icon is valid (icons are optional). It is
// exported so announced services are checked with the same rules as
// configured ones.
func ValidateIcon(b64 string) error {
	if b64 == "" {
		return nil
	}

	if len(b64) > MaxIconBytes {
		return fmt.Errorf("icon too large (%d > %d bytes)", len(b64), MaxIconBytes)
	}

	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))

	if err != nil {
		return fmt.Errorf("icon is not valid base64: %w", err)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))

	if err != nil {
		return fmt.Errorf("icon is not a valid PNG: %w", err)
	}

	if format != "png" {
		return fmt.Errorf("icon is not a PNG (got %s)", format)
	}

	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("icon has invalid dimensions %dx%d", cfg.Width, cfg.Height)
	}

	// Check the dimensions before multiplying so the product cannot overflow.
	if cfg.Width > MaxIconDimension || cfg.Height > MaxIconDimension ||
		cfg.Width*cfg.Height > MaxIconPixels {
		return fmt.Errorf("icon dimensions %dx%d exceed the %dx%d limit",
			cfg.Width, cfg.Height, MaxIconDimension, MaxIconDimension)
	}

	return nil
}

// NormalizeIcon decodes a source image (PNG, JPEG, GIF or WebP) up to
// MaxIconSourceBytes and returns a normalized PNG scaled down to fit within
// MaxIconDimension x MaxIconDimension (aspect ratio preserved). The resulting
// PNG must fit the MaxIconBytes base64 limit. Source dimensions are checked
// before the full decode to guard against decompression bombs.
func NormalizeIcon(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("icon is empty")
	}

	if len(data) > MaxIconSourceBytes {
		return nil, fmt.Errorf("icon source too large (%d > %d bytes)", len(data), MaxIconSourceBytes)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("icon is not a readable image: %w", err)
	}

	// Only the documented source formats are accepted. GUI builds register
	// additional decoders (TIFF/BMP) through other packages. An explicit
	// allow-list keeps untrusted announcement/icon input off those decoders.
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return nil, fmt.Errorf("icon format %q is not supported (want PNG, JPEG, GIF or WebP)", format)
	}

	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("icon has invalid dimensions %dx%d", cfg.Width, cfg.Height)
	}

	if cfg.Width > MaxIconSourceDimension || cfg.Height > MaxIconSourceDimension ||
		cfg.Width*cfg.Height > MaxIconSourcePixels {
		return nil, fmt.Errorf("icon dimensions %dx%d exceed the %dx%d source limit",
			cfg.Width, cfg.Height, MaxIconSourceDimension, MaxIconSourceDimension)
	}

	src, _, err := image.Decode(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("icon could not be decoded: %w", err)
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	var img image.Image = src

	if w > MaxIconDimension || h > MaxIconDimension {
		scale := math.Min(float64(MaxIconDimension)/float64(w), float64(MaxIconDimension)/float64(h))
		nw := int(math.Round(float64(w) * scale))
		nh := int(math.Round(float64(h) * scale))

		if nw < 1 {
			nw = 1
		}

		if nh < 1 {
			nh = 1
		}

		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
		img = dst
	}

	var buf bytes.Buffer

	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("icon could not be encoded: %w", err)
	}

	if base64.StdEncoding.EncodedLen(buf.Len()) > MaxIconBytes {
		return nil, fmt.Errorf("icon too large after scaling (base64 > %d bytes)", MaxIconBytes)
	}

	return buf.Bytes(), nil
}

// DownscalePNG decodes a PNG and, when it exceeds maxBytes as a PNG payload or
// the icon dimension limit, scales it down until it fits maxBytes. It is used
// for secondary consumers with tighter limits (e.g. OS notification icons).
func DownscalePNG(data []byte, maxBytes int) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("icon is empty")
	}

	if len(data) > MaxIconSourceBytes {
		return nil, fmt.Errorf("icon source too large (%d > %d bytes)", len(data), MaxIconSourceBytes)
	}

	// Check the header dimensions before the full decode: a tiny compressed
	// PNG can declare enormous dimensions and would otherwise allocate
	// gigabytes inside png.Decode.
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("icon is not a readable image: %w", err)
	}

	if format != "png" {
		return nil, fmt.Errorf("icon is not a PNG (got %s)", format)
	}

	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > MaxIconSourceDimension || cfg.Height > MaxIconSourceDimension ||
		cfg.Width*cfg.Height > MaxIconSourcePixels {
		return nil, fmt.Errorf("icon dimensions %dx%d exceed the source limit", cfg.Width, cfg.Height)
	}

	src, err := png.Decode(bytes.NewReader(data))

	if err != nil {
		return nil, fmt.Errorf("icon is not a valid PNG: %w", err)
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	if w <= MaxIconDimension && h <= MaxIconDimension && len(data) <= maxBytes && len(data) <= MaxIconSourceBytes {
		return data, nil
	}

	dim := MaxIconDimension

	if w > dim || h > dim {
		scale := math.Min(float64(dim)/float64(w), float64(dim)/float64(h))
		dim = max(1, int(math.Round(float64(max(w, h))*scale)))
	} else {
		dim = max(w, h)
	}

	for attempt := 0; attempt < 12; attempt++ {
		scale := math.Min(float64(dim)/float64(w), float64(dim)/float64(h))

		if scale > 1 {
			scale = 1
		}

		nw := max(1, int(math.Round(float64(w)*scale)))
		nh := max(1, int(math.Round(float64(h)*scale)))

		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)

		var buf bytes.Buffer

		if err := png.Encode(&buf, dst); err != nil {
			return nil, fmt.Errorf("icon could not be encoded: %w", err)
		}

		if buf.Len() <= maxBytes {
			return buf.Bytes(), nil
		}

		if dim <= 16 {
			break
		}

		dim = max(16, int(float64(dim)*0.75))
	}

	return nil, fmt.Errorf("icon could not be scaled below %d bytes", maxBytes)
}

// NormalizeIconBase64 decodes, normalizes and re-encodes a base64 source
// image. An empty input stays empty.
func NormalizeIconBase64(b64 string) (string, error) {
	b64 = strings.TrimSpace(b64)

	if b64 == "" {
		return "", nil
	}

	if len(b64) > base64.StdEncoding.EncodedLen(MaxIconSourceBytes) {
		return "", fmt.Errorf("icon too large (%d > %d bytes)", len(b64),
			base64.StdEncoding.EncodedLen(MaxIconSourceBytes))
	}

	data, err := base64.StdEncoding.DecodeString(b64)

	if err != nil {
		return "", fmt.Errorf("icon is not valid base64: %w", err)
	}

	pngData, err := NormalizeIcon(data)

	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(pngData), nil
}
