//go:build linux && !android

package notify

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/godbus/dbus/v5"
)

func resolveWorkDir(opt string) string {
	if opt != "" {
		return opt
	}

	return filepath.Join(os.TempDir(), "umbralink-notify")
}

func (n *Notifier) showPlatform(p *prepared) error {
	conn, err := dbus.SessionBus()

	if err != nil {
		n.warnf("notification attempted but this client host has no usable desktop session bus (notifications unsupported): %v", err)
		return fmt.Errorf("%w: no session D-Bus: %v", ErrUnsupported, err)
	}

	hints := map[string]dbus.Variant{
		"desktop-entry": dbus.MakeVariant("umbralink"),
		"image-path":    dbus.MakeVariant(p.iconPath),
	}

	if len(p.soundPCM) > 0 {
		if err := playPCM(p.soundPCM); err != nil {
			n.warnf("custom notification sound could not be played locally (%v); delegating it to the notification daemon", err)

			hints["sound-file"] = dbus.MakeVariant(p.soundPath)
		} else {
			// We play the sound ourselves so it works regardless of whether
			// the notification daemon implements the optional sound-file hint.
			hints["suppress-sound"] = dbus.MakeVariant(true)
		}
	}

	obj := conn.Object("org.freedesktop.Notifications", dbus.ObjectPath("/org/freedesktop/Notifications"))

	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		"umbralink", uint32(0), p.iconPath, p.title, p.message, []string{}, hints, int32(-1))

	if call.Err != nil {
		if isMissingNotificationService(call.Err) {
			n.warnf("notification attempted but this client host has no notification daemon (notifications unsupported): %v", call.Err)
			return fmt.Errorf("%w: no notification daemon: %v", ErrUnsupported, call.Err)
		}

		n.warnf("notification failed: %v", call.Err)
		return fmt.Errorf("notify: D-Bus Notify: %w", call.Err)
	}

	return nil
}

func isMissingNotificationService(err error) bool {
	var dbusErr dbus.Error

	if errors.As(err, &dbusErr) {
		switch dbusErr.Name {
		case "org.freedesktop.DBus.Error.ServiceUnknown",
			"org.freedesktop.DBus.Error.NameHasNoOwner",
			"org.freedesktop.DBus.Error.UnknownMethod",
			"org.freedesktop.DBus.Error.UnknownObject":
			return true
		}
	}

	return false
}
