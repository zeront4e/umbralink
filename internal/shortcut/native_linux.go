//go:build linux && !android

package shortcut

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type linuxNative struct {
	launch Launch
}

// refreshApplicationsMenu is replaced in tests. Desktop environments monitor
// the applications directory, but KDE additionally reads a KSycoca cache and
// keeps showing a removed entry until kbuildsycoca rebuilds it.
var refreshApplicationsMenu = refreshLinuxApplicationsMenu

func refreshLinuxApplicationsMenu(dir string) error {
	if bin, err := exec.LookPath("update-desktop-database"); err == nil && dir != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = exec.CommandContext(ctx, bin, dir).Run()
		cancel()
	}

	for _, name := range []string{"kbuildsycoca6", "kbuildsycoca5", "kbuildsycoca4"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, firstErr := exec.CommandContext(ctx, bin, "--noincremental").CombinedOutput()
		cancel()
		if firstErr != nil {
			// Older releases do not accept the option; the plain rebuild
			// still invalidates the menu cache.
			ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
			out, firstErr = exec.CommandContext(ctx, bin).CombinedOutput()
			cancel()
		}
		if firstErr != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				msg = ": " + msg
			}
			return fmt.Errorf("%s failed: %v%s", name, firstErr, msg)
		}

		return nil
	}

	return nil
}

// NewNative returns the freedesktop.org shortcut backend.
func NewNative(launch Launch) Native {
	return &linuxNative{launch: launch}
}

func (n *linuxNative) Platform() string { return "Linux application menu" }

func (n *linuxNative) Supported() bool { return n.launch.Executable != "" && applicationsDir() != "" }

func (n *linuxNative) path(id string) string {
	return filepath.Join(applicationsDir(), "umbralink-shortcut-"+id+".desktop")
}

func (n *linuxNative) Exists(id string) bool {
	if !ValidID(id) {
		return false
	}

	_, err := os.Stat(n.path(id))

	return err == nil
}

func (n *linuxNative) Install(rec Shortcut) error {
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

	args := append([]string{n.launch.Executable}, launchArgs(n.launch.Profile, rec.ID)...)
	quoted := make([]string, 0, len(args))

	for _, arg := range args {
		quoted = append(quoted, desktopQuote(arg))
	}

	content := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Version=1.0",
		"Name=" + desktopValue(rec.Label),
		"Comment=" + desktopValue("Open "+rec.Service.Service+" through umbralink"),
		"Exec=" + strings.Join(quoted, " "),
		"Icon=" + desktopValue(iconPath),
		"Terminal=false",
		"StartupNotify=true",
		"Categories=Network;",
		"",
	}, "\n")

	if err := writePrivateFile(n.path(rec.ID), []byte(content), 0o600); err != nil {
		return fmt.Errorf("shortcut: install application entry: %w", err)
	}

	if err := refreshApplicationsMenu(applicationsDir()); err != nil {
		return fmt.Errorf("shortcut: application entry installed, but the menu could not be refreshed: %w", err)
	}

	return nil
}

func (n *linuxNative) Remove(id string) error {
	if !ValidID(id) {
		return nil
	}

	err := os.Remove(n.path(id))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("shortcut: remove application entry: %w", err)
	}

	if err := refreshApplicationsMenu(applicationsDir()); err != nil {
		return fmt.Errorf("shortcut: application entry removed, but the menu could not be refreshed: %w", err)
	}

	return nil
}

func applicationsDir() string {
	if data := os.Getenv("XDG_DATA_HOME"); data != "" {
		return filepath.Join(data, "applications")
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}

	return filepath.Join(home, ".local", "share", "applications")
}

func desktopValue(s string) string {
	// Newlines are rejected by validation; escape the two remaining special
	// characters in a desktop-file value.
	return strings.NewReplacer(`\`, `\\`, "\t", `\t`).Replace(s)
}

// desktopQuote quotes one Exec argument according to the desktop-entry
// specification. Percent signs are doubled so they are never interpreted as
// field codes.
func desktopQuote(arg string) string {
	var b strings.Builder
	b.WriteByte('"')

	for _, r := range arg {
		switch r {
		case '"', '`', '$', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '%':
			b.WriteString("%%")
		default:
			b.WriteRune(r)
		}
	}

	b.WriteByte('"')

	return b.String()
}
