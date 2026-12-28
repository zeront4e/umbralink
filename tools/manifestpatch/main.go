// Command manifestpatch adds attributes to an already-built APK's binary
// AndroidManifest.xml that the Fyne CLI's manifest encoder cannot write:
//
//   - android:foregroundServiceType="specialUse" on the <service> element,
//   - android:usesCleartextTraffic="false" on the <application> element.
//
// Why it exists: the Fyne CLI's manifest encoder (fyne.io/tools binres)
// uses an embedded resource table that predates both attributes - it does
// not contain their names, so encoding the source manifest with either
// attribute fails with `failed to find table ref by "attr/..."`. The
// attributes are therefore injected into the *compiled* binary manifest
// after the fact, here, instead of being written in the source manifest.
//
// The binary manifest (ResXMLTree / AXML) resolves an attribute's resource
// ID from a two-level lookup: the attribute's name field is a string-pool
// index, and a resource-map chunk (type 0x0180) maps pool index -> resource
// ID for the leading run of android: attribute names. The framework does a
// dense map[poolIndex] lookup (verified against aapt2, which uses the same
// androidfw parser). This tool therefore, for each missing attribute:
//
//  1. appends the attribute name to the string pool (UTF-16 or UTF-8,
//     matching the existing pool),
//  2. extends the resource map to cover the new pool index, padding the
//     intermediate indices with 0 and setting the new one to the
//     attribute's resource ID,
//  3. appends the attribute record (ns = the android: namespace string-pool
//     index, name = the new pool index, rawValue = null, typed value =
//     INT_HEX 0x40000000 = FOREGROUND_SERVICE_TYPE_SPECIAL_USE, or
//     INT_BOOL 0 for usesCleartextTraffic) to the element's start chunk,
//     and
//  4. rewrites the chunk sizes and the file.
//
// Only the AndroidManifest.xml entry is rewritten. Every other entry, its
// order, and its compression method are preserved so the subsequent
// zipalign + apksigner passes can finalize the APK.
//
// Usage:
//
//	manifestpatch in.apk            # patch in place
//	manifestpatch -v in.apk         # verbose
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
	"unicode/utf8"
)

// Binary XML (ResXMLTree) chunk types.
const (
	chunkStringPool     = 0x0001
	chunkXMLFile        = 0x0003
	chunkStartNamespace = 0x0100
	chunkElemStart      = 0x0102
	chunkResourceMap    = 0x0180
)

// String pool flags.
const flagStringPoolUTF8 = 1 << 8

// Res_value typed-value types.
const (
	valueTypeIntHex  = 0x11
	valueTypeIntBool = 0x12
)

// Resource IDs / constants.
const (
	androidNSURI             = "http://schemas.android.com/apk/res/android"
	attrForegroundService    = 0x01010599 // android:foregroundServiceType
	attrUsesCleartextTraffic = 0x010104ec // android:usesCleartextTraffic
	fgsTypeSpecialUse        = 0x40000000 // ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE (1<<30)
	noRef                    = 0xFFFFFFFF
)

// injection is one attribute manifestpatch adds to the first element with
// the given name that does not already carry it.
type injection struct {
	elemName  string
	attrName  string
	resID     uint32
	valueType byte
	value     uint32
	summary   string
}

var injections = []injection{
	{
		elemName:  "service",
		attrName:  "foregroundServiceType",
		resID:     attrForegroundService,
		valueType: valueTypeIntHex,
		value:     fgsTypeSpecialUse,
		summary:   "foregroundServiceType=specialUse on <service>",
	},
	{
		elemName:  "application",
		attrName:  "usesCleartextTraffic",
		resID:     attrUsesCleartextTraffic,
		valueType: valueTypeIntBool,
		value:     0, // false
		summary:   "usesCleartextTraffic=false on <application>",
	},
}

func main() {
	verbose := flag.Bool("v", false, "verbose")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: manifestpatch [in.apk]")
		os.Exit(2)
	}
	in := flag.Arg(0)

	data, err := os.ReadFile(in)
	if err != nil {
		die(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		die(fmt.Errorf("reading %s: %w", in, err))
	}

	manifestIdx := -1
	for i, f := range zr.File {
		if f.Name == "AndroidManifest.xml" {
			manifestIdx = i
			break
		}
	}
	if manifestIdx < 0 {
		die(fmt.Errorf("no AndroidManifest.xml in %s", in))
	}
	mf, err := zr.File[manifestIdx].Open()
	if err != nil {
		die(err)
	}
	oldManifest, err := io.ReadAll(mf)
	mf.Close()
	if err != nil {
		die(err)
	}

	newManifest, summary, err := patchManifest(oldManifest, *verbose)
	if err != nil {
		die(err)
	}
	if summary == "no change" {
		fmt.Println("AndroidManifest.xml: no change (foregroundServiceType already present)")
		return
	}
	fmt.Println("AndroidManifest.xml: " + summary)

	tmp, err := os.CreateTemp(filepath.Dir(in), ".manifestpatch-*.tmp")
	if err != nil {
		die(err)
	}
	cleanup := func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}
	zw := zip.NewWriter(tmp)
	for i, f := range zr.File {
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
		if i == manifestIdx {
			content = newManifest
		}
		hdr := f.FileHeader
		// Drop the original extra field: the source APK packs 4-byte
		// alignment padding in it as raw zero bytes, which does not round-trip
		// through the zip writer. Alignment is re-established by the
		// subsequent zipalign pass. Only the stored/deflate method is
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
	}
	if err := zw.Close(); err != nil {
		cleanup()
		die(err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		die(err)
	}
	if err := os.Rename(tmp.Name(), in); err != nil {
		cleanup()
		die(err)
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "manifestpatch:", err)
	os.Exit(1)
}

func u16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }
func u32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

// stringPool is the parsed string pool.
type stringPool struct {
	count        int
	flags        uint32
	strings      []string
	stringsStart int      // offset within the chunk of the strings data
	iis          []uint32 // per-string byte offset, relative to stringsStart
	data         []byte   // raw strings-data region (stringsStart..end), 4-byte aligned
}

// addAppended returns a new data region with s appended (zero-padded to a
// 4-byte boundary) and the offset of s within that region.
func (p *stringPool) addAppended(s string) (newData []byte, offset int) {
	enc := p.encodeString(s)
	offset = len(p.data)
	out := make([]byte, 0, len(p.data)+len(enc)+4)
	out = append(out, p.data...)
	out = append(out, enc...)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	return out, offset
}

// encodeString encodes s in the pool's format (UTF-8 or UTF-16), including the
// length prefix and the zero terminator.
func (p *stringPool) encodeString(s string) []byte {
	if p.flags&flagStringPoolUTF8 != 0 {
		b := []byte(s)
		n := len(b)
		runes := utf8.RuneCountInString(s)
		appendLen := func(out []byte, v int) []byte {
			if v < 0x80 {
				return append(out, byte(v))
			}
			return append(out, 0x80|byte(v>>8), byte(v))
		}
		var out []byte
		out = appendLen(out, runes)
		out = appendLen(out, n)
		out = append(out, b...)
		out = append(out, 0)
		return out
	}
	u := utf16.Encode([]rune(s))
	var out []byte
	if len(u) < 0x8000 {
		out = append(out, byte(len(u)), byte(len(u)>>8))
	} else {
		out = append(out, 0x80|byte(len(u)), byte(len(u)>>8), byte(len(u)>>16))
	}
	for _, r := range u {
		out = append(out, byte(r), byte(r>>8))
	}
	out = append(out, 0, 0)
	return out
}

// buildStringPool re-serializes the (possibly grown) pool into a chunk.
func (p *stringPool) build() []byte {
	out := make([]byte, 28+len(p.iis)*4+len(p.data))
	binary.LittleEndian.PutUint16(out[0:], chunkStringPool)
	binary.LittleEndian.PutUint16(out[2:], 28)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	binary.LittleEndian.PutUint32(out[8:], uint32(p.count))
	binary.LittleEndian.PutUint32(out[12:], 0) // styleCount
	binary.LittleEndian.PutUint32(out[16:], p.flags)
	binary.LittleEndian.PutUint32(out[20:], uint32(p.stringsStart))
	binary.LittleEndian.PutUint32(out[24:], 0) // stylesStart
	for i, o := range p.iis {
		binary.LittleEndian.PutUint32(out[28+i*4:], o)
	}
	copy(out[28+len(p.iis)*4:], p.data)
	return out
}

// resourceMap is the parsed resource map (pool index -> resource ID).
type resourceMap struct{ entries []uint32 }

func (rm *resourceMap) build() []byte {
	out := make([]byte, 8+len(rm.entries)*4)
	binary.LittleEndian.PutUint16(out[0:], chunkResourceMap)
	binary.LittleEndian.PutUint16(out[2:], 8)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	for i, e := range rm.entries {
		binary.LittleEndian.PutUint32(out[8+i*4:], e)
	}
	return out
}

// parseStringPool decodes a ResStringPool chunk (UTF-8 and UTF-16).
func parseStringPool(b []byte) (*stringPool, error) {
	if len(b) < 28 {
		return nil, fmt.Errorf("string pool chunk too small (%d bytes)", len(b))
	}
	if u16(b, 0) != chunkStringPool {
		return nil, fmt.Errorf("bad string pool chunk type")
	}
	count := int(u32(b, 8))
	styleCount := int(u32(b, 12))
	flags := u32(b, 16)
	start := int(u32(b, 20))
	if styleCount != 0 {
		return nil, fmt.Errorf("styled string pools are not supported (style count %d)", styleCount)
	}
	if count < 0 || 28+count*4 > len(b) {
		return nil, fmt.Errorf("string pool chunk is too small for %d strings", count)
	}
	// The strings data (b[start:]) must lie inside the chunk.
	if start > len(b) {
		return nil, fmt.Errorf("string pool data offset %d out of range", start)
	}
	p := &stringPool{count: count, flags: flags, stringsStart: start}
	p.iis = make([]uint32, count)
	p.strings = make([]string, count)
	for i := 0; i < count; i++ {
		off := start + int(u32(b, 28+i*4))
		s, err := decodeString(b, off, flags)
		if err != nil {
			return nil, fmt.Errorf("string %d: %w", i, err)
		}
		p.iis[i] = u32(b, 28+i*4)
		p.strings[i] = s
	}
	p.data = b[start:]
	return p, nil
}

func decodeString(b []byte, off int, flags uint32) (string, error) {
	if off+2 > len(b) {
		return "", fmt.Errorf("offset %d out of range", off)
	}
	if flags&flagStringPoolUTF8 != 0 {
		p := off
		var cn int
		if b[p]&0x80 != 0 {
			if p+2 > len(b) {
				return "", fmt.Errorf("char length truncated")
			}
			cn = ((int(b[p]) & 0x7f) << 8) | int(b[p+1])
			p += 2
		} else {
			cn = int(b[p])
			p++
		}
		if p >= len(b) {
			return "", fmt.Errorf("byte length truncated")
		}
		var bl int
		if b[p] < 0x80 {
			bl = int(b[p])
			p++
		} else {
			if p+2 > len(b) {
				return "", fmt.Errorf("byte length truncated")
			}
			bl = ((int(b[p]) & 0x7f) << 8) | int(b[p+1])
			p += 2
		}
		if bl < 0 || p+bl > len(b) {
			return "", fmt.Errorf("length %d out of range", bl)
		}
		_ = cn
		return string(b[p : p+bl]), nil
	}
	first := int(u16(b, off))
	off2 := off + 2
	n := first
	if first&0x8000 != 0 {
		if off2+2 > len(b) {
			return "", fmt.Errorf("length truncated")
		}
		n = ((first & 0x7fff) << 16) | int(u16(b, off2))
		off2 += 2
	}
	if n < 0 || off2+n*2 > len(b) {
		return "", fmt.Errorf("length %d out of range", n)
	}
	units := make([]uint16, n)
	for j := 0; j < n; j++ {
		units[j] = u16(b, off2+j*2)
	}
	return string(utf16.Decode(units)), nil
}

func parseResourceMap(b []byte) (*resourceMap, error) {
	if len(b) < 8 {
		return nil, fmt.Errorf("resource map chunk too small (%d bytes)", len(b))
	}
	if u16(b, 0) != chunkResourceMap {
		return nil, fmt.Errorf("bad resource map chunk type")
	}
	n := (int(u32(b, 4)) - 8) / 4
	if n < 0 {
		return nil, fmt.Errorf("resource map chunk has a negative entry count (size %d)", int(u32(b, 4)))
	}
	if 8+n*4 > len(b) {
		return nil, fmt.Errorf("resource map chunk is too small for %d entries", n)
	}
	rm := &resourceMap{entries: make([]uint32, n)}
	for i := 0; i < n; i++ {
		rm.entries[i] = u32(b, 8+i*4)
	}
	return rm, nil
}

// hasAttrResourceID reports whether the element's attributes include one whose
// name resolves (via the resource map) to resID, or whose string-pool name
// is attrName.
func hasAttrResourceID(m []byte, elemOff, elemSize int, pool *stringPool, rm *resourceMap, resID uint32, attrName string) bool {
	// The element's own layout: the name ends at offset 24, the attribute
	// counts live at 26/28, and the attribute region starts at 36.
	if elemSize < 36 {
		return false
	}
	attrSize := int(u16(m, elemOff+26))
	attrCount := int(u16(m, elemOff+28))
	if attrSize < 20 || elemOff+elemSize > len(m) || elemOff+36 > elemOff+elemSize {
		return false
	}
	attrs := m[elemOff+36 : elemOff+elemSize]
	for i := 0; i < attrCount && i*attrSize+attrSize <= len(attrs); i++ {
		a := attrs[i*attrSize : (i+1)*attrSize]
		nameIdx := int(u32(a, 4))
		if rm != nil && nameIdx < len(rm.entries) && rm.entries[nameIdx] == resID {
			return true
		}
		if nameIdx < len(pool.strings) && pool.strings[nameIdx] == attrName {
			return true
		}
	}
	return false
}

// patchManifest returns the new manifest bytes plus a short summary, or an
// error. If the service already has foregroundServiceType it returns the
// original bytes and summary "no change".
func patchManifest(m []byte, verbose bool) ([]byte, string, error) {
	// The file header (8 bytes) plus at least the string pool chunk's size
	// field (offset 12) must be present before anything is read from them.
	if len(m) < 16 || u16(m, 0) != chunkXMLFile {
		return nil, "", fmt.Errorf("not a binary XML resource (missing ResXML header)")
	}
	size := int(u32(m, 4))
	if size != len(m) {
		return nil, "", fmt.Errorf("size mismatch: header says %d bytes, got %d", size, len(m))
	}

	if u16(m, 8) != chunkStringPool {
		return nil, "", fmt.Errorf("first chunk is not a string pool")
	}
	poolSize := int(u32(m, 12))
	if poolSize < 28 || 8+poolSize > len(m) {
		return nil, "", fmt.Errorf("string pool chunk size %d out of range", poolSize)
	}
	pool, err := parseStringPool(m[8 : 8+poolSize])
	if err != nil {
		return nil, "", err
	}

	var (
		rm      *resourceMap
		seen    = make(map[string]int)
		pending = make([]pendingPatch, 0, len(injections))
		// pendingByInj records whether an injection already found its
		// target element, so only the first matching element is patched.
		pendingByInj = make(map[injection]bool)
	)
	p := 8 + int(u32(m, 12))
	for p < size {
		if p+8 > size {
			return nil, "", fmt.Errorf("truncated chunk header at offset %d", p)
		}
		typ, csz := int(u16(m, p)), int(u32(m, p+4))
		// A chunk must at least carry its own header. A smaller size would
		// not advance the walk (infinite loop) on a corrupt file.
		if csz < 8 {
			return nil, "", fmt.Errorf("chunk at offset %d has invalid size %d", p, csz)
		}
		if p+csz > size {
			return nil, "", fmt.Errorf("chunk at offset %d overruns the file", p)
		}
		switch typ {
		case chunkResourceMap:
			var err error
			rm, err = parseResourceMap(m[p : p+csz])
			if err != nil {
				return nil, "", err
			}
		case chunkElemStart:
			if csz < 36 {
				return nil, "", fmt.Errorf("element start chunk at offset %d too small (%d bytes)", p, csz)
			}
			attrSize := int(u16(m, p+26))
			attrCount := int(u16(m, p+28))
			if attrSize < 20 || 36+attrCount*attrSize > csz {
				return nil, "", fmt.Errorf("element start chunk at offset %d has invalid attributes", p)
			}
			name := int(u32(m, p+20))
			if name >= len(pool.strings) {
				continue
			}
			for _, inj := range injections {
				if pool.strings[name] != inj.elemName {
					continue
				}
				seen[inj.elemName]++
				if !pendingByInj[inj] && !hasAttrResourceID(m, p, csz, pool, rm, inj.resID, inj.attrName) {
					pendingByInj[inj] = true
					pending = append(pending, pendingPatch{off: p, inj: inj})
				}
			}
		}
		p += csz
	}

	for _, inj := range injections {
		if seen[inj.elemName] == 0 {
			return nil, "", fmt.Errorf("no <%s> element found in the manifest", inj.elemName)
		}
	}
	if len(pending) == 0 {
		if verbose {
			fmt.Println("manifestpatch: all injected attributes already present")
		}
		return m, "no change", nil
	}
	if rm == nil {
		rm = &resourceMap{}
	}

	// Locate the android: namespace URI in the pool (used as the attribute's
	// ns field).
	androidNS := uint32(noRef)
	for i, s := range pool.strings {
		if s == androidNSURI {
			androidNS = uint32(i)
			break
		}
	}
	if androidNS == noRef {
		return nil, "", fmt.Errorf("android: namespace URI not found in the string pool")
	}

	// Grow the pool with each missing attribute name (reusing an existing
	// pool entry if the name is already there) and record its pool index.
	oldPoolCount := pool.count
	poolIdx := make(map[injection]uint32, len(pending))
	for _, pp := range pending {
		idx, ok := slicesIndex(pool.strings, pp.inj.attrName)
		if !ok {
			newData, newOffset := pool.addAppended(pp.inj.attrName)
			pool.count++
			pool.strings = append(pool.strings, pp.inj.attrName)
			pool.iis = append(pool.iis, uint32(newOffset))
			pool.data = newData
			pool.stringsStart = 28 + pool.count*4
			idx = pool.count - 1
		}
		poolIdx[pp.inj] = uint32(idx)
	}

	// Extend the resource map to cover each new pool index, padding the
	// intermediate indices with 0 and setting the new ones to the
	// attribute's resource ID.
	for _, pp := range pending {
		idx := poolIdx[pp.inj]
		for uint32(len(rm.entries)) <= idx {
			rm.entries = append(rm.entries, 0)
		}
		rm.entries[idx] = pp.inj.resID
	}

	// Rebuild the modified chunks and reassemble.
	replacements := make(map[int][]byte, len(pending))
	for _, pp := range pending {
		elemSize := int(u32(m, pp.off+4))
		replacements[pp.off] = addAttribute(m[pp.off:pp.off+elemSize], androidNS, poolIdx[pp.inj], pp.inj.valueType, pp.inj.value)
	}
	newPool := pool.build()
	newMap := rm.build()

	out := make([]byte, 0, size+64*len(pending))
	out = append(out, m[:8]...)
	out = append(out, newPool...)
	p = 8 + int(u32(m, 12))
	for p < size {
		if p+8 > size {
			return nil, "", fmt.Errorf("truncated chunk header at offset %d", p)
		}
		typ, csz := int(u16(m, p)), int(u32(m, p+4))
		if csz < 8 || p+csz > size {
			return nil, "", fmt.Errorf("invalid chunk at offset %d (size %d)", p, csz)
		}
		switch {
		case typ == chunkResourceMap:
			out = append(out, newMap...)
		case typ == chunkElemStart:
			if repl, ok := replacements[p]; ok {
				out = append(out, repl...)
			} else {
				out = append(out, m[p:p+csz]...)
			}
		default:
			out = append(out, m[p:p+csz]...)
		}
		p += csz
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)))
	parts := make([]string, 0, len(pending))
	for _, pp := range pending {
		parts = append(parts, pp.inj.summary)
	}
	return out, fmt.Sprintf("added %s (pool %d -> %d strings, map %d entries)", strings.Join(parts, "; "), oldPoolCount, pool.count, len(rm.entries)), nil
}

// pendingPatch is one element chunk awaiting an injected attribute.
type pendingPatch struct {
	off int
	inj injection
}

func slicesIndex(ss []string, want string) (int, bool) {
	for i, s := range ss {
		if s == want {
			return i, true
		}
	}
	return 0, false
}

// addAttribute appends an attribute to a start-element chunk, returning the
// new chunk. The attribute: ns = androidNS (pool index), name = nameIdx (pool
// index), rawValue = null, typed value = (valueType, value). The element
// layout is: header (type, headerSize, size), lineNumber, comment, ns, name,
// attributeStart (u16), attributeSize (u16), attributeCount (u16), idIndex
// (u16), classIndex (u16), styleIndex (u16), then the attribute records.
func addAttribute(elem []byte, androidNS, nameIdx uint32, valueType byte, value uint32) []byte {
	oldSize := int(u32(elem, 4))
	attrCount := int(u16(elem, 28))

	var attr [20]byte
	binary.LittleEndian.PutUint32(attr[0:], androidNS)
	binary.LittleEndian.PutUint32(attr[4:], nameIdx)
	binary.LittleEndian.PutUint32(attr[8:], noRef)
	binary.LittleEndian.PutUint16(attr[12:], 8) // Res_value size
	attr[14] = 0                                // res0
	attr[15] = valueType
	binary.LittleEndian.PutUint32(attr[16:], value)

	out := make([]byte, oldSize+20)
	copy(out, elem)
	binary.LittleEndian.PutUint16(out[28:], uint16(attrCount+1))
	copy(out[oldSize:], attr[:])
	binary.LittleEndian.PutUint32(out[4:], uint32(oldSize+20))
	return out
}
