//go:build !nogui

package ui

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// TestNameValidator checks the peer-name rule (mirrors the server's
// config.ValidateName).
func TestNameValidator(t *testing.T) {
	v := nameValidator("name")

	valid := []string{"a", "client-a", "webui", "host-2", "abc123"}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("nameValidator(%q) = %v, want nil", s, err)
		}
	}

	// Note: "client-" (trailing dash) is intentionally valid — the server's
	// config.ValidateName accepts it, and the validator mirrors it exactly.
	invalid := []string{"", "  ", "Client", "client_a", "-client", "client..a", strings.Repeat("a", 64)}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("nameValidator(%q) = nil, want an error", s)
		}
	}

	// Whitespace around a valid name is trimmed, not an error (the dialog
	// callbacks trim before storing).
	if err := v("  webui  "); err != nil {
		t.Errorf("nameValidator(whitespace-padded) = %v, want nil", err)
	}
}

// TestHostValidator checks the host rule: domain names and IP addresses
// (IPv4 and IPv6), nothing else.
func TestHostValidator(t *testing.T) {
	v := hostValidator("host")

	valid := []string{"localhost", "vpn.example.org", "my-host.example", "192.168.1.10", "127.0.0.1", "::1", "2001:db8::1"}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("hostValidator(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{"", "  ", "exa mple.org", "-host", "host-", "host..example", "http://example.org", "example.org:8443"}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("hostValidator(%q) = nil, want an error", s)
		}
	}
}

// TestPortValidator checks the optional port rule ("" = default).
func TestPortValidator(t *testing.T) {
	v := portValidator()

	if err := v(""); err != nil {
		t.Errorf("portValidator(\"\") = %v, want nil (default)", err)
	}

	valid := []string{"1", "8443", "65535"}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("portValidator(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{"0", "65536", "-1", "abc", "80/tcp"}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("portValidator(%q) = nil, want an error", s)
		}
	}
}

// TestPathValidator checks the optional WebTransport path rule ("" = default).
func TestPathValidator(t *testing.T) {
	v := pathValidator()

	valid := []string{"", "/umbralink", "/umbralink/abc-token"}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("pathValidator(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{"umbralink", "umbralink/abc"}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("pathValidator(%q) = nil, want an error", s)
		}
	}
}

// TestPinValidator checks the optional certificate-pin rule ("" = no pinning).
func TestPinValidator(t *testing.T) {
	v := pinValidator()

	if err := v(""); err != nil {
		t.Errorf("pinValidator(\"\") = %v, want nil (no pinning)", err)
	}

	raw := make([]byte, 32)

	for i := range raw {
		raw[i] = byte(i)
	}

	valid := []string{
		base64.RawStdEncoding.EncodeToString(raw),
		base64.StdEncoding.EncodeToString(raw),
	}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("pinValidator(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{
		base64.RawStdEncoding.EncodeToString(make([]byte, 31)), // wrong length
		base64.RawStdEncoding.EncodeToString(make([]byte, 33)), // wrong length
		"not base64 !!",
	}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("pinValidator(%q) = nil, want an error", s)
		}
	}
}

// TestDescriptionValidator checks the server announcement length cap.
func TestDescriptionValidator(t *testing.T) {
	v := descriptionValidator()

	if err := v(""); err != nil {
		t.Errorf("descriptionValidator(\"\") = %v, want nil", err)
	}

	if err := v(strings.Repeat("a", maxDescription)); err != nil {
		t.Errorf("descriptionValidator(%d chars) = %v, want nil", maxDescription, err)
	}

	if err := v(strings.Repeat("a", maxDescription+1)); err == nil {
		t.Error("descriptionValidator(over the cap) = nil, want an error")
	}
}

// TestParseServicePorts checks the "80/tcp, 53/udp" port-list parser.
func TestParseServicePorts(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		ports, err := parseServicePorts("80/tcp, 53/udp")

		if err != nil {
			t.Fatalf("parseServicePorts = %v", err)
		}

		if len(ports) != 2 || ports[0].Port != 80 || ports[0].Protocol != "tcp" ||
			ports[1].Port != 53 || ports[1].Protocol != "udp" {
			t.Errorf("parseServicePorts = %+v, want 80/tcp 53/udp", ports)
		}

		// Case in the protocol is normalized to lowercase.
		ports, err = parseServicePorts("443/TCP")

		if err != nil || len(ports) != 1 || ports[0].Protocol != "tcp" {
			t.Errorf("parseServicePorts(443/TCP) = %+v, %v; want 443/tcp", ports, err)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		invalid := []string{
			"",
			"   ",
			",,,",
			"80",
			"80/sctp",
			"0/tcp",
			"65536/tcp",
			"abc/tcp",
			"80/tcp, 80",
		}

		for _, s := range invalid {
			if _, err := parseServicePorts(s); err == nil {
				t.Errorf("parseServicePorts(%q) = nil error, want an error", s)
			}
		}
	})

	t.Run("too many", func(t *testing.T) {
		many := make([]string, maxServicePorts+1)

		for i := range many {
			many[i] = "1/tcp"
		}

		if _, err := parseServicePorts(strings.Join(many, ", ")); err == nil {
			t.Error("parseServicePorts(over the cap) = nil error, want an error")
		}
	})
}

// TestServicePortsValidator is the thin wrapper used by the dialog.
func TestServicePortsValidator(t *testing.T) {
	v := servicePortsValidator()

	if err := v("80/tcp"); err != nil {
		t.Errorf("servicePortsValidator(80/tcp) = %v, want nil", err)
	}

	if err := v("nope"); err == nil {
		t.Error("servicePortsValidator(nope) = nil, want an error")
	}
}

// TestServerURLValidator checks the "From URL" field rule: a parseable server
// URL whose host is a domain name or IP address.
func TestServerURLValidator(t *testing.T) {
	v := serverURLValidator()

	valid := []string{
		"https://vpn.example.org:8443/umbralink/tok",
		"vpn.example.org:8443/umbralink/tok",
		"vpn.example.org",
		"192.168.1.10:9000",
		"https://[::1]:8443/x",
	}

	for _, s := range valid {
		if err := v(s); err != nil {
			t.Errorf("serverURLValidator(%q) = %v, want nil", s, err)
		}
	}

	invalid := []string{
		"",
		"https://",             // no host
		"https://exa mple.org", // bad host
		"exa mple.org",         // bad host
		"https://user@host",    // user not allowed
		"https://host?x=1",     // query not allowed
		"https://host#f",       // fragment not allowed
		"https://host:99999",   // port out of range
	}

	for _, s := range invalid {
		if err := v(s); err == nil {
			t.Errorf("serverURLValidator(%q) = nil, want an error", s)
		}
	}
}

// TestServerURLFromFields checks the entry → URL rendering that pre-fills the
// "From URL" form (missing or default port left out, IPv6 bracketed, missing
// slash added).
func TestServerURLFromFields(t *testing.T) {
	cases := []struct {
		host       string
		port       int
		path, want string
	}{
		{"vpn.example.org", protocol.DefaultPort, "", "https://vpn.example.org"}, // default port left out
		{"vpn.example.org", 0, "", "https://vpn.example.org"},                    // missing port left out
		{"vpn.example.org", 9000, "", "https://vpn.example.org:9000"},
		{"vpn.example.org", 9000, "/umbralink/tok", "https://vpn.example.org:9000/umbralink/tok"},
		{"  192.168.1.10  ", 9000, "/umbralink", "https://192.168.1.10:9000/umbralink"},
		{"vpn.example.org", 9000, "umbralink/tok", "https://vpn.example.org:9000/umbralink/tok"}, // missing slash added
		{"::1", 9000, "/x", "https://[::1]:9000/x"},                                              // IPv6 bracketed
		{"", 9000, "/x", ""}, // no host → empty
	}

	for _, c := range cases {
		if got := serverURLFromFields(c.host, c.port, c.path); got != c.want {
			t.Errorf("serverURLFromFields(%q, %d, %q) = %q, want %q",
				c.host, c.port, c.path, got, c.want)
		}
	}
}
