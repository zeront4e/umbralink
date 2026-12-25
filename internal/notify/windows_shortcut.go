//go:build windows

package notify

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// COM interface and class IDs used to create the Start Menu shortcut with an
// explicit AppUserModelID (required for toasts from unpackaged desktop apps).
var (
	clsidShellLink = windows.GUID{
		Data1: 0x00021401, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIShellLinkW = windows.GUID{
		Data1: 0x000214F9, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIPersistFile = windows.GUID{
		Data1: 0x0000010b, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIPropertyStore = windows.GUID{
		Data1: 0x886d8eeb, Data2: 0x8cf2, Data3: 0x4446,
		Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99},
	}
)

// PKEY_AppUserModel_ID = {9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3}, 5
type propertyKey struct {
	fmtid windows.GUID
	pid   uint32
}

var appUserModelIDKey = propertyKey{
	fmtid: windows.GUID{
		Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39,
		Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3},
	},
	pid: 5,
}

// PROPVARIANT layout for VT_LPWSTR (31): 8-byte header followed by a pointer
// (plus one unused pointer-sized slot on 64-bit).
type propVariant struct {
	vt     uint16
	r1     uint16
	r2     uint16
	r3     uint16
	pwsz   uintptr
	unused uintptr
}

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	shortcutMu           = make(chan struct{}, 1)
	shortcutRegistered   bool
)

func init() {
	shortcutMu <- struct{}{}
}

// IShellLinkW vtable slots (IUnknown occupies 0..2).
const (
	vtsRelease         = 2
	vtsSetDescription  = 7
	vtsSetWorkingDir   = 9
	vtsSetIconLocation = 17
	vtsSetPath         = 20
	vtPersistSave      = 6
	vtPropSetValue     = 6
	vtPropCommit       = 7
)

func comCall(obj unsafe.Pointer, slot int, args ...uintptr) int32 {
	vtable := *(*unsafe.Pointer)(obj)
	method := *(*uintptr)(unsafe.Add(vtable, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	r1, _, _ := syscall.SyscallN(method, all...)
	return int32(uint32(r1))
}

func comRelease(obj unsafe.Pointer) {
	if obj != nil {
		comCall(obj, vtsRelease)
	}
}

func comQueryInterface(obj unsafe.Pointer, iid *windows.GUID) (unsafe.Pointer, error) {
	var out unsafe.Pointer
	hr := comCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if hr < 0 {
		return nil, fmt.Errorf("QueryInterface failed: 0x%08x", uint32(hr))
	}
	return out, nil
}

func ensureShortcut() error {
	shortcutMu <- struct{}{}
	defer func() { <-shortcutMu }()

	if shortcutRegistered {
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}

	dir := startMenuProgramsDir()
	if dir == "" {
		return fmt.Errorf("could not determine the Start Menu Programs directory")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create Start Menu Programs directory: %w", err)
	}

	finalPath := filepath.Join(dir, "umbralink.lnk")
	tmpPath := filepath.Join(dir, fmt.Sprintf(".umbralink-%d.lnk", os.Getpid()))

	defer os.Remove(tmpPath)

	if err := createShortcut(tmpPath, exe); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return fmt.Errorf("install Start Menu shortcut: %w", err)
	}

	shortcutRegistered = true

	return nil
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

func createShortcut(path, exe string) error {
	// COM apartment state and interface pointers are thread-affine. Keep
	// this goroutine on one OS thread for the whole shortcut creation.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		// RPC_E_CHANGED_MODE means COM was already initialized with another
		// model. That is fine as long as it succeeded, not failed.
		const (
			rpcChangedMode = 0x80010106
			sFalse         = 1
		)
		if errno, ok := err.(windows.Errno); !ok || (uint32(errno) != rpcChangedMode && uint32(errno) != sFalse) {
			return fmt.Errorf("CoInitializeEx: %w", err)
		}
	}

	var link unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&link)),
	)
	if int32(uint32(hr)) < 0 || link == nil {
		return fmt.Errorf("CoCreateInstance(ShellLink) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(link)

	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}

	workDirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return err
	}

	descPtr, err := windows.UTF16PtrFromString("umbralink")
	if err != nil {
		return err
	}

	if hr := comCall(link, vtsSetPath, uintptr(unsafe.Pointer(exePtr))); hr < 0 {
		return fmt.Errorf("IShellLinkW.SetPath failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(link, vtsSetWorkingDir, uintptr(unsafe.Pointer(workDirPtr))); hr < 0 {
		return fmt.Errorf("IShellLinkW.SetWorkingDirectory failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(link, vtsSetDescription, uintptr(unsafe.Pointer(descPtr))); hr < 0 {
		return fmt.Errorf("IShellLinkW.SetDescription failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(link, vtsSetIconLocation, uintptr(unsafe.Pointer(exePtr)), 0); hr < 0 {
		return fmt.Errorf("IShellLinkW.SetIconLocation failed: 0x%08x", uint32(hr))
	}

	store, err := comQueryInterface(link, &iidIPropertyStore)
	if err != nil {
		return err
	}
	defer comRelease(store)

	aumidPtr, err := windows.UTF16PtrFromString(windowsAUMID)
	if err != nil {
		return err
	}

	pv := propVariant{vt: 31 /* VT_LPWSTR */, pwsz: uintptr(unsafe.Pointer(aumidPtr))}
	if hr := comCall(store, vtPropSetValue,
		uintptr(unsafe.Pointer(&appUserModelIDKey)),
		uintptr(unsafe.Pointer(&pv))); hr < 0 {
		return fmt.Errorf("IPropertyStore.SetValue(PKEY_AppUserModel_ID) failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(store, vtPropCommit); hr < 0 {
		return fmt.Errorf("IPropertyStore.Commit failed: 0x%08x", uint32(hr))
	}

	persist, err := comQueryInterface(link, &iidIPersistFile)
	if err != nil {
		return err
	}
	defer comRelease(persist)

	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}

	if hr := comCall(persist, vtPersistSave, uintptr(unsafe.Pointer(pathPtr)), 1); hr < 0 {
		return fmt.Errorf("IPersistFile.Save failed: 0x%08x", uint32(hr))
	}

	return nil
}
