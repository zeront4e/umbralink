package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
	"unicode/utf16"
)

// testdata/binary-manifest.xml is a real binary AndroidManifest.xml as
// produced by the Fyne CLI (targetSdkVersion 29).
func loadManifest(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/binary-manifest.xml")
	if err != nil {
		t.Fatalf("reading testdata: %v", err)
	}
	return b
}

func TestSetTargetSDKRoundTrip(t *testing.T) {
	m := loadManifest(t)
	size := len(m)

	old, err := setTargetSDK(m, 36)
	if err != nil {
		t.Fatalf("first patch: %v", err)
	}
	if old != 29 {
		t.Fatalf("first patch: old value = %d, want 29", old)
	}
	if len(m) != size {
		t.Fatalf("patch changed the manifest size: %d -> %d", size, len(m))
	}

	// Re-parsing the same buffer must now see 36 and patch to 37.
	old, err = setTargetSDK(m, 37)
	if err != nil {
		t.Fatalf("second patch: %v", err)
	}
	if old != 36 {
		t.Fatalf("second patch: old value = %d, want 36", old)
	}
}

func TestSetTargetSDKNotXML(t *testing.T) {
	if _, err := setTargetSDK([]byte("definitely not a binary XML resource"), 36); err == nil {
		t.Fatal("expected an error for non-XML input")
	}
}

// buildStringPoolUTF16 assembles a minimal ResStringPool chunk (UTF-16, no
// styles) from plain strings, for corrupt-manifest tests.
func buildStringPoolUTF16(strings []string) []byte {
	count := len(strings)
	stringsStart := 28 + count*4

	var data []byte
	offsets := make([]uint32, count)

	for i, s := range strings {
		offsets[i] = uint32(len(data))

		u := utf16.Encode([]rune(s))

		var b []byte

		b = append(b, byte(len(u)), byte(len(u)>>8))

		for _, r := range u {
			b = append(b, byte(r), byte(r>>8))
		}

		b = append(b, 0, 0)

		for len(b)%4 != 0 {
			b = append(b, 0)
		}

		data = append(data, b...)
	}

	out := make([]byte, 28+count*4+len(data))
	binary.LittleEndian.PutUint16(out[0:], chunkStringPool)
	binary.LittleEndian.PutUint16(out[2:], 28)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	binary.LittleEndian.PutUint32(out[8:], uint32(count))
	binary.LittleEndian.PutUint32(out[16:], 0) // flags: UTF-16
	binary.LittleEndian.PutUint32(out[20:], uint32(stringsStart))
	for i, o := range offsets {
		binary.LittleEndian.PutUint32(out[28+i*4:], o)
	}
	copy(out[28+count*4:], data)
	return out
}

// buildMiniManifest assembles file header + string pool + chunks into a
// self-consistent binary XML blob, for corrupt-manifest tests.
func buildMiniManifest(pool []byte, chunks ...[]byte) []byte {
	out := make([]byte, 8)
	binary.LittleEndian.PutUint16(out[0:], chunkXMLFile)
	binary.LittleEndian.PutUint16(out[2:], 8)
	out = append(out, pool...)
	for _, c := range chunks {
		out = append(out, c...)
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	return out
}

// TestSetTargetSDKRejectsCorrupt feeds truncated/mutated manifests to the
// chunk walker: every case must return an error, never loop or panic.
func TestSetTargetSDKRejectsCorrupt(t *testing.T) {
	base := loadManifest(t)

	t.Run("zero size chunk", func(t *testing.T) {
		m := bytes.Clone(base)
		// zero the string pool chunk's size field (the first chunk at 8)
		binary.LittleEndian.PutUint32(m[12:], 0)
		if _, err := setTargetSDK(m, 36); err == nil {
			t.Fatal("expected an error for a zero-size chunk")
		}
	})

	t.Run("huge string count", func(t *testing.T) {
		m := bytes.Clone(base)
		// claim 2^31-1 strings in the first chunk
		binary.LittleEndian.PutUint32(m[16:], 0x7FFFFFFF)
		if _, err := setTargetSDK(m, 36); err == nil {
			t.Fatal("expected an error for an out-of-range string count")
		}
	})

	t.Run("truncated file", func(t *testing.T) {
		m := base[:len(base)-50]
		if _, err := setTargetSDK(m, 36); err == nil {
			t.Fatal("expected an error for a truncated file")
		}
	})

	t.Run("attribute count overflow", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"", "uses-sdk", "targetSdkVersion"})

		// the header claims three attributes, but the chunk only carries
		// one record: the walk must stop with an error, not run on
		hdr := make([]byte, 36)
		binary.LittleEndian.PutUint16(hdr[0:], chunkElemStart)
		binary.LittleEndian.PutUint16(hdr[2:], 16)
		binary.LittleEndian.PutUint32(hdr[8:], 1)           // lineNumber
		binary.LittleEndian.PutUint32(hdr[16:], 0xFFFFFFFF) // ns
		binary.LittleEndian.PutUint32(hdr[20:], 1)          // name = "uses-sdk"
		binary.LittleEndian.PutUint16(hdr[26:], 20)         // attributeSize
		binary.LittleEndian.PutUint16(hdr[28:], 3)          // attributeCount
		rec := make([]byte, 20)
		binary.LittleEndian.PutUint16(rec[12:], 8)
		rec[15] = valueTypeIntDec

		elem := append(hdr, rec...)
		binary.LittleEndian.PutUint32(elem[4:], uint32(len(elem)))

		m := buildMiniManifest(pool, elem)

		if _, err := setTargetSDK(m, 36); err == nil {
			t.Fatal("expected an error when the attribute count overruns the element")
		}
	})

	t.Run("element chunk too small", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"", "uses-sdk"})

		elem := make([]byte, 16)
		binary.LittleEndian.PutUint16(elem[0:], chunkElemStart)
		binary.LittleEndian.PutUint16(elem[2:], 16)
		binary.LittleEndian.PutUint32(elem[4:], 16)

		m := buildMiniManifest(pool, elem)

		if _, err := setTargetSDK(m, 36); err == nil {
			t.Fatal("expected an error for a truncated element chunk")
		}
	})
}

func TestSetTargetSDKMissingAttribute(t *testing.T) {
	m := loadManifest(t)
	// Flip the targetSdkVersion typed-value type byte (int-dec 0x10) to a
	// string (0x03) so the value can no longer be rewritten as an int.
	// The attribute's type byte sits 15 bytes after the attribute's start;
	// locate it by patching to a sentinel and diffing.
	orig := bytes.Clone(m)
	if _, err := setTargetSDK(m, 36); err != nil {
		t.Fatalf("patching sentinel: %v", err)
	}
	for i := range m {
		if m[i] != orig[i] {
			// i+1..i+3 are the int value; i-1 is the type byte.
			m[i-1] = 0x03
			if _, err := setTargetSDK(m, 36); err == nil {
				t.Fatal("expected an error for a non-int targetSdkVersion")
			}
			return
		}
	}
	t.Fatal("sentinel patch changed no bytes")
}
