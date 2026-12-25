package notify

import (
	"fmt"
	"net/url"
	"strings"
)

// MaxClickURLBytes bounds a notification click URL.
const MaxClickURLBytes = 2048

// blockedClickSchemes are URL schemes that can execute script, read local
// files or launch arbitrary Android components. They are never allowed as a
// notification click target.
var blockedClickSchemes = map[string]bool{
	"javascript":  true,
	"data":        true,
	"file":        true,
	"vbscript":    true,
	"intent":      true,
	"ms-msdt":     true,
	"search-ms":   true,
	"shell":       true,
	"content":     true,
	"android-app": true,
}

// ValidateClickURL checks a notification click target. An empty URL is valid
// (no click action). A non-empty URL must be an absolute URL with a scheme and
// must not use a blocked (script/local/component-launching) scheme. Both
// standard web URLs (http/https) and custom app schemes (e.g. myapp://xyz)
// are accepted.
func ValidateClickURL(raw string) error {
	if raw == "" {
		return nil
	}

	if len(raw) > MaxClickURLBytes {
		return fmt.Errorf("url too long (%d > %d bytes)", len(raw), MaxClickURLBytes)
	}

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == 0x7f {
			return fmt.Errorf("url contains whitespace or control characters")
		}
	}

	u, err := url.Parse(raw)

	if err != nil {
		return fmt.Errorf("url is invalid: %w", err)
	}

	scheme := strings.ToLower(u.Scheme)

	if scheme == "" {
		return fmt.Errorf("url must include a scheme (e.g. https:// or myapp://)")
	}

	if blockedClickSchemes[scheme] {
		return fmt.Errorf("url scheme %q is not allowed", scheme)
	}

	if (scheme == "http" || scheme == "https") && u.Host == "" {
		return fmt.Errorf("url must include a host")
	}

	return nil
}
