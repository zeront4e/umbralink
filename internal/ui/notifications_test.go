//go:build !nogui

package ui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreNotificationSound(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(filepath.Join("..", "notify", "testdata", "tone.ogg"))

	if err != nil {
		t.Fatal(err)
	}

	name, err := storeNotificationSound(dir, data)

	if err != nil {
		t.Fatalf("storeNotificationSound: %v", err)
	}

	if filepath.Ext(name) != ".ogg" {
		t.Fatalf("stored name %q has wrong extension", name)
	}

	path := filepath.Join(dir, notificationSoundsDir, name)

	stored, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if len(stored) != len(data) {
		t.Fatalf("stored %d bytes, want %d", len(stored), len(data))
	}

	// Same content is content-addressed and reused.
	name2, err := storeNotificationSound(dir, data)

	if err != nil || name2 != name {
		t.Fatalf("second store = %q, %v; want %q", name2, err, name)
	}

	if _, err := storeNotificationSound(dir, []byte("not a sound")); err == nil {
		t.Fatal("invalid sound accepted")
	}
}
