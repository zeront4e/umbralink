//go:build android

package shortcut

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/keepalive"
)

type androidNative struct {
	launch Launch
}

// NewNative returns the Android pinned-shortcut backend.
func NewNative(launch Launch) Native {
	return &androidNative{launch: launch}
}

func (n *androidNative) Platform() string { return "Android home screen" }

func (n *androidNative) Supported() bool {
	return n.launch.Profile != "" && n.launch.WorkDir != ""
}

func (n *androidNative) statusPath(id string) string {
	return filepath.Join(n.launch.WorkDir, "shortcut-status", id)
}

func (n *androidNative) Exists(id string) bool {
	if !ValidID(id) {
		return false
	}

	data, err := os.ReadFile(n.statusPath(id))
	if err != nil {
		return false
	}

	return strings.TrimSpace(string(data)) == "pinned"
}

func (n *androidNative) Install(rec Shortcut) error {
	if !n.Supported() {
		return ErrUnsupported
	}

	icon, err := shortcutIcon(rec)
	if err != nil {
		return err
	}

	iconPath := filepath.Join(n.launch.WorkDir, "shortcuts", "icons", rec.ID+".png")
	if err := writePrivateFile(iconPath, icon, 0o600); err != nil {
		return fmt.Errorf("shortcut: cache icon: %w", err)
	}

	if err := keepalive.ShortcutCommand("pin", rec.ID, rec.Label, iconPath, n.launch.Profile); err != nil {
		if errors.Is(err, keepalive.ErrNoRuntime) {
			return fmt.Errorf("%w: %v", ErrUnsupported, err)
		}
		return fmt.Errorf("shortcut: request launcher pin: %w", err)
	}

	// The launcher asks the user asynchronously. The pin receiver writes the
	// final state to statusPath; until then Exists returns false and the UI
	// offers to request it again.
	return ErrPinRequested
}

func (n *androidNative) Remove(id string) error {
	if !ValidID(id) || !n.Supported() {
		return nil
	}

	if err := keepalive.ShortcutCommand("remove", id, "", "", n.launch.Profile); err != nil {
		if errors.Is(err, keepalive.ErrNoRuntime) {
			return nil
		}
		return fmt.Errorf("shortcut: remove launcher pin: %w", err)
	}

	// The bridge activity performs the removal asynchronously. Confirm it
	// before dropping the stored record, so a failed call can be retried.
	for i := 0; i < 20; i++ {
		if data, err := os.ReadFile(n.statusPath(id)); err == nil && strings.TrimSpace(string(data)) == "removed" {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}

	return errors.New("shortcut: the launcher did not confirm removal. Remove the home-screen icon manually")
}
