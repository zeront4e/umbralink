//go:build linux && !android

package notify

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/godbus/dbus/v5"
)

// openURLLinux opens a URL with the desktop's default handler. It is a
// variable so tests can observe activation without launching a real browser.
var openURLLinux = func(raw string) error {
	return exec.Command("xdg-open", raw).Start()
}

func resolveWorkDir(opt string) string {
	if opt != "" {
		return opt
	}

	// Prefer the per-user cache directory over a shared /tmp path so another
	// local user cannot pre-create the cache (or symlinks inside it).
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "umbralink", "notify")
	}

	return filepath.Join(os.TempDir(), "umbralink-notify-"+strconv.Itoa(os.Getuid()))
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
			n.warnf("custom notification sound could not be played locally (%v). Delegating it to the notification daemon", err)

			hints["sound-file"] = dbus.MakeVariant(p.soundPath)
		} else {
			// We play the sound ourselves so it works regardless of whether
			// the notification daemon implements the optional sound-file hint.
			hints["suppress-sound"] = dbus.MakeVariant(true)
		}
	}

	var actions []string

	if p.clickURL != "" {
		// Subscribe before Notify so a click cannot race the signal loop.
		n.ensureActionLoop(conn)
		actions = []string{"open", "Open"}
	}

	obj := conn.Object("org.freedesktop.Notifications", dbus.ObjectPath("/org/freedesktop/Notifications"))

	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		"umbralink", uint32(0), p.iconPath, p.title, p.message, actions, hints, int32(-1))

	if call.Err != nil {
		if isMissingNotificationService(call.Err) {
			n.warnf("notification attempted but this client host has no notification daemon (notifications unsupported): %v", call.Err)
			return fmt.Errorf("%w: no notification daemon: %v", ErrUnsupported, call.Err)
		}

		n.warnf("notification failed: %v", call.Err)
		return fmt.Errorf("notify: D-Bus Notify: %w", call.Err)
	}

	if p.clickURL != "" {
		var id uint32
		if err := call.Store(&id); err == nil && id != 0 {
			n.clickMu.Lock()
			if n.clickURLs == nil {
				n.clickURLs = make(map[uint32]string)
			}
			n.clickURLs[id] = p.clickURL
			n.clickMu.Unlock()
		}
	}

	return nil
}

// ensureActionLoop starts the single D-Bus signal listener that maps an
// ActionInvoked signal back to the notification's click URL.
func (n *Notifier) ensureActionLoop(conn *dbus.Conn) {
	n.linkOnce.Do(func() {
		if err := conn.AddMatchSignal(
			dbus.WithMatchInterface("org.freedesktop.Notifications"),
			dbus.WithMatchMember("ActionInvoked"),
		); err != nil {
			n.warnf("notification click actions unavailable (AddMatchSignal failed): %v", err)
			return
		}

		if err := conn.AddMatchSignal(
			dbus.WithMatchInterface("org.freedesktop.Notifications"),
			dbus.WithMatchMember("NotificationClosed"),
		); err != nil {
			n.warnf("notification close signals unavailable: %v", err)
		}

		ch := make(chan *dbus.Signal, 32)
		conn.Signal(ch)

		go n.actionLoop(ch)
	})
}

func (n *Notifier) actionLoop(ch <-chan *dbus.Signal) {
	for sig := range ch {
		if sig == nil {
			continue
		}

		switch sig.Name {
		case "org.freedesktop.Notifications.ActionInvoked":
			if len(sig.Body) < 2 {
				continue
			}

			id, ok := sig.Body[0].(uint32)
			if !ok {
				continue
			}

			key, _ := sig.Body[1].(string)
			if key != "open" {
				continue
			}

			n.clickMu.Lock()
			target := n.clickURLs[id]
			delete(n.clickURLs, id)
			n.clickMu.Unlock()

			if target == "" {
				continue
			}

			go func(u string) {
				if err := openURLLinux(u); err != nil {
					n.warnf("notification click: could not open %q: %v", u, err)
				}
			}(target)
		case "org.freedesktop.Notifications.NotificationClosed":
			if len(sig.Body) < 1 {
				continue
			}

			if id, ok := sig.Body[0].(uint32); ok {
				n.clickMu.Lock()
				delete(n.clickURLs, id)
				n.clickMu.Unlock()
			}
		}
	}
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
