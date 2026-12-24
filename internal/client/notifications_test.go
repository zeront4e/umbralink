package client

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNotificationRateLimitDefaultsAndClamp(t *testing.T) {
	var zero Settings

	count, window := zero.NotificationRateLimit()

	if count != DefaultNotificationMaxPerWindow || window != time.Minute {
		t.Fatalf("defaults = %d/%s, want %d/1m", count, window, DefaultNotificationMaxPerWindow)
	}

	tooLow, tooHigh := 0, 99999
	st := Settings{NotificationMaxPerWindow: &tooLow, NotificationWindowMinutes: &tooHigh}

	count, window = st.NotificationRateLimit()

	if count != MinNotificationMaxPerWindow || window != time.Duration(MaxNotificationWindowMinutes)*time.Minute {
		t.Fatalf("clamped = %d/%s", count, window)
	}

	customCount, customWindow := 25, 5
	st = Settings{NotificationMaxPerWindow: &customCount, NotificationWindowMinutes: &customWindow}

	count, window = st.NotificationRateLimit()

	if count != 25 || window != 5*time.Minute {
		t.Fatalf("custom = %d/%s", count, window)
	}
}

func TestSettingsNotificationPreferencesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := NewSettingsStore(dir)

	if err != nil {
		t.Fatal(err)
	}

	max, window := 7, 3
	in := Settings{
		NotificationMaxPerWindow:  &max,
		NotificationWindowMinutes: &window,
		NotificationMutedServices: map[string]bool{"a/web": true},
		NotificationServiceSounds: map[string]string{"a/web": "abc.wav"},
		NotificationDefaultSound:  "def.ogg",
	}

	if err := store.Save(in); err != nil {
		t.Fatal(err)
	}

	out, err := store.Load()

	if err != nil {
		t.Fatal(err)
	}

	count, win := out.NotificationRateLimit()

	if count != 7 || win != 3*time.Minute || !out.NotificationMutedServices["a/web"] ||
		out.NotificationServiceSounds["a/web"] != "abc.wav" || out.NotificationDefaultSound != "def.ogg" {
		t.Fatalf("round trip lost notification prefs: %+v", out)
	}

	if _, err := NewSettingsStore(filepath.Join(dir, "x")); err != nil {
		t.Fatal(err)
	}
}
