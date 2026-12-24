package config

import (
	"strings"
	"testing"
)

func TestValidateNotificationURL(t *testing.T) {
	for _, raw := range []string{"", "https://example.com", "myapp://xyz", "http://localhost:8080/a"} {
		if err := ValidateNotificationURL(raw); err != nil {
			t.Fatalf("ValidateNotificationURL(%q) = %v", raw, err)
		}
	}

	for _, raw := range []string{"javascript:alert(1)", "file:///etc/passwd", "data:text/html,x", "no-scheme", "intent://x"} {
		if err := ValidateNotificationURL(raw); err == nil {
			t.Fatalf("ValidateNotificationURL(%q) accepted", raw)
		}
	}
}

func TestFileValidateRejectsBadNotificationURL(t *testing.T) {
	f := NewDefault()
	f.Services = []ServiceConfig{{
		Name:            "web",
		Owner:           f.Server.EffectiveName(),
		NotificationURL: "javascript:alert(1)",
		Ports:           []ServicePortConfig{{Port: 80, Protocol: "tcp"}},
	}}

	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "notification-url") {
		t.Fatalf("Validate() = %v, want notification-url error", err)
	}

	f.Services[0].NotificationURL = "myapp://xyz"

	if err := f.Validate(); err != nil {
		t.Fatalf("Validate() with valid notification-url: %v", err)
	}
}
