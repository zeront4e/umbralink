//go:build !nogui

package ui

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/zeront4e/umbralink/internal/platform"
)

// pointerFileName is the file inside the default data directory that records
// a user-chosen data directory (a plain-text absolute path). It must match
// the name the client package writes; the constant is unexported there, so it
// is mirrored here.
const pointerFileName = "umbralink-data-dir"

// fileOwnedByUser reports whether an existing path is owned by the current
// user. It is a variable (not a direct call) so tests can simulate foreign
// ownership without changing real file ownership.
var fileOwnedByUser = platform.UserOwned

// trustedDataDir verifies the resolved data directory before any store is
// opened, and returns the directory to use.
//
// The user-chosen location is recorded in a plain-text pointer file inside
// the default data directory, and the default directory is only created 0700
// at the first save — not at startup. On a shared host a local user who can
// write there can therefore pre-plant a pointer (or a foreign target
// directory) that would make the app load an attacker's identity and server
// list — including entries with verification off — as if they were ours.
//
// The chain is verified link by link:
//
//   - the default directory: it must exist and be ours; a foreign default
//     location has no safe fallback, so the app refuses to start;
//   - the pointer file, when present: a foreign pointer is planted and is
//     ignored (the default directory is used) with a warning;
//   - the resolved directory, when the pointer points elsewhere: a foreign
//     target is ignored (the default directory is used) with a warning; a
//     not-yet-created target is accepted (the stores create it at first
//     save).
//
// Platforms without per-file user ownership skip the check entirely
// (platform.UserOwned reports everything as owned).
func trustedDataDir(l *log.Logger, baseDir, dataDir string) (string, error) {
	owned, err := fileOwnedByUser(baseDir)

	if err != nil {
		return "", fmt.Errorf("cannot verify the settings directory %s: %w", baseDir, err)
	}

	if !owned {
		return "", fmt.Errorf("settings directory %s is not owned by the current user", baseDir)
	}

	if err := checkDirPermissions(baseDir); err != nil {
		return "", err
	}

	pointer := filepath.Join(baseDir, pointerFileName)

	if _, err := os.Stat(pointer); err == nil {
		owned, err := fileOwnedByUser(pointer)

		if err != nil {
			return "", fmt.Errorf("cannot verify the data directory pointer %s: %w", pointer, err)
		}

		if !owned {
			l.Printf("the data directory pointer %s is not owned by the current user; ignoring it and using the default location %s",
				pointer, baseDir)

			return baseDir, nil
		}
	}

	if dataDir != baseDir {
		if _, err := os.Stat(dataDir); err == nil {
			owned, err := fileOwnedByUser(dataDir)

			if err != nil {
				return "", fmt.Errorf("cannot verify the data directory %s: %w", dataDir, err)
			}

			if !owned {
				l.Printf("the data directory %s is not owned by the current user; ignoring the pointer and using the default location %s",
					dataDir, baseDir)

				return baseDir, nil
			}

			if err := checkDirPermissions(dataDir); err != nil {
				l.Printf("the data directory %s has unsafe permissions (%v); ignoring the pointer and using the default location %s",
					dataDir, err, baseDir)

				return baseDir, nil
			}
		}
	}

	return dataDir, nil
}

// checkDirPermissions rejects a directory that is writable by other users
// (group or world), since another local user could then plant store files.
func checkDirPermissions(dir string) error {
	st, err := os.Stat(dir)

	if err != nil {
		return err
	}

	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	if st.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is group/other-writable (mode %04o)", dir, st.Mode().Perm())
	}

	return nil
}

// validateUserDataDir checks a user-chosen data directory before it is
// adopted: absolute, owned by the current user when it exists, and not
// group/other-writable.
func validateUserDataDir(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("data directory must be an absolute path")
	}

	info, err := os.Stat(dir)

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("cannot inspect data directory %s: %w", dir, err)
	}

	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	owned, err := fileOwnedByUser(dir)

	if err != nil {
		return fmt.Errorf("cannot verify data directory %s: %w", dir, err)
	}

	if !owned {
		return fmt.Errorf("data directory %s is not owned by the current user", dir)
	}

	return checkDirPermissions(dir)
}
