//go:build android

package notify

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/keepalive"
)

func resolveWorkDir(opt string) string {
	if dir, err := keepalive.AppDataDir(); err == nil && dir != "" {
		return filepath.Join(dir, keepalive.NotifyMediaDir)
	}

	if opt != "" {
		return opt
	}

	return filepath.Join(os.TempDir(), "umbralink-notify")
}

func (n *Notifier) showPlatform(p *prepared) error {
	if !keepalive.RuntimeAvailable() {
		n.warnf("notification attempted but the Android runtime bridge is unavailable. Notifications are unsupported on this client host")
		return fmt.Errorf("%w: Android runtime unavailable", ErrUnsupported)
	}

	markersDir := filepath.Join(n.workDir, "markers")

	if err := os.MkdirAll(markersDir, 0o700); err != nil {
		return fmt.Errorf("notify: create marker directory: %w", err)
	}

	n.nextID++

	id := int(n.nextID%2000000000) + 1
	markerName := fmt.Sprintf("%d-%d.done", os.Getpid(), id)
	markerPath := filepath.Join(markersDir, markerName)

	_ = os.Remove(markerPath)

	soundName := ""

	if len(p.soundData) > 0 {
		soundName = filepath.Base(p.soundPath)
	}

	err := keepalive.Notify(keepalive.Notification{
		Title:         p.title,
		Message:       p.message,
		IconFile:      filepath.Base(p.iconPath),
		SmallIconFile: filepath.Base(p.smallIconPath),
		SoundFile:     soundName,
		MarkerFile:    markerName,
		ClickURL:      p.clickURL,
		ID:            id,
	})

	if err != nil {
		if errors.Is(err, keepalive.ErrNoRuntime) {
			n.warnf("notification attempted but the Android runtime could not be reached. Notifications are unsupported on this client host")
			return fmt.Errorf("%w: %v", ErrUnsupported, err)
		}

		n.warnf("notification failed: %v", err)
		return fmt.Errorf("notify: Android notification dispatch: %w", err)
	}

	// The receiver/activity runs on the main thread and writes a small status
	// marker so the Go side can report permission/disabled failures (and log
	// a warning) instead of silently dropping the notification.
	deadline := time.Now().Add(3 * time.Second)

	for {
		if data, readErr := os.ReadFile(markerPath); readErr == nil {
			status := strings.TrimSpace(string(data))

			if status != "" {
				_ = os.Remove(markerPath)

				switch {
				case status == "ok":
					return nil
				case status == "permission-denied":
					n.warnf("notification attempted but POST_NOTIFICATIONS permission is not granted on this Android device")
					return fmt.Errorf("%w: Android POST_NOTIFICATIONS permission not granted", ErrPermissionDenied)
				case status == "disabled":
					n.warnf("notification attempted but notifications are disabled for umbralink in Android settings")
					return fmt.Errorf("%w: Android notifications disabled", ErrDisabled)
				case strings.HasPrefix(status, "error:"):
					msg := strings.TrimSpace(strings.TrimPrefix(status, "error:"))
					if msg == "" {
						msg = "unknown Android notification error"
					}
					n.warnf("notification failed on Android: %s", msg)
					return fmt.Errorf("notify: Android notification failed: %s", msg)
				}
			}
		}

		if time.Now().After(deadline) {
			break
		}

		time.Sleep(20 * time.Millisecond)
	}

	_ = os.Remove(markerPath)
	n.warnf("notification dispatched to Android but no delivery confirmation arrived within 3s (the app may be background-restricted or the notification bridge did not run)")
	return nil
}
