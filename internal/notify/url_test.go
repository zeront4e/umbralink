package notify

import "testing"

func TestValidateClickURL(t *testing.T) {
	valid := []string{
		"",
		"https://example.com",
		"http://example.com/path?q=1#frag",
		"myapp://xyz",
		"myapp://host/path",
		"mailto:admin@example.com",
	}

	for _, raw := range valid {
		if err := ValidateClickURL(raw); err != nil {
			t.Fatalf("ValidateClickURL(%q) = %v, want nil", raw, err)
		}
	}

	invalid := []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,hi",
		"file:///etc/passwd",
		"vbscript:msgbox(1)",
		"intent://scan/#Intent;scheme=zxing;end",
		"/relative/path",
		"no-scheme",
		"https://",
		"http://",
		"https://example.com/a b",
		"https://example.com/\n",
		"https://example.com/" + strings2049(),
	}

	for _, raw := range invalid {
		if err := ValidateClickURL(raw); err == nil {
			t.Fatalf("ValidateClickURL(%q) accepted, want error", raw)
		}
	}
}

func strings2049() string {
	b := make([]byte, 2049)

	for i := range b {
		b[i] = 'a'
	}

	return string(b)
}
