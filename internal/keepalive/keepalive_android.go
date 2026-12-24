//go:build android

// Package keepalive keeps the umbralink client session alive in the
// background on Android: it holds a PARTIAL_WAKE_LOCK so the CPU (and with
// it the QUIC session) is not suspended, asks (once per process) for the
// battery-optimization exemption on API 23+, and starts a foreground
// service (StartForeground) that elevates the process so the OS does not
// kill or freeze it while another app (e.g. a browser using the tunnel) is
// in the foreground - the service also shows the persistent notification.
// It also bridges to the system camera (CameraCapture) and to the default
// web browser (OpenURL), both launched from the app's own process via a
// native intent - the camera hands its image back through a MediaStore
// entry, and OpenURL fires an ACTION_VIEW intent for the given URL.
//
// The JNI work is done directly against the Android runtime (the JavaVM is
// discovered via JNI_GetCreatedJavaVMs - falling back to the loaded
// libart.so path from /proc/self/maps - and the Application context via the
// hidden ActivityThread class), so it does not depend on any Fyne native
// hook and does not need to run on the Android main thread.
package keepalive

/*
#cgo LDFLAGS: -llog -landroid

#include <stddef.h>
#include <stdlib.h>

void ka_activate(void);
void ka_deactivate(void);
void ka_foreground_start(const char *status);
void ka_foreground_stop(void);
char *ka_app_data_dir(void);
int ka_runtime_available(void);
int ka_camera_capture(const char *out_path, int timeout_ms, char *errbuf, size_t errbuf_len);
int ka_open_url(const char *url, char *errbuf, size_t errbuf_len);
int ka_notify(const char *title, const char *message, const char *icon, const char *small_icon, const char *sound, const char *marker, const char *url, int notif_id, char *errbuf, size_t errbuf_len);
int ka_shortcut_command(const char *cmd, const char *id, const char *label, const char *icon, const char *profile, char *errbuf, size_t errbuf_len);
*/
import "C"

import (
	"errors"
	"sync"
	"time"
	"unsafe"
)

// ErrNoRuntime is returned by CameraCapture when the Android runtime
// (JavaVM) could not be located, so the caller can fall back to a portable
// mechanism (e.g. a shell launch).
var ErrNoRuntime = errors.New("android runtime (JavaVM) not available")

// ErrCameraCanceled is returned by CameraCapture when the camera round-trip
// ended without an image (the user canceled, or the camera was killed).
var ErrCameraCanceled = errors.New("camera capture canceled")

// mu serializes calls because the C side keeps process-wide state and is
// not reentrant.
var mu sync.Mutex

// Activate acquires the CPU wake lock and (once per process) requests the
// battery-optimization exemption so the tunnel survives in the background.
// It may be called from any goroutine.
func Activate() {
	mu.Lock()
	defer mu.Unlock()
	C.ka_activate()
}

// Deactivate releases the wake lock. It may be called from any goroutine
// and is safe when nothing was activated.
func Deactivate() {
	mu.Lock()
	defer mu.Unlock()
	C.ka_deactivate()
}

// StartForeground starts (or refreshes) the foreground service that
// elevates the process while a session is live, with status as the text
// shown in the persistent notification. It may be called from any
// goroutine and degrades to a no-op (a log line) when the Android runtime
// or the service could not be launched - the wake lock still keeps the
// session alive.
func StartForeground(status string) {
	mu.Lock()
	defer mu.Unlock()

	cStatus := C.CString(status)
	defer C.free(unsafe.Pointer(cStatus))

	C.ka_foreground_start(cStatus)
}

// StopForeground stops the foreground service. It may be called from any
// goroutine and is safe when nothing was started.
func StopForeground() {
	mu.Lock()
	defer mu.Unlock()
	C.ka_foreground_stop()
}

// AppDataDir returns the app's private files directory (e.g.
// /data/data/<pkg>/files), the reliable writable home of a gomobile app,
// where neither $HOME nor $XDG_CONFIG_HOME is set.
func AppDataDir() (string, error) {
	mu.Lock()
	defer mu.Unlock()

	c := C.ka_app_data_dir()

	if c == nil {
		return "", errors.New("could not determine the app data directory")
	}

	defer C.free(unsafe.Pointer(c))

	return C.GoString(c), nil
}

// RuntimeAvailable reports whether the Android runtime (JavaVM) could be
// located, so a native bridge (e.g. the camera capture) can be used.
func RuntimeAvailable() bool {
	mu.Lock()
	defer mu.Unlock()

	return C.ka_runtime_available() == 1
}

// CameraCapture launches the system camera from the app's own process and
// waits up to timeout for the captured image, written to outPath. It is safe
// from any goroutine. ErrNoRuntime is returned when the JavaVM could not be
// located (so the caller may fall back to a portable mechanism);
// ErrCameraCanceled when the round-trip ended without an image (the user
// canceled). Any other error carries the specific reason (launch failure,
// timeout).
func CameraCapture(outPath string, timeout time.Duration) error {
	mu.Lock()
	defer mu.Unlock()

	cPath := C.CString(outPath)
	defer C.free(unsafe.Pointer(cPath))

	timeoutMs := C.int(timeout.Milliseconds())
	if timeoutMs < 0 {
		timeoutMs = 0
	}

	errbuf := make([]C.char, 512)
	rc := C.ka_camera_capture(cPath, timeoutMs, &errbuf[0], C.size_t(len(errbuf)))

	switch int(rc) {
	case 0:
		return nil
	case -1:
		return ErrNoRuntime
	case -3:
		return ErrCameraCanceled
	default:
		msg := C.GoString(&errbuf[0])
		if msg == "" {
			msg = "camera capture failed"
		}
		return errors.New(msg)
	}
}

// OpenURL opens a URL in the default web browser (an ACTION_VIEW intent
// launched from the app's own context). It is safe from any goroutine.
// ErrNoRuntime is returned when the JavaVM could not be located (so the
// caller may fall back to a portable mechanism). Any other error carries the
// specific reason.
func OpenURL(url string) error {
	mu.Lock()
	defer mu.Unlock()

	cURL := C.CString(url)

	defer C.free(unsafe.Pointer(cURL))

	errbuf := make([]C.char, 512)

	rc := C.ka_open_url(cURL, &errbuf[0], C.size_t(len(errbuf)))

	switch int(rc) {
	case 0:
		return nil
	case -1:
		return ErrNoRuntime
	default:
		msg := C.GoString(&errbuf[0])
		if msg == "" {
			msg = "open url failed"
		}
		return errors.New(msg)
	}
}

// NotifyMediaDir is the fixed app-files subdirectory shared with the Java
// notification bridge (NotificationPoster.java) and content provider.
const NotifyMediaDir = "umbralink-notify"

// Notification describes a notification for the Android Java bridge. The
// file fields are base names inside the icons/sounds/markers subdirectories of
// NotifyMediaDir (never paths, so Java never resolves arbitrary files).
type Notification struct {
	Title         string
	Message       string
	IconFile      string
	SmallIconFile string
	SoundFile     string
	MarkerFile    string
	// ClickURL is an optional URL opened when the notification is tapped
	// (http/https or a custom app scheme).
	ClickURL string
	ID       int
}

// Notify dispatches a notification to the Android Java receiver. It returns
// ErrNoRuntime when the JavaVM could not be located, or an error when the
// runtime methods/context were unavailable. The Java side reports delivery
// status through the marker file named in Notification.MarkerFile.
func Notify(n Notification) error {
	mu.Lock()
	defer mu.Unlock()

	cTitle := C.CString(n.Title)
	defer C.free(unsafe.Pointer(cTitle))
	cMessage := C.CString(n.Message)
	defer C.free(unsafe.Pointer(cMessage))
	cIcon := C.CString(n.IconFile)
	defer C.free(unsafe.Pointer(cIcon))
	cSmall := C.CString(n.SmallIconFile)
	defer C.free(unsafe.Pointer(cSmall))
	cSound := C.CString(n.SoundFile)
	defer C.free(unsafe.Pointer(cSound))
	cMarker := C.CString(n.MarkerFile)
	defer C.free(unsafe.Pointer(cMarker))
	cURL := C.CString(n.ClickURL)
	defer C.free(unsafe.Pointer(cURL))

	errbuf := make([]C.char, 512)

	rc := C.ka_notify(cTitle, cMessage, cIcon, cSmall, cSound, cMarker, cURL,
		C.int(n.ID), &errbuf[0], C.size_t(len(errbuf)))

	switch int(rc) {
	case 0:
		return nil
	case -1:
		return ErrNoRuntime
	default:
		msg := C.GoString(&errbuf[0])
		if msg == "" {
			msg = "notification dispatch failed"
		}
		return errors.New(msg)
	}
}

// ShortcutCommand asks the Java shortcut bridge to pin or remove a native
// launcher shortcut. cmd is "pin" or "remove".
func ShortcutCommand(cmd, id, label, iconPath, profile string) error {
	mu.Lock()
	defer mu.Unlock()

	ccmd := C.CString(cmd)
	defer C.free(unsafe.Pointer(ccmd))
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	clabel := C.CString(label)
	defer C.free(unsafe.Pointer(clabel))
	cicon := C.CString(iconPath)
	defer C.free(unsafe.Pointer(cicon))
	cprofile := C.CString(profile)
	defer C.free(unsafe.Pointer(cprofile))

	errbuf := make([]C.char, 512)
	rc := C.ka_shortcut_command(ccmd, cid, clabel, cicon, cprofile, &errbuf[0], C.size_t(len(errbuf)))
	if int(rc) == -1 {
		return ErrNoRuntime
	}
	if int(rc) != 0 {
		msg := C.GoString(&errbuf[0])
		if msg == "" {
			msg = "shortcut bridge failed"
		}
		return errors.New(msg)
	}
	return nil
}
