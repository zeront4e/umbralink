//go:build !android

package client

import "os"

// baseDirRoot is the per-user configuration directory.
func baseDirRoot() (string, error) {
	return os.UserConfigDir()
}
