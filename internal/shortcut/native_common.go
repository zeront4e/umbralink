package shortcut

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
)

// OpenCommand is the internal CLI verb a native shortcut launches.
const OpenCommand = "shortcut-open"

func launchArgs(profile, id string) []string {
	return []string{OpenCommand, "--profile", profile, id}
}

func shortcutIcon(rec Shortcut) ([]byte, error) {
	if rec.Icon != "" {
		if data, err := base64.StdEncoding.DecodeString(rec.Icon); err == nil && len(data) > 0 {
			return data, nil
		}
	}

	icon := IconFor("")
	if len(icon) == 0 {
		return nil, fmt.Errorf("shortcut: no icon available")
	}

	return icon, nil
}

func writePrivateFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".shortcut-*.tmp")
	if err != nil {
		return err
	}

	name := tmp.Name()
	defer os.Remove(name)

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(name, path)
}
