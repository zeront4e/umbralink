// Package platform provides best-effort access to native platform features.
//
// The default implementation (other.go, all non-Android platforms) reports
// everything as unavailable, so the app falls back to plain passphrase
// prompts and image file uploads. The Android implementation (android.go,
// build tag "android") adds:
//
//   - a native credential store (Termux:API "keychain" when installed), so
//     the identity passphrase can be stored under the OS-protected keychain
//     and unlocked via the device's credential/biometric prompt;
//   - camera capture for QR scanning: the app's own process launches the
//     system camera through a native intent and receives the image through a
//     MediaStore entry (the shell activity-manager launch is denied by
//     current Android and is kept only as a fallback for devices where the
//     runtime cannot be located);
//   - OpenURL: the OS default web browser is opened for a URL (on Android
//     through an ACTION_VIEW intent from the app's own context).
//
// All functions degrade gracefully: when a feature is unavailable the app
// uses the portable fallback.
package platform

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrUnavailable is returned when a native feature is not available on this
// platform (the app should fall back to a portable mechanism).
var ErrUnavailable = errors.New("platform: feature not available on this platform")

// execOutputLimit bounds how much raw shell output is embedded in an error.
// The Android shell is chatty: `am start` failures can dump a multi-KB Java
// stack trace from the activity manager, and that must not end up in a
// user-facing message (it would flood the status bar or a dialog).
const execOutputLimit = 240

// execOutputForError collapses and caps raw command output so it is safe to
// embed in an error message. Whitespace runs are folded to single spaces and
// the result is truncated to execOutputLimit. An empty (or whitespace-only)
// output yields the empty string, so callers can omit the ": <output>" suffix.
func execOutputForError(out []byte) string {
	s := strings.Join(strings.Fields(string(out)), " ")

	if len(s) > execOutputLimit {
		cut := execOutputLimit

		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}

		s = s[:cut] + "…"
	}

	return s
}

// SecretKeyIdentity is the keychain key under which the identity passphrase
// is stored.
const SecretKeyIdentity = "umbralink/identity-passphrase"
