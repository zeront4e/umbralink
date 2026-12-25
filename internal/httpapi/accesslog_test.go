package httpapi

import (
	"strings"
	"testing"
)

func TestSanitizeLogValueCapsAndStripsControls(t *testing.T) {
	got := sanitizeLogValue("/api/\nFAKE\r\x00"+strings.Repeat("x", 600), 512)

	if strings.ContainsAny(got, "\n\r\x00") {
		t.Fatalf("sanitized endpoint still has control characters: %q", got)
	}

	if len(got) != 512 {
		t.Fatalf("sanitized endpoint length = %d, want 512", len(got))
	}
}
