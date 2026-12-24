//go:build linux && !android

package notify

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestMissingNotificationServiceDetection(t *testing.T) {
	if !isMissingNotificationService(dbus.Error{
		Name: "org.freedesktop.DBus.Error.ServiceUnknown",
	}) {
		t.Fatal("ServiceUnknown not recognized as missing daemon")
	}

	if isMissingNotificationService(dbus.Error{Name: "org.freedesktop.DBus.Error.Failed"}) {
		t.Fatal("generic D-Bus failure misclassified")
	}
}

func TestShowWithoutSessionBusWarnsAndReturnsUnsupported(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/umbralink-test-bus")
	t.Setenv("XDG_RUNTIME_DIR", "/nonexistent/umbralink-test-runtime")

	var logs bytes.Buffer

	n := New(Options{
		WorkDir: t.TempDir(),
		Logger:  log.New(&logs, "", 0),
	})

	err := n.Show(Request{Title: "hello", Message: "world"})

	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}

	if !strings.Contains(logs.String(), "warning: notification:") {
		t.Fatalf("expected warning log, got %q", logs.String())
	}
}
