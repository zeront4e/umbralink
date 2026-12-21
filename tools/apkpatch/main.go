// Command apkpatch post-processes the APK produced by the Fyne CLI for the
// umbralink Android build.
//
// The Fyne CLI has no option for the targetSdkVersion of non-release builds
// (it is hardcoded to 29), which on newer devices makes Android warn that the
// app was built for an old version of Android. This tool rewrites the APK:
//
//  1. it drops the stale v1 (JAR) signature (META-INF/*), so the APK can be
//     re-signed afterwards,
//  2. it sets <uses-sdk android:targetSdkVersion> in the binary
//     AndroidManifest.xml to the requested value (the 4-byte int typed value
//     is rewritten in place, so the entry size and every other zip offset are
//     unchanged), and
//  3. it rewrites the APK preserving entry order, the stored/uncompressed
//     method, and the 4-byte alignment padding, so zipalign + apksigner can
//     finalize it.
//
// Usage:
//
//	apkpatch -target 36 in.apk           # patch in place
//	apkpatch -target 36 -o out.apk in.apk
package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

func main() {
	target := flag.Int("target", 0, "targetSdkVersion to set (required, > 0)")
	out := flag.String("o", "", "output APK (default: patch in place)")
	flag.Parse()

	if *target <= 0 || flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: apkpatch -target N in.apk [-o out.apk]")
		os.Exit(2)
	}
	in := flag.Arg(0)
	if *out == "" {
		*out = in
	}

	data, err := os.ReadFile(in)
	if err != nil {
		die(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		die(fmt.Errorf("reading %s: %w", in, err))
	}

	tmp, err := os.CreateTemp(filepath.Dir(*out), ".apkpatch-*.tmp")
	if err != nil {
		die(err)
	}
	cleanup := func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}

	var (
		kept, dropped int
		patched       bool
	)
	zw := zip.NewWriter(tmp)
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "META-INF/") {
			dropped++
			continue
		}
		rc, err := f.Open()
		if err != nil {
			cleanup()
			die(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			cleanup()
			die(err)
		}
		if f.Name == "AndroidManifest.xml" {
			old, err := setTargetSDK(content, *target)
			if err != nil {
				cleanup()
				die(err)
			}
			fmt.Printf("AndroidManifest.xml: targetSdkVersion %d -> %d\n", old, *target)
			patched = true
		}
		hdr := f.FileHeader
		// Drop the original extra field: the source APK packs 4-byte
		// alignment padding in it as raw zero bytes, which does not round-trip
		// through the zip writer. Alignment is re-established by the
		// subsequent zipalign pass; only the stored/deflate method is
		// preserved (the .so and .dex must stay uncompressed).
		hdr.Extra = nil
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			cleanup()
			die(err)
		}
		if _, err := w.Write(content); err != nil {
			cleanup()
			die(err)
		}
		kept++
	}
	if err := zw.Close(); err != nil {
		cleanup()
		die(err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		die(err)
	}
	if err := os.Rename(tmp.Name(), *out); err != nil {
		cleanup()
		die(err)
	}
	if !patched {
		fmt.Fprintln(os.Stderr, "apkpatch: warning: AndroidManifest.xml not found in APK")
	}
	fmt.Printf("entries: %d kept, %d dropped (META-INF)\n", kept, dropped)
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "apkpatch:", err)
	os.Exit(1)
}

// Binary XML (ResXMLTree) chunk types and typed-value types.
const (
	chunkStringPool = 0x0001
	chunkXMLFile    = 0x0003
	chunkElemStart  = 0x0102

	valueTypeIntDec = 0x10
)

func u16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }
func u32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

// setTargetSDK rewrites the android:targetSdkVersion attribute of the
// <uses-sdk> element in a binary AndroidManifest.xml, in place (the value
// stays within its existing 4-byte typed-value field). It returns the old
// value.
func setTargetSDK(m []byte, newTarget int) (int, error) {
	if len(m) < 8 || u16(m, 0) != chunkXMLFile {
		return 0, fmt.Errorf("not a binary XML resource (missing ResXML header)")
	}
	size := int(u32(m, 4))
	if size != len(m) {
		return 0, fmt.Errorf("size mismatch: header says %d bytes, got %d", size, len(m))
	}

	var pool []string
	p := 8
	for p < size {
		if p+8 > size {
			return 0, fmt.Errorf("truncated chunk header at offset %d", p)
		}
		typ, csz := u16(m, p), int(u32(m, p+4))
		// A chunk must at least carry its own header; a smaller size would
		// not advance the walk (infinite loop) on a corrupt file.
		if csz < 8 {
			return 0, fmt.Errorf("chunk at offset %d has invalid size %d", p, csz)
		}
		if p+csz > size {
			return 0, fmt.Errorf("chunk at offset %d overruns the file", p)
		}
		switch typ {
		case chunkStringPool:
			strings, err := parseStringPool(m[p : p+csz])
			if err != nil {
				return 0, err
			}
			pool = strings
		case chunkElemStart:
			// Element start layout: NodeHeader (16 bytes: chunk header,
			// line, comment), NS (4), Name (4), attributeStart (2),
			// attributeSize (2), attributeCount (2), id/class/style (6),
			// then the attributes.
			if csz < 36 {
				return 0, fmt.Errorf("element start chunk at offset %d too small (%d bytes)", p, csz)
			}
			name := int(u32(m, p+20))
			if pool != nil && name < len(pool) && pool[name] == "uses-sdk" {
				// The attribute region is the rest of THIS chunk only — a
				// corrupt attribute count must not run the walk past it.
				return patchUsesSDK(m[p+36:p+csz], int(u16(m, p+26)), int(u16(m, p+28)), pool, newTarget)
			}
		}
		p += csz
	}
	return 0, fmt.Errorf("<uses-sdk> element not found")
}

// patchUsesSDK finds the android:targetSdkVersion attribute of the element
// and rewrites its int value. attrs is the attribute region of the start
// tag (bounded by the element chunk itself), one attrSize-byte entry per
// attribute:
// NS (4), Name (4), RawValue (4), typed value (8: ByteSize u16, Res0 u8,
// Type u8, Value u32).
func patchUsesSDK(attrs []byte, attrSize, attrCount int, pool []string, newTarget int) (int, error) {
	if attrSize < 20 {
		return 0, fmt.Errorf("attribute size %d is too small", attrSize)
	}
	for i := 0; i < attrCount; i++ {
		off := i * attrSize
		// A corrupt attribute count must not run the walk past the region.
		if off+attrSize > len(attrs) {
			return 0, fmt.Errorf("attribute %d overruns the element (count %d, region %d bytes)", i, attrCount, len(attrs))
		}
		a := attrs[off : off+attrSize]
		nameRef := int(u32(a, 4))
		if nameRef >= len(pool) || pool[nameRef] != "targetSdkVersion" {
			continue
		}
		if bs := u16(a, 12); bs != 8 {
			return 0, fmt.Errorf("targetSdkVersion typed value has byte size %d, want 8", bs)
		}
		if a[14] != 0 {
			return 0, fmt.Errorf("targetSdkVersion typed value has non-zero res0")
		}
		if t := a[15]; t != valueTypeIntDec {
			return 0, fmt.Errorf("targetSdkVersion is not an int-dec value (type 0x%02x)", t)
		}
		old := int(u32(a, 16))
		binary.LittleEndian.PutUint32(a[16:], uint32(newTarget))
		return old, nil
	}
	return 0, fmt.Errorf("<uses-sdk> has no android:targetSdkVersion attribute")
}

// parseStringPool decodes a ResStringPool chunk (both the UTF-8 and the
// UTF-16 variant).
func parseStringPool(b []byte) ([]string, error) {
	if len(b) < 28 {
		return nil, fmt.Errorf("string pool chunk too small (%d bytes)", len(b))
	}
	if u16(b, 0) != chunkStringPool {
		return nil, fmt.Errorf("bad string pool chunk type")
	}
	count := int(u32(b, 8))
	flags := u32(b, 16)
	start := int(u32(b, 20))

	if 28+count*4 > len(b) {
		return nil, fmt.Errorf("string pool chunk is too small for %d strings", count)
	}

	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		off := start + int(u32(b, 28+i*4))
		if off+2 > len(b) {
			return nil, fmt.Errorf("string %d offset %d out of range", i, off)
		}
		if flags&(1<<8) != 0 { // UTF-8
			// char count (1 or 2 bytes), then byte length (1 or 2 bytes).
			p := off
			if b[p]&0x80 != 0 {
				if p+2 > len(b) {
					return nil, fmt.Errorf("string %d char length truncated", i)
				}
				p += 2
			} else {
				p++
			}
			if p >= len(b) {
				return nil, fmt.Errorf("string %d byte length truncated", i)
			}
			var bl int
			if b[p] < 0x80 {
				bl = int(b[p])
				p++
			} else {
				if p+2 > len(b) {
					return nil, fmt.Errorf("string %d byte length truncated", i)
				}
				bl = ((int(b[p]) & 0x7f) << 8) | int(b[p+1])
				p += 2
			}
			if bl < 0 || p+bl > len(b) {
				return nil, fmt.Errorf("string %d length %d out of range", i, bl)
			}
			out = append(out, string(b[p:p+bl]))
		} else { // UTF-16
			first := int(u16(b, off))
			off2 := off + 2
			n := first
			if first&0x8000 != 0 {
				if off2+2 > len(b) {
					return nil, fmt.Errorf("string %d length truncated", i)
				}
				n = ((first & 0x7fff) << 16) | int(u16(b, off2))
				off2 += 2
			}
			if n < 0 || off2+n*2 > len(b) {
				return nil, fmt.Errorf("string %d length %d out of range", i, n)
			}
			units := make([]uint16, n)
			for j := 0; j < n; j++ {
				units[j] = u16(b, off2+j*2)
			}
			out = append(out, string(utf16.Decode(units)))
		}
	}
	return out, nil
}
