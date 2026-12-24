//go:build linux && !android

package notify

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestActionLoopOpensClickURL(t *testing.T) {
	orig := openURLLinux
	defer func() { openURLLinux = orig }()

	var (
		mu     sync.Mutex
		opened []string
	)

	done := make(chan struct{})

	openURLLinux = func(raw string) error {
		mu.Lock()
		opened = append(opened, raw)
		mu.Unlock()
		close(done)
		return nil
	}

	n := New(Options{WorkDir: t.TempDir(), Logger: log.New(&bytes.Buffer{}, "", 0)})
	n.clickURLs = map[uint32]string{7: "https://example.com/page", 8: "myapp://xyz"}

	ch := make(chan *dbus.Signal, 8)

	go n.actionLoop(ch)

	// Wrong action key must not open anything.
	ch <- &dbus.Signal{
		Name: "org.freedesktop.Notifications.ActionInvoked",
		Body: []interface{}{uint32(8), "other"},
	}

	// Closing a notification forgets its URL.
	ch <- &dbus.Signal{
		Name: "org.freedesktop.Notifications.NotificationClosed",
		Body: []interface{}{uint32(8), uint32(2)},
	}

	// Clicking the known id with the open action opens its URL once.
	ch <- &dbus.Signal{
		Name: "org.freedesktop.Notifications.ActionInvoked",
		Body: []interface{}{uint32(7), "open"},
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("click URL was not opened")
	}

	// A second click for the same id does nothing (entry consumed).
	ch <- &dbus.Signal{
		Name: "org.freedesktop.Notifications.ActionInvoked",
		Body: []interface{}{uint32(7), "open"},
	}

	ch <- &dbus.Signal{
		Name: "org.freedesktop.Notifications.ActionInvoked",
		Body: []interface{}{uint32(8), "open"},
	}

	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()

	if len(opened) != 1 || opened[0] != "https://example.com/page" {
		t.Fatalf("opened = %v, want only the first URL", opened)
	}
}
