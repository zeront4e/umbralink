//go:build !android

// Package keepalive keeps the umbralink client session alive in the
// background on Android (CPU wake lock + battery-optimization exemption).
// On every other platform it is a no-op so the GUI code path is identical.
package keepalive

import "errors"

// Activate acquires the background keep-alive resources for a live session.
// It may be called from any goroutine.
func Activate() {}

// Deactivate releases the background keep-alive resources. It may be called
// from any goroutine and is safe when nothing was activated.
func Deactivate() {}

// StartForeground starts the Android foreground service that elevates the
// process in the background (no-op on other platforms).
func StartForeground(status string) {}

// StopForeground stops the Android foreground service (no-op on other
// platforms). It is safe when nothing was started.
func StopForeground() {}

// AppDataDir is only meaningful on Android (see keepalive_android.go).
func AppDataDir() (string, error) {
	return "", errors.New("not supported on this platform")
}

// ErrCameraCanceled is returned by CameraCapture when the camera round-trip
// ended without an image (the user canceled). It is declared on every
// platform so UI code can match it with errors.Is.
var ErrCameraCanceled = errors.New("camera capture canceled")
