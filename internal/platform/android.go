//go:build android

package platform

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/keepalive"
)

// IsAndroid reports whether the app runs on Android (the gomobile build).
func IsAndroid() bool {
	return true
}

// TempDir returns a directory the app can reliably write scratch files to.
// os.TempDir() resolves to /tmp on Android, which is owned by shell and not
// writable by the app, so the app's private files dir is used instead.
func TempDir() string {
	if d, err := keepalive.AppDataDir(); err == nil {
		return filepath.Join(d, "cache")
	}

	return os.TempDir()
}

// termuxKeychainPath is the keychain binary inside the Termux:API install.
const termuxKeychainPath = "/data/data/com.termux.files/usr/bin/keychain"

// keychainCmd is the Termux:API keychain binary, which stores secrets in the
// Android keystore and gates retrieval behind the device's credential or
// biometric prompt. The absolute Termux path is preferred over PATH
// resolution: the binary receives the typed identity passphrase on stdin, so
// a shadowing `keychain` planted earlier on PATH would capture it. PATH is
// only consulted when the Termux:API install is not present.
func keychainCmd() string {
	if _, err := os.Stat(termuxKeychainPath); err == nil {
		return termuxKeychainPath
	}

	if p, err := exec.LookPath("keychain"); err == nil {
		return p
	}

	return termuxKeychainPath
}

// NativeAuthAvailable reports whether the Termux:API keychain (which gates
// retrieval behind the device credential/biometric prompt) is installed.
func NativeAuthAvailable() bool {
	if _, err := exec.LookPath("keychain"); err == nil {
		return true
	}

	_, err := os.Stat("/data/data/com.termux.files/usr/bin/keychain")

	return err == nil
}

// PromptNativeAuth signals that a native-auth-gated secret may be requested.
// On Android the actual prompt happens when SecretGet is called (the keychain
// triggers the device credential/biometric check), so this returns nil when
// the keychain is available.
func PromptNativeAuth(reason string) error {
	if !NativeAuthAvailable() {
		return ErrUnavailable
	}

	return nil
}

// SecretSet stores a secret in the keychain (prompts for the device
// credential/biometric confirmation).
func SecretSet(key, value string) error {
	if !NativeAuthAvailable() {
		return ErrUnavailable
	}

	cmd := exec.Command(keychainCmd(), "set", key)

	cmd.Stdin = stringReader(value)

	if out, err := cmd.CombinedOutput(); err != nil {
		if s := execOutputForError(out); s != "" {
			return fmt.Errorf("keychain set: %w: %s", err, s)
		}

		return fmt.Errorf("keychain set: %w", err)
	}

	return nil
}

// SecretGet retrieves a secret from the keychain (triggers the device
// credential/biometric prompt).
func SecretGet(key string) (value string, ok bool, err error) {
	if !NativeAuthAvailable() {
		return "", false, ErrUnavailable
	}

	out, err := exec.Command(keychainCmd(), "get", key).Output()

	if err != nil {
		var exitErr *exec.ExitError

		if errors.As(err, &exitErr) {
			// non-zero exit with no output typically means "not found" or
			// the user denied the prompt
			return "", false, nil
		}

		return "", false, fmt.Errorf("keychain get: %w", err)
	}

	return string(out), true, nil
}

// CameraAvailable reports whether the system camera can be launched: either
// through the native intent bridge (the Android runtime is locatable) or the
// activity-manager shell fallback.
func CameraAvailable() bool {
	if keepalive.RuntimeAvailable() {
		return true
	}

	if _, err := exec.LookPath("am"); err == nil {
		return true
	}

	_, err := os.Stat("/system/bin/am")

	return err == nil
}

// CameraCapture launches the system camera and waits up to timeout for the
// captured image at outPath. It prefers the native intent bridge (launched
// from the app's own process, image returned via a MediaStore entry - the
// shell launch is denied by current Android, see cameraCaptureShell) and
// falls back to the shell when the runtime is not locatable.
func CameraCapture(outPath string, timeout time.Duration) error {
	if keepalive.RuntimeAvailable() {
		err := keepalive.CameraCapture(outPath, timeout)

		if !errors.Is(err, keepalive.ErrNoRuntime) {
			return err
		}
	}

	return cameraCaptureShell(outPath, timeout)
}

// OpenURL opens a URL in the default web browser. It prefers the native
// intent bridge (an ACTION_VIEW intent launched from the app's own process,
// the shell launch being denied by current Android, see cameraCaptureShell)
// and falls back to the shell's activity manager when the runtime is not
// locatable.
func OpenURL(url string) error {
	if keepalive.RuntimeAvailable() {
		err := keepalive.OpenURL(url)

		if !errors.Is(err, keepalive.ErrNoRuntime) {
			return err
		}
	}

	if _, err := exec.LookPath("am"); err != nil {
		if _, err := os.Stat("/system/bin/am"); err != nil {
			return ErrUnavailable
		}
	}

	cmd := exec.Command("am", "start", "-a", "android.intent.action.VIEW", "-d", url)

	// The activity manager can print a large Java stack trace on failure. Cap
	// it so the error stays readable in the UI (see execOutputForError).
	if out, err := cmd.CombinedOutput(); err != nil {
		if s := execOutputForError(out); s != "" {
			return fmt.Errorf("open browser: %w: %s", err, s)
		}

		return fmt.Errorf("open browser: %w", err)
	}

	return nil
}

// cameraCaptureShell is the portable fallback: it asks the shell's activity
// manager to start the camera. On current Android this is rejected with a
// SecurityException ("package=com.android.shell does not belong to
// uid=<app>"), because am presents itself to the activity manager as the
// shell package running under the app's uid - an identity mismatch that is
// denied outright. It is kept only for devices where the Android runtime
// cannot be located, where a working launch beats a SecurityException.
func cameraCaptureShell(outPath string, timeout time.Duration) error {
	if _, err := exec.LookPath("am"); err != nil {
		if _, err := os.Stat("/system/bin/am"); err != nil {
			return ErrUnavailable
		}
	}

	uri := "file://" + outPath

	cmd := exec.Command("am", "start", "-a", "android.media.action.IMAGE_CAPTURE",
		"--eu", "android.media.EXTRA_OUTPUT", uri)

	// The activity manager can print a large Java stack trace on failure. Cap
	// it so the error stays readable in the UI (see execOutputForError).
	if out, err := cmd.CombinedOutput(); err != nil {
		if s := execOutputForError(out); s != "" {
			return fmt.Errorf("launch camera: %w: %s", err, s)
		}

		return fmt.Errorf("launch camera: %w", err)
	}

	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if st, err := os.Stat(outPath); err == nil && st.Size() > 0 {
			return nil
		}

		time.Sleep(200 * time.Millisecond)
	}

	return errors.New("camera capture timed out")
}

func stringReader(s string) io.Reader { return strings.NewReader(s) }
