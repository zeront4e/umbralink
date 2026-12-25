package notify

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeSoundFormats(t *testing.T) {
	cases := []struct {
		file string
		kind string
	}{
		{"tone.wav", soundWAV},
		{"tone.ogg", soundOGG},
		{"tone.mp3", soundMP3},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", tc.file))

			if err != nil {
				t.Fatal(err)
			}

			kind, pcm, err := decodeSound(data)

			if err != nil {
				t.Fatalf("decodeSound: %v", err)
			}

			if kind != tc.kind {
				t.Fatalf("kind = %q, want %q", kind, tc.kind)
			}

			if len(pcm)%4 != 0 {
				t.Fatalf("PCM length %d is not a multiple of 4 bytes", len(pcm))
			}

			// ~0.2 seconds at 44100 Hz stereo 16-bit (MP3 pads frame
			// granularity, so allow a little extra).
			frames := len(pcm) / 4

			if frames < 8000 || frames > 12000 {
				t.Fatalf("decoded %d frames, want roughly 8820", frames)
			}

			maxAbs := 0

			for i := 0; i+1 < len(pcm); i += 2 {
				v := int(int16(binary.LittleEndian.Uint16(pcm[i : i+2])))

				if v < 0 {
					v = -v
				}

				if v > maxAbs {
					maxAbs = v
				}
			}

			if maxAbs == 0 {
				t.Fatal("decoded PCM is silent")
			}
		})
	}
}

func TestDecodeSoundRejectsInvalid(t *testing.T) {
	if _, _, err := decodeSound(nil); err == nil {
		t.Fatal("empty sound accepted")
	}

	if _, _, err := decodeSound([]byte("not a sound")); err == nil {
		t.Fatal("arbitrary bytes accepted")
	}

	if _, _, err := decodeSound(make([]byte, MaxSoundBytes+1)); err == nil {
		t.Fatal("oversized sound accepted")
	}

	// Truncated/invalid WAV.
	bad := append([]byte("RIFF"), make([]byte, 8)...)
	bad = append(bad, []byte("data")...)

	if _, _, err := decodeSound(bad); err == nil {
		t.Fatal("invalid WAV accepted")
	}

	if _, _, err := decodeSound(buildWAV(8000, 1, 16, make([]byte, 8000*2*16))); err == nil {
		t.Fatal("overlong WAV accepted")
	}
}

func TestDecodeWAVPCMFormats(t *testing.T) {
	// Mono 8-bit, 11025 Hz, 0.1s.
	frames := 11025 / 10
	eight := make([]byte, frames)

	for i := range eight {
		eight[i] = 0x80 + byte(i%10)
	}

	kind, pcm, err := decodeSound(buildWAV(11025, 1, 8, eight))

	if err != nil {
		t.Fatalf("8-bit WAV: %v", err)
	}

	if kind != soundWAV {
		t.Fatalf("kind = %q", kind)
	}

	diff := len(pcm)/4 - int(float64(frames)*44100/11025)

	if diff < 0 {
		diff = -diff
	}

	if want := int(float64(frames) * 44100 / 11025); diff > 2 {
		t.Fatalf("decoded %d frames, want ~%d", len(pcm)/4, want)
	}

	// Stereo 24-bit, 48000 Hz, 0.05s.
	frames = 4800
	data := make([]byte, frames*2*3)

	for i := range data {
		data[i] = byte(i)
	}

	if _, pcm, err := decodeSound(buildWAV(48000, 2, 24, data)); err != nil {
		t.Fatalf("24-bit WAV: %v", err)
	} else if len(pcm) == 0 {
		t.Fatal("24-bit WAV decoded to empty PCM")
	}

	// Stereo float32 WAV.
	floatData := make([]byte, frames*2*4)

	for i := 0; i < frames*2; i++ {
		binary.LittleEndian.PutUint32(floatData[i*4:], 0x3f000000) // 0.5
	}

	if _, pcm, err := decodeSound(buildWAVFormat(3, 48000, 2, 32, floatData)); err != nil {
		t.Fatalf("float WAV: %v", err)
	} else if len(pcm) == 0 {
		t.Fatal("float WAV decoded to empty PCM")
	}
}

func buildWAV(rate, channels, bits int, data []byte) []byte {
	return buildWAVFormat(1, rate, channels, bits, data)
}

func buildWAVFormat(format uint16, rate, channels, bits int, data []byte) []byte {
	blockAlign := channels * bits / 8
	byteRate := rate * blockAlign

	var buf bytes.Buffer

	buf.WriteString("RIFF")

	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	buf.WriteString("WAVE")

	buf.WriteString("fmt ")

	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, format)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(rate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(byteRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(blockAlign))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bits))

	buf.WriteString("data")

	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)

	return buf.Bytes()
}

func TestIconValidationAndSilhouette(t *testing.T) {
	if _, err := validateIcon(defaultIconPNG); err != nil {
		t.Fatalf("default icon invalid: %v", err)
	}

	if _, err := validateIcon([]byte("nope")); err == nil {
		t.Fatal("invalid icon accepted")
	}

	// A solid, large opaque image must fail the dimension/bounds checks.
	big := image.NewRGBA(image.Rect(0, 0, MaxIconDimension+1, 1))

	var buf bytes.Buffer

	if err := png.Encode(&buf, big); err != nil {
		t.Fatal(err)
	}

	if _, err := validateIcon(buf.Bytes()); err == nil {
		t.Fatal("oversized icon accepted")
	}

	// A tiny transparent icon produces a valid white silhouette.
	small := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	small.SetNRGBA(4, 4, color.NRGBA{R: 10, G: 20, B: 30, A: 255})

	buf.Reset()

	if err := png.Encode(&buf, small); err != nil {
		t.Fatal(err)
	}

	sil, err := silhouettePNG(buf.Bytes())

	if err != nil {
		t.Fatalf("silhouette: %v", err)
	}

	if _, err := validateIcon(sil); err != nil {
		t.Fatalf("silhouette is not a valid icon: %v", err)
	}

	decoded, err := png.Decode(bytes.NewReader(sil))

	if err != nil {
		t.Fatal(err)
	}

	r, g, b, a := decoded.At(4, 4).RGBA()

	if r>>8 != 0xff || g>>8 != 0xff || b>>8 != 0xff || a>>8 != 0xff {
		t.Fatalf("silhouette pixel = %d,%d,%d,%d", r>>8, g>>8, b>>8, a>>8)
	}

	// An opaque icon falls back to the default mark's silhouette.
	opaque := image.NewNRGBA(image.Rect(0, 0, 8, 8))

	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			opaque.SetNRGBA(x, y, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
		}
	}

	buf.Reset()

	if err := png.Encode(&buf, opaque); err != nil {
		t.Fatal(err)
	}

	opaqueSil, err := silhouettePNG(buf.Bytes())

	if err != nil {
		t.Fatalf("opaque silhouette: %v", err)
	}

	opaqueImg, err := png.Decode(bytes.NewReader(opaqueSil))

	if err != nil {
		t.Fatal(err)
	}

	// The fallback must not be a solid rectangle.
	ob := opaqueImg.Bounds()
	opaquePixels := 0

	for y := ob.Min.Y; y < ob.Max.Y; y++ {
		for x := ob.Min.X; x < ob.Max.X; x++ {
			_, _, _, a := opaqueImg.At(x, y).RGBA()
			if a > 0xf000 {
				opaquePixels++
			}
		}
	}

	if opaquePixels == 0 || opaquePixels == ob.Dx()*ob.Dy() {
		t.Fatalf("fallback silhouette is solid/empty (%d/%d pixels)", opaquePixels, ob.Dx()*ob.Dy())
	}
}

func testNotifier(t *testing.T) (*Notifier, string) {
	t.Helper()

	dir := t.TempDir()
	n := New(Options{WorkDir: dir, Logger: log.New(io.Discard, "", 0)})

	return n, dir
}

func TestPrepareWritesStableCacheFiles(t *testing.T) {
	n, dir := testNotifier(t)

	wav, err := os.ReadFile(filepath.Join("testdata", "tone.wav"))

	if err != nil {
		t.Fatal(err)
	}

	p, err := n.prepare(Request{
		Title:   "  Hello  ",
		Message: "World",
		Sound:   wav,
	})

	if err != nil {
		t.Fatalf("prepare: %v", err)
	}

	if p.title != "Hello" {
		t.Fatalf("title = %q", p.title)
	}

	if _, err := os.Stat(p.iconPath); err != nil {
		t.Fatalf("icon path: %v", err)
	}

	if _, err := os.Stat(p.smallIconPath); err != nil {
		t.Fatalf("small icon path: %v", err)
	}

	if _, err := os.Stat(p.soundPath); err != nil {
		t.Fatalf("sound path: %v", err)
	}

	if filepath.Dir(p.soundPath) != filepath.Join(dir, "sounds") ||
		!strings.HasSuffix(p.soundPath, ".wav") ||
		len(p.soundPCM) == 0 {
		t.Fatalf("unexpected sound path %q or empty PCM", p.soundPath)
	}

	// Preparing the same request again must reuse the same content-addressed
	// paths.
	p2, err := n.prepare(Request{Title: "Hello", Message: "World", Sound: wav})

	if err != nil {
		t.Fatal(err)
	}

	if p2.iconPath != p.iconPath || p2.soundPath != p.soundPath {
		t.Fatal("cache paths are not stable/content-addressed")
	}
}

func TestPrepareValidation(t *testing.T) {
	n, _ := testNotifier(t)

	cases := []struct {
		name string
		req  Request
	}{
		{"empty title", Request{Title: "  "}},
		{"long title", Request{Title: strings.Repeat("x", MaxTitleRunes+1)}},
		{"long message", Request{Title: "t", Message: strings.Repeat("x", MaxMessageRunes+1)}},
		{"bad icon", Request{Title: "t", IconPNG: []byte("not png")}},
		{"bad sound", Request{Title: "t", Sound: []byte("not sound")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := n.prepare(tc.req); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestPruneDir(t *testing.T) {
	dir := t.TempDir()

	for i := 0; i < 5; i++ {
		name := filepath.Join(dir, "f"+string(rune('a'+i))+".png")

		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Distinct mtimes. Newer files have larger indexes.
		if err := os.Chtimes(name, time.Unix(int64(i), 0), time.Unix(int64(i), 0)); err != nil {
			t.Fatal(err)
		}
	}

	pruneDir(dir, 2, ".png")

	entries, err := os.ReadDir(dir)

	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 2 {
		t.Fatalf("kept %d files, want 2", len(entries))
	}
}
