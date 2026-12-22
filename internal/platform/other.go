// Package platform provides best-effort access to native platform features.
//
// The default implementation (other.go) reports everything as unavailable,
// so the app falls back to plain passphrase prompts and image file uploads.
// The Android implementation (android.go, build tag "android") adds:
//
//   - a native credential store (Termux:API "keychain" when installed), so
//     the identity passphrase can be stored under the OS-protected keychain
//     and unlocked via the device's credential/biometric prompt;
//   - camera capture for QR scanning: the app's own process launches the
//     system camera through a native intent and receives the image through a
//     MediaStore entry (the shell activity-manager launch is denied by
//     current Android and is kept only as a fallback for devices where the
//     runtime cannot be located).
//
// All functions degrade gracefully: when a feature is unavailable the app
// uses the portable fallback.
//go:build !android

package platform

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// IsAndroid reports whether the app runs on Android (the gomobile build).
func IsAndroid() bool {
	return false
}

// TempDir returns a directory the app can reliably write scratch files to.
// The portable implementation is the OS temp directory (writable on
// desktop; on Android the app uses its private storage instead).
func TempDir() string { return os.TempDir() }

// NativeAuthAvailable reports whether native device authentication (e.g.
// Android biometrics via a protected keychain) can be used to unlock the
// identity passphrase.
func NativeAuthAvailable() bool {
	return false
}

// PromptNativeAuth requests the OS credential/biometric prompt. It returns
// nil when the user successfully authenticated, or ErrUnavailable when the
// platform has no such mechanism.
func PromptNativeAuth(reason string) error {
	return ErrUnavailable
}

// SecretSet stores a secret under key in the native credential store.
func SecretSet(key, value string) error {
	return ErrUnavailable
}

// SecretGet retrieves a secret previously stored with SecretSet. ok is false
// when the key does not exist.
func SecretGet(key string) (value string, ok bool, err error) {
	return "", false, ErrUnavailable
}

// CameraAvailable reports whether the system camera can be launched to
// capture an image file.
func CameraAvailable() bool {
	return false
}

// CameraCapture launches the system camera and waits up to timeout for a
// captured image at outPath.
func CameraCapture(outPath string, timeout time.Duration) error {
	return ErrUnavailable
}

// OpenURL opens a URL with the default web browser of the operating system
// (open / xdg-open / url.dll). It is best-effort: it returns ErrUnavailable
// when the platform has no generic mechanism (or it cannot be located), in
// which case the app should fall back to showing the URL. The browser is
// started detached, so this returns as soon as the launch succeeds.
func OpenURL(url string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		bin, err := exec.LookPath("xdg-open")

		if err != nil {
			return ErrUnavailable
		}

		cmd = exec.Command(bin, url)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}

	// Reap the launcher when it exits (open / xdg-open fork the browser and
	// exit), so repeated launches do not accumulate zombie processes.
	go func() { _, _ = cmd.Process.Wait() }()

	return nil
}
