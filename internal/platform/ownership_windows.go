//go:build windows

package platform

import "os"

// UserOwned reports whether the file or directory at path exists. Windows has
// no POSIX uid to compare, so every existing path is reported as owned.
func UserOwned(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		return false, err
	}

	return true, nil
}
