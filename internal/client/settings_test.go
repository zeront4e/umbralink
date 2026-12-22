package client

import (
	"encoding/json"
	"testing"
	"time"
)

// TestSettingsKeepAliveDefaults pins the defaults a settings.json written by
// an older version gets: keep-alive ON, idle cutoff OFF (it must be opted in
// explicitly), a 10 minute idle window, a 30 second maximum reconnect delay.
// A missing field must never silently disable the safety nets.
func TestSettingsKeepAliveDefaults(t *testing.T) {
	var st Settings

	if !st.KeepAliveEnabled() {
		t.Error("KeepAliveEnabled = false, want the default (true)")
	}

	if st.IdleDisconnectEnabled() {
		t.Error("IdleDisconnectEnabled = true, want the default (false)")
	}

	if got, want := st.IdleTimeout(), 10*time.Minute; got != want {
		t.Errorf("IdleTimeout = %s, want %s", got, want)
	}

	if got, want := st.ReconnectMaxDelay(), 30*time.Second; got != want {
		t.Errorf("ReconnectMaxDelay = %s, want %s", got, want)
	}

	if got := st.EffectiveIdleTimeout(); got != 0 {
		t.Errorf("EffectiveIdleTimeout = %s, want 0 (the cutoff is off by default)", got)
	}
}

// TestSettingsExplicitValues exercises the persisted overrides, including the
// explicit "off" states (a pointer is used precisely so false is
// distinguishable from unset).
func TestSettingsExplicitValues(t *testing.T) {
	off := false

	st := Settings{
		KeepAlive:           &off,
		IdleDisconnect:      &off,
		IdleTimeoutMinutes:  intPtr(45),
		ReconnectMaxSeconds: intPtr(90),
	}

	if st.KeepAliveEnabled() {
		t.Error("KeepAliveEnabled = true, want false")
	}

	if st.IdleDisconnectEnabled() {
		t.Error("IdleDisconnectEnabled = true, want false")
	}

	if got, want := st.IdleTimeout(), 45*time.Minute; got != want {
		t.Errorf("IdleTimeout = %s, want %s", got, want)
	}

	if got, want := st.ReconnectMaxDelay(), 90*time.Second; got != want {
		t.Errorf("ReconnectMaxDelay = %s, want %s", got, want)
	}

	if got := st.EffectiveIdleTimeout(); got != 0 {
		t.Errorf("EffectiveIdleTimeout = %s, want 0 when disabled", got)
	}
}

// TestSettingsClampOutOfRange protects the client from a hand-edited file: a
// zero/negative/huge timeout is clamped into the supported range instead of
// disabling the watchdog or hammering the server.
func TestSettingsClampOutOfRange(t *testing.T) {
	zero := 0

	st := Settings{IdleTimeoutMinutes: &zero, ReconnectMaxSeconds: &zero}

	if got, want := st.IdleTimeout(), time.Duration(MinIdleTimeoutMinutes)*time.Minute; got != want {
		t.Errorf("IdleTimeout = %s, want clamped to %s", got, want)
	}

	if got, want := st.ReconnectMaxDelay(), time.Duration(MinReconnectMaxSeconds)*time.Second; got != want {
		t.Errorf("ReconnectMaxDelay = %s, want clamped to %s", got, want)
	}

	huge := 100000

	st = Settings{IdleTimeoutMinutes: &huge, ReconnectMaxSeconds: &huge}

	if got, want := st.IdleTimeout(), time.Duration(MaxIdleTimeoutMinutes)*time.Minute; got != want {
		t.Errorf("IdleTimeout = %s, want clamped to %s", got, want)
	}

	if got, want := st.ReconnectMaxDelay(), time.Duration(MaxReconnectMaxSeconds)*time.Second; got != want {
		t.Errorf("ReconnectMaxDelay = %s, want clamped to %s", got, want)
	}
}

// TestSettingsJSONOmitsUnset verifies the wire format stays backward
// compatible: an unset preference is omitted, so an older build or a manual
// edit still resolves to the default.
func TestSettingsJSONOmitsUnset(t *testing.T) {
	data, err := json.Marshal(Settings{Theme: ThemeDark})
	if err != nil {
		t.Fatal(err)
	}

	want := `{"theme":"dark"}`

	if string(data) != want {
		t.Fatalf("marshaled settings = %s, want %s", data, want)
	}
}

func intPtr(v int) *int { return &v }
