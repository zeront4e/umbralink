package client

// sanitizeClientLog prepares server- or peer-influenced text for the client
// logbook. The logbook UI renders one entry per line. An attacker-controlled
// newline or control character could otherwise forge log lines, and an
// oversized string could bloat the history. The text is capped at maxBytes and
// every control character is replaced with '?'.
func sanitizeClientLog(s string, maxBytes int) string {
	if maxBytes > 0 && len(s) > maxBytes {
		s = s[:maxBytes]
	}

	if s == "" {
		return ""
	}

	needs := false

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			needs = true

			break
		}
	}

	if !needs {
		return s
	}

	out := make([]byte, len(s))

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			out[i] = '?'
		} else {
			out[i] = c
		}
	}

	return string(out)
}
