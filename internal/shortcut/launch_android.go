//go:build android

package shortcut

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LaunchQueue watches the app-private directory where ShortcutLaunchActivity
// records pinned-shortcut activations. The returned channel closes when done
// closes. It is nil on hosts that deliver activations differently.
func LaunchQueue(profile string, done <-chan struct{}) <-chan string {
	out := make(chan string, 8)
	go func() {
		defer close(out)
		dir := filepath.Join(profile, "shortcut-launch")

		for {
			entries, _ := os.ReadDir(dir)
			for _, entry := range entries {
				id := strings.TrimSpace(entry.Name())
				if !entry.IsDir() && ValidID(id) {
					path := filepath.Join(dir, id)
					if err := os.Remove(path); err == nil {
						select {
						case out <- id:
						case <-done:
							return
						}
					}
				}
			}

			select {
			case <-done:
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	}()

	return out
}
