//go:build windows

package shortcut

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unsafe"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/sys/windows"
)

type windowsNative struct {
	launch Launch
	mu     sync.Mutex
}

// NewNative returns the per-user Windows Start Menu shortcut backend.
func NewNative(launch Launch) Native {
	return &windowsNative{launch: launch}
}

// Windows displays a .lnk's file name in the Start menu. The id-to-file map
// keeps that name readable (the user's label) while removal still works by
// opaque id, including when two shortcuts share a label.
func (n *windowsNative) mapPath() string {
	return filepath.Join(n.launch.WorkDir, "shortcuts", "windows-entries.json")
}

func (n *windowsNative) loadNames() map[string]string {
	names := map[string]string{}
	if data, err := os.ReadFile(n.mapPath()); err == nil {
		_ = json.Unmarshal(data, &names)
	}
	return names
}

func (n *windowsNative) saveNames(names map[string]string) error {
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return writePrivateFile(n.mapPath(), data, 0o600)
}

func (n *windowsNative) Platform() string { return "Windows Start menu" }

func (n *windowsNative) Supported() bool {
	return n.launch.Executable != "" && startMenuProgramsDir() != ""
}

func (n *windowsNative) Exists(id string) bool {
	if !ValidID(id) {
		return false
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	name := n.loadNames()[id]
	if name == "" {
		return false
	}

	_, err := os.Stat(filepath.Join(startMenuProgramsDir(), name))

	return err == nil
}

func (n *windowsNative) Install(rec Shortcut) error {
	if !n.Supported() {
		return ErrUnsupported
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	icon, err := shortcutIcon(rec)
	if err != nil {
		return err
	}

	ico, err := pngToICO(icon)
	if err != nil {
		return fmt.Errorf("shortcut: convert icon: %w", err)
	}

	iconPath := filepath.Join(n.launch.WorkDir, "shortcuts", "icons", rec.ID+".ico")
	if err := writePrivateFile(iconPath, ico, 0o600); err != nil {
		return fmt.Errorf("shortcut: cache icon: %w", err)
	}

	names := n.loadNames()
	oldName := names[rec.ID]
	name := windowsEntryName(rec.Label, rec.ID, names, oldName)
	final := filepath.Join(startMenuProgramsDir(), name)
	tmp := final + ".tmp"
	_ = os.Remove(tmp)

	rawArgs := launchArgs(n.launch.Profile, rec.ID)
	quoted := make([]string, 0, len(rawArgs))
	for _, arg := range rawArgs {
		quoted = append(quoted, windowsQuote(arg))
	}
	args := strings.Join(quoted, " ")
	if err := createLink(tmp, n.launch.Executable, filepath.Dir(n.launch.Executable), args, rec.Label, iconPath); err != nil {
		return err
	}

	_ = os.Remove(final)
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("shortcut: install Start menu entry: %w", err)
	}

	if oldName != "" && !strings.EqualFold(oldName, name) {
		_ = os.Remove(filepath.Join(startMenuProgramsDir(), oldName))
	}
	names[rec.ID] = name
	if err := n.saveNames(names); err != nil {
		return fmt.Errorf("shortcut: remember Start menu entry: %w", err)
	}

	return nil
}

func (n *windowsNative) Remove(id string) error {
	if !ValidID(id) {
		return nil
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	names := n.loadNames()
	name := names[id]
	if name == "" {
		return nil
	}

	err := os.Remove(filepath.Join(startMenuProgramsDir(), name))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("shortcut: remove Start menu entry: %w", err)
	}
	delete(names, id)
	if err := n.saveNames(names); err != nil {
		return fmt.Errorf("shortcut: forget Start menu entry: %w", err)
	}

	return nil
}

func windowsEntryName(label, id string, used map[string]string, oldName string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return ' '
		}
		return r
	}, label)
	safe = strings.Trim(safe, " .")
	if safe == "" {
		safe = "umbralink shortcut"
	}
	switch strings.ToUpper(safe) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		safe = "_" + safe
	}

	taken := func(name string) bool {
		if strings.EqualFold(name, oldName) {
			return false
		}
		for other, existing := range used {
			if other != id && strings.EqualFold(existing, name) {
				return true
			}
		}
		return false
	}

	name := safe + ".lnk"
	for n := 2; taken(name); n++ {
		name = fmt.Sprintf("%s (%d).lnk", safe, n)
	}
	if !strings.EqualFold(name, oldName) && taken(name) {
		name = fmt.Sprintf("%s (%s).lnk", safe, id[:8])
	}

	return name
}

func windowsQuote(arg string) string {
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for _, r := range arg {
		if r == '\\' {
			backslashes++
			continue
		}
		if r == '"' {
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteRune(r)
			backslashes = 0
			continue
		}
		b.WriteString(strings.Repeat(`\`, backslashes))
		backslashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, backslashes*2))
	b.WriteByte('"')
	return b.String()
}

func startMenuProgramsDir() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		if d, err := os.UserConfigDir(); err == nil {
			appData = d
		}
	}

	if appData == "" {
		return ""
	}

	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs")
}

var (
	clsidShellLink   = windows.GUID{Data1: 0x00021401, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW   = windows.GUID{Data1: 0x000214F9, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile  = windows.GUID{Data1: 0x0000010b, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	ole32            = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInst = ole32.NewProc("CoCreateInstance")
)

func createLink(path, exe, workDir, args, description, iconPath string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		const rpcChangedMode = 0x80010106
		const sFalse = 1
		if errno, ok := err.(windows.Errno); !ok || (uint32(errno) != rpcChangedMode && uint32(errno) != sFalse) {
			return fmt.Errorf("shortcut: initialize COM: %w", err)
		}
	}

	var link unsafe.Pointer
	hr, _, _ := procCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1,
		uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&link)),
	)
	if int32(uint32(hr)) < 0 || link == nil {
		return fmt.Errorf("shortcut: create shell link: 0x%08x", uint32(hr))
	}
	defer comCall(link, 2)

	for _, item := range []struct {
		slot  int
		value string
	}{
		{20, exe}, {9, workDir}, {11, args}, {7, description}, {17, iconPath},
	} {
		p, err := windows.UTF16PtrFromString(item.value)
		if err != nil {
			return err
		}

		if hr := comCall(link, item.slot, uintptr(unsafe.Pointer(p))); int32(uint32(hr)) < 0 {
			return fmt.Errorf("shortcut: set shell link field: 0x%08x", uint32(hr))
		}
	}

	var persist unsafe.Pointer
	hr2 := comCall(link, 0, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&persist)))
	if hr2 < 0 || persist == nil {
		return fmt.Errorf("shortcut: query IPersistFile: 0x%08x", uint32(hr2))
	}
	defer comCall(persist, 2)

	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}

	hr2 = comCall(persist, 6, uintptr(unsafe.Pointer(p)), 1)
	if hr2 < 0 {
		return fmt.Errorf("shortcut: save shell link: 0x%08x", uint32(hr2))
	}

	return nil
}

func comCall(obj unsafe.Pointer, slot int, args ...uintptr) int32 {
	vtable := *(*unsafe.Pointer)(obj)
	method := *(*uintptr)(unsafe.Add(vtable, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	all := append([]uintptr{uintptr(obj)}, args...)
	r1, _, _ := syscall.SyscallN(method, all...)
	return int32(uint32(r1))
}

// pngToICO wraps a 256px PNG as a Vista+ PNG-compressed icon image. Windows
// shortcuts require an .ico rather than a .png icon location.
func pngToICO(data []byte) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	const size = 256
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	b := src.Bounds()
	scale := float64(size) / float64(max(b.Dx(), b.Dy()))
	w := max(1, int(float64(b.Dx())*scale))
	h := max(1, int(float64(b.Dy())*scale))
	rect := image.Rect((size-w)/2, (size-h)/2, (size-w)/2+w, (size-h)/2+h)
	xdraw.CatmullRom.Scale(dst, rect, src, b, xdraw.Over, nil)

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, dst); err != nil {
		return nil, err
	}

	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // icon
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // one image
	out.Write([]byte{0, 0, 0, 0})                          // width/height 256, no palette, reserved
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // planes
	_ = binary.Write(&out, binary.LittleEndian, uint16(32))
	_ = binary.Write(&out, binary.LittleEndian, uint32(pngBuf.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint32(22)) // header + one entry
	out.Write(pngBuf.Bytes())

	return out.Bytes(), nil
}
