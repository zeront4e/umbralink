package main

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

// buildStringPoolUTF16 assembles a minimal ResStringPool chunk (UTF-16, no
// styles) from plain strings, for the manifest builder and corrupt tests.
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

// buildResourceMap assembles a resource-map chunk with n zero entries.
func buildResourceMap(entries int) []byte {
	out := make([]byte, 8+entries*4)
	binary.LittleEndian.PutUint16(out[0:], chunkResourceMap)
	binary.LittleEndian.PutUint16(out[2:], 8)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	return out
}

// buildElemStart assembles a start-element chunk: nameIdx names the element,
// one attribute with name attrNameIdx (typed value: a string).
func buildElemStart(nameIdx, attrNameIdx int) []byte {
	out := make([]byte, 36+20)
	binary.LittleEndian.PutUint16(out[0:], chunkElemStart)
	binary.LittleEndian.PutUint16(out[2:], 16)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	binary.LittleEndian.PutUint32(out[8:], 1)           // lineNumber
	binary.LittleEndian.PutUint32(out[16:], 0xFFFFFFFF) // ns
	binary.LittleEndian.PutUint32(out[20:], uint32(nameIdx))
	binary.LittleEndian.PutUint16(out[26:], 20) // attributeSize
	binary.LittleEndian.PutUint16(out[28:], 1)  // attributeCount
	a := out[36:]
	binary.LittleEndian.PutUint32(a[0:], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(a[4:], uint32(attrNameIdx))
	binary.LittleEndian.PutUint32(a[8:], 0xFFFFFFFF)
	binary.LittleEndian.PutUint16(a[12:], 8)
	a[15] = 0x03 // type: string
	return out
}

// buildTestManifest assembles a minimal binary manifest: a <manifest> root,
// one <service package="..."> element without foregroundServiceType, and one
// <application package="..."> element without usesCleartextTraffic.
func buildTestManifest() []byte {
	names := []string{"", "manifest", "service", androidNSURI, "package", "application"}
	pool := buildStringPoolUTF16(names)
	rm := buildResourceMap(len(names))
	e1 := buildElemStart(1, 0) // <manifest>
	e2 := buildElemStart(2, 4) // <service package="...">
	e3 := buildElemStart(5, 4) // <application package="...">

	out := make([]byte, 8)
	binary.LittleEndian.PutUint16(out[0:], chunkXMLFile)
	binary.LittleEndian.PutUint16(out[2:], 8)
	out = append(out, pool...)
	out = append(out, rm...)
	out = append(out, e1...)
	out = append(out, e2...)
	out = append(out, e3...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	return out
}

// elemAttrs returns the attributes of the first element named elemName in a
// patched manifest, as (pool name, typed-value type, typed-value) triples.
func elemAttrs(t *testing.T, m []byte, elemName string) [][3]any {
	t.Helper()
	poolSize := int(binary.LittleEndian.Uint32(m[12:]))
	pool, err := parseStringPool(m[8 : 8+poolSize])
	if err != nil {
		t.Fatalf("parse pool: %v", err)
	}
	size := int(binary.LittleEndian.Uint32(m[4:]))
	for p := 8 + poolSize; p < size; {
		csz := int(binary.LittleEndian.Uint32(m[p+4:]))
		if binary.LittleEndian.Uint16(m[p:]) == chunkElemStart {
			name := int(binary.LittleEndian.Uint32(m[p+20:]))
			if name < len(pool.strings) && pool.strings[name] == elemName {
				attrSize := int(binary.LittleEndian.Uint16(m[p+26:]))
				attrCount := int(binary.LittleEndian.Uint16(m[p+28:]))
				var attrs [][3]any
				for i := 0; i < attrCount; i++ {
					a := m[p+36+i*attrSize:]
					idx := int(binary.LittleEndian.Uint32(a[4:]))
					nm := "<oob>"
					if idx < len(pool.strings) {
						nm = pool.strings[idx]
					}
					attrs = append(attrs, [3]any{nm, a[15], binary.LittleEndian.Uint32(a[16:])})
				}
				return attrs
			}
		}
		p += csz
	}
	t.Fatalf("element <%s> not found", elemName)
	return nil
}

func TestPatchManifestAddsAttribute(t *testing.T) {
	m := buildTestManifest()

	newM, summary, err := patchManifest(m, false)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if summary == "no change" {
		t.Fatal("expected the service to be patched")
	}
	if !strings.Contains(summary, "foregroundServiceType") {
		t.Fatalf("unexpected summary: %s", summary)
	}
	if len(newM) <= len(m) {
		t.Fatal("the patched manifest must be larger (attribute added)")
	}

	// Patching the result again must report "no change" (idempotent).
	if _, summary2, err := patchManifest(newM, false); err != nil {
		t.Fatalf("re-patch: %v", err)
	} else if summary2 != "no change" {
		t.Fatalf("re-patch summary = %q, want %q", summary2, "no change")
	}
}

func TestPatchManifestAddsBothAttributes(t *testing.T) {
	m := buildTestManifest()

	newM, summary, err := patchManifest(m, false)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if !strings.Contains(summary, "foregroundServiceType") || !strings.Contains(summary, "usesCleartextTraffic") {
		t.Fatalf("summary should name both injections: %s", summary)
	}

	svc := elemAttrs(t, newM, "service")
	if len(svc) != 2 {
		t.Fatalf("service attrs = %v, want 2 (package + foregroundServiceType)", svc)
	}
	if svc[1][0] != "foregroundServiceType" || svc[1][1] != byte(valueTypeIntHex) || svc[1][2] != uint32(fgsTypeSpecialUse) {
		t.Fatalf("service attr = %v, want foregroundServiceType INT_HEX %x", svc[1], fgsTypeSpecialUse)
	}

	app := elemAttrs(t, newM, "application")
	if len(app) != 2 {
		t.Fatalf("application attrs = %v, want 2 (package + usesCleartextTraffic)", app)
	}
	if app[1][0] != "usesCleartextTraffic" || app[1][1] != byte(valueTypeIntBool) || app[1][2] != uint32(0) {
		t.Fatalf("application attr = %v, want usesCleartextTraffic INT_BOOL 0 (false)", app[1])
	}

	// The resource map must resolve both new pool indices to their IDs.
	poolSize := int(binary.LittleEndian.Uint32(newM[12:]))
	pool, err := parseStringPool(newM[8 : 8+poolSize])
	if err != nil {
		t.Fatalf("parse pool: %v", err)
	}
	rmOff := 8 + poolSize
	rm, err := parseResourceMap(newM[rmOff:])
	if err != nil {
		t.Fatalf("parse resource map: %v", err)
	}
	for _, want := range []struct {
		name string
		id   uint32
	}{
		{"foregroundServiceType", attrForegroundService},
		{"usesCleartextTraffic", attrUsesCleartextTraffic},
	} {
		idx := -1
		for i, s := range pool.strings {
			if s == want.name {
				idx = i
			}
		}
		if idx < 0 || idx >= len(rm.entries) || rm.entries[idx] != want.id {
			t.Fatalf("resource map[%s] = %v, want %x (idx %d, map %v)", want.name, idx, want.id, idx, rm.entries)
		}
	}
}

// TestPatchManifestRejectsCorrupt feeds truncated/mutated manifests to the
// chunk walker: every case must return an error, never loop or panic.
func TestPatchManifestRejectsCorrupt(t *testing.T) {
	m := buildTestManifest()

	t.Run("zero size chunk", func(t *testing.T) {
		mut := bytes.Clone(m)
		// zero the string pool chunk's size field (the first chunk at 8)
		binary.LittleEndian.PutUint32(mut[12:], 0)
		if _, _, err := patchManifest(mut, false); err == nil {
			t.Fatal("expected an error for a zero-size chunk")
		}
	})

	t.Run("truncated file", func(t *testing.T) {
		if _, _, err := patchManifest(m[:len(m)-10], false); err == nil {
			t.Fatal("expected an error for a truncated file")
		}
	})

	t.Run("element chunk too small", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"", "manifest", "service"})
		elem := make([]byte, 16)
		binary.LittleEndian.PutUint16(elem[0:], chunkElemStart)
		binary.LittleEndian.PutUint16(elem[2:], 16)
		binary.LittleEndian.PutUint32(elem[4:], 16)

		out := make([]byte, 8)
		binary.LittleEndian.PutUint16(out[0:], chunkXMLFile)
		binary.LittleEndian.PutUint16(out[2:], 8)
		out = append(out, pool...)
		out = append(out, elem...)
		binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))

		if _, _, err := patchManifest(out, false); err == nil {
			t.Fatal("expected an error for a truncated element chunk")
		}
	})

	t.Run("resource map entry count overruns chunk", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"", "manifest", "service", androidNSURI})
		rm := buildResourceMap(1)
		// claim 5 entries while the chunk only carries 1
		binary.LittleEndian.PutUint32(rm[4:], 8+5*4)
		e1 := buildElemStart(2, 0) // the "service" element

		out := make([]byte, 8)
		binary.LittleEndian.PutUint16(out[0:], chunkXMLFile)
		binary.LittleEndian.PutUint16(out[2:], 8)
		out = append(out, pool...)
		out = append(out, rm...)
		out = append(out, e1...)
		binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))

		if _, _, err := patchManifest(out, false); err == nil {
			t.Fatal("expected an error for a resource map that overruns its chunk")
		}
	})
}

func TestParseResourceMapBounds(t *testing.T) {
	t.Run("negative entry count", func(t *testing.T) {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint16(b[0:], chunkResourceMap)
		binary.LittleEndian.PutUint16(b[2:], 8)
		binary.LittleEndian.PutUint32(b[4:], 4) // size < header → n < 0
		if _, err := parseResourceMap(b); err == nil {
			t.Fatal("expected an error for a negative entry count")
		}
	})

	t.Run("chunk shorter than the header", func(t *testing.T) {
		if _, err := parseResourceMap([]byte{0x80, 0x01, 0x08, 0x00, 0x04}); err == nil {
			t.Fatal("expected an error for a headerless chunk")
		}
	})

	t.Run("entry count overruns the chunk", func(t *testing.T) {
		b := make([]byte, 16) // room for 2 entries
		binary.LittleEndian.PutUint16(b[0:], chunkResourceMap)
		binary.LittleEndian.PutUint16(b[2:], 8)
		binary.LittleEndian.PutUint32(b[4:], 8+6*4) // claim 6 entries
		if _, err := parseResourceMap(b); err == nil {
			t.Fatal("expected an error when the entry count overruns the chunk")
		}
	})
}

func TestParseStringPoolBounds(t *testing.T) {
	t.Run("data offset out of range", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"x"})
		binary.LittleEndian.PutUint32(pool[20:], 0xFFFFFFF0)
		if _, err := parseStringPool(pool); err == nil {
			t.Fatal("expected an error for an out-of-range data offset")
		}
	})

	t.Run("string count overruns the chunk", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"x"})
		binary.LittleEndian.PutUint32(pool[8:], 0x7FFFFFFF)
		if _, err := parseStringPool(pool); err == nil {
			t.Fatal("expected an error for an out-of-range string count")
		}
	})

	t.Run("chunk shorter than the header", func(t *testing.T) {
		pool := buildStringPoolUTF16([]string{"x"})
		if _, err := parseStringPool(pool[:20]); err == nil {
			t.Fatal("expected an error for a truncated string pool")
		}
	})
}
