package notify

import "testing"

func TestValidateClickURLBlocksLocalExecutionSchemes(t *testing.T) {
	for _, raw := range []string{
		"ms-msdt:/id PCWDiagnostic",
		"search-ms:query=secret",
		"shell:startup",
		"content://com.example.provider/x",
		"android-app://com.example.app",
	} {
		if err := ValidateClickURL(raw); err == nil {
			t.Fatalf("ValidateClickURL(%q) accepted a blocked scheme", raw)
		}
	}
}
