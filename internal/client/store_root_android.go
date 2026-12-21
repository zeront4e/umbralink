//go:build android

package client

import "github.com/zeront4e/umbralink/internal/keepalive"

// appDataDir is the app's private files directory. The package name is the
// fixed -app-id (io.umbralink) used by the Android build, so this path is
// stable for the lifetime of the package.
const appDataDir = "/data/data/io.umbralink/files"

// baseDirRoot is the app's private files directory. gomobile apps run
// without $HOME or $XDG_CONFIG_HOME, so os.UserConfigDir is unusable and the
// private files dir is the canonical writable location. The JNI lookup is
// the primary path (it stays correct if the app id ever changes); the
// constant fallback covers devices where the JavaVM cannot be located from
// the isolated class loader namespace.
func baseDirRoot() (string, error) {
	if dir, err := keepalive.AppDataDir(); err == nil {
		return dir, nil
	}

	return appDataDir, nil
}
