package client

import "testing"

// TestParseServerURL covers the accepted forms (with/without scheme, with/
// without port and path) and the rejected ones (no host, user, query,
// fragment, bad port).
func TestParseServerURL(t *testing.T) {
	cases := []struct {
		in       string
		wantHost string
		wantPort int
		wantPath string
	}{
		{"https://vpn.example.org:8443/umbralink/tok", "vpn.example.org", 8443, "/umbralink/tok"},
		{"vpn.example.org:8443/umbralink/tok", "vpn.example.org", 8443, "/umbralink/tok"},
		{"https://vpn.example.org", "vpn.example.org", 0, ""},
		{"vpn.example.org", "vpn.example.org", 0, ""},
		{"  https://VPN.Example.Org:9000/umbralink  ", "vpn.example.org", 9000, "/umbralink"},
		{"192.168.1.10:8443", "192.168.1.10", 8443, ""},
		{"https://192.168.1.10/", "192.168.1.10", 0, ""},
		{"[::1]:8443", "::1", 8443, ""},
		{"https://[::1]:9000/x", "::1", 9000, "/x"},
	}

	for _, c := range cases {
		host, port, path, err := ParseServerURL(c.in)

		if err != nil {
			t.Errorf("ParseServerURL(%q) error = %v, want none", c.in, err)
			continue
		}

		if host != c.wantHost || port != c.wantPort || path != c.wantPath {
			t.Errorf("ParseServerURL(%q) = (%q, %d, %q), want (%q, %d, %q)",
				c.in, host, port, path, c.wantHost, c.wantPort, c.wantPath)
		}
	}

	for _, in := range []string{
		"", "   ",
		"https://", "https://:8443",
		"https://user@vpn.example.org",
		"https://vpn.example.org?x=1",
		"https://vpn.example.org#f",
		"https://vpn.example.org:99999",
		"https://vpn.example.org:abc",
	} {
		if _, _, _, err := ParseServerURL(in); err == nil {
			t.Errorf("ParseServerURL(%q) succeeded, want an error", in)
		}
	}
}
