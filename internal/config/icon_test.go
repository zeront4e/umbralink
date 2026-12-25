package config

import (
	"bytes"
	"encoding/base64"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"
)

func TestNormalizeIconScalesAndEncodesPNG(t *testing.T) {
	// A 1024x512 JPEG (2:1) scales to 512x256 PNG.
	img := image.NewRGBA(image.Rect(0, 0, 1024, 512))

	for y := 0; y < 512; y++ {
		for x := 0; x < 1024; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}

	var jpg bytes.Buffer

	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}

	out, err := NormalizeIcon(jpg.Bytes())

	if err != nil {
		t.Fatalf("NormalizeIcon: %v", err)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))

	if err != nil || format != "png" {
		t.Fatalf("normalized format=%q err=%v", format, err)
	}

	if cfg.Width != 512 || cfg.Height != 256 {
		t.Fatalf("normalized dims = %dx%d, want 512x256", cfg.Width, cfg.Height)
	}

	b64 := base64.StdEncoding.EncodeToString(out)

	if err := ValidateIcon(b64); err != nil {
		t.Fatalf("normalized icon rejected: %v", err)
	}

	norm, err := NormalizeIconBase64(b64)

	if err != nil || norm == "" {
		t.Fatalf("NormalizeIconBase64: %q err=%v", norm, err)
	}
}

func TestNormalizeIconRejectsOversizeAndBombs(t *testing.T) {
	if _, err := NormalizeIcon(make([]byte, MaxIconSourceBytes+1)); err == nil {
		t.Fatal("oversized source accepted")
	}

	// Tiny compressed header claiming huge dimensions.
	big := image.NewRGBA(image.Rect(0, 0, 5000, 5000))

	var buf bytes.Buffer

	if err := png.Encode(&buf, big); err != nil {
		t.Fatal(err)
	}

	if _, err := NormalizeIcon(buf.Bytes()); err == nil {
		t.Fatal("oversized dimensions accepted")
	}
}

func TestDownscalePNGFitsTighterBudget(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 512, 512))
	rng := rand.New(rand.NewSource(1))

	for i := range img.Pix {
		img.Pix[i] = byte(rng.Intn(256))
	}

	var buf bytes.Buffer

	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	limit := 64 << 10

	out, err := DownscalePNG(buf.Bytes(), limit)

	if err != nil {
		t.Fatalf("DownscalePNG: %v", err)
	}

	if len(out) > limit {
		t.Fatalf("downscaled PNG is %d bytes > %d", len(out), limit)
	}

	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("downscaled output is not a PNG: %v", err)
	}
}

// TestDownscalePNGRejectsHeaderBomb proves DownscalePNG checks the PNG header
// dimensions before png.Decode allocates pixel memory.
func TestDownscalePNGRejectsHeaderBomb(t *testing.T) {
	// Start with a valid tiny PNG, then patch IHDR dimensions to 30000x30000
	// and fix the chunk CRC so DecodeConfig accepts the header.
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{A: 255})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	data := append([]byte(nil), buf.Bytes()...)
	if len(data) < 33 {
		t.Fatal("unexpected PNG size")
	}

	data[16], data[17], data[18], data[19] = 0, 0, 0x75, 0x30 // width 30000
	data[20], data[21], data[22], data[23] = 0, 0, 0x75, 0x30 // height 30000

	sum := crc32.ChecksumIEEE(data[12:29])
	data[29] = byte(sum >> 24)
	data[30] = byte(sum >> 16)
	data[31] = byte(sum >> 8)
	data[32] = byte(sum)

	if _, err := DownscalePNG(data, MaxIconBytes); err == nil {
		t.Fatal("DownscalePNG accepted a 30000x30000 header bomb")
	}
}
