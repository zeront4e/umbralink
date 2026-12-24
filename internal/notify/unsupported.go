//go:build !linux && !windows && !android

package notify

import (
	"fmt"
	"os"
	"path/filepath"
)

func resolveWorkDir(opt string) string {
	if opt != "" {
		return opt
	}

	return filepath.Join(os.TempDir(), "umbralink-notify")
}

func (n *Notifier) showPlatform(p *prepared) error {
	n.warnf("notification attempted (title %q) but this client host does not support notifications (unsupported platform)", p.title)
	return fmt.Errorf("%w: unsupported platform", ErrUnsupported)
}
