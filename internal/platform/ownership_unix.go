//go:build !windows

package platform

import (
	"os"
	"syscall"
)

// UserOwned reports whether the file or directory at path exists and is owned
// by the current user. A missing path is reported as an error so the caller
// can distinguish "absent" from "someone else's".
func UserOwned(path string) (bool, error) {
	st, err := os.Stat(path)

	if err != nil {
		return false, err
	}

	uid := os.Getuid()

	if uid < 0 {
		return true, nil
	}

	sys, ok := st.Sys().(*syscall.Stat_t)

	if !ok {
		return true, nil
	}

	return int(sys.Uid) == uid, nil
}
