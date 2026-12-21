package main

import (
	"strings"
	"testing"
)

// TestAuditServiceSpecNamesAreValidated covers the console client's -service
// name check: names get the same rules the server enforces (lowercase label,
// max 63 characters), so a bad name fails locally with a per-name error
// instead of surfacing later at announce time.
func TestAuditServiceSpecNamesAreValidated(t *testing.T) {
	// A valid name parses.
	svcs, err := parseServiceSpecs([]string{"web:8080/tcp"})

	if err != nil || len(svcs) != 1 || svcs[0].Name != "web" {
		t.Fatalf("parseServiceSpecs(valid) = %+v, %v; want the service", svcs, err)
	}

	for _, spec := range []string{
		"Web:8080/tcp",                        // uppercase
		"-web:8080/tcp",                       // leading dash
		"web space:8080/tcp",                  // space
		strings.Repeat("a", 64) + ":8080/tcp", // over the 63-character limit
	} {
		if _, err := parseServiceSpecs([]string{spec}); err == nil {
			t.Errorf("parseServiceSpecs(%q) succeeded, want a name error", spec)
		} else if !strings.Contains(err.Error(), spec) {
			t.Errorf("error %q does not name the offending spec", err)
		}
	}
}
