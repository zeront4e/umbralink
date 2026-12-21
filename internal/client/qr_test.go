package client

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
)

// TestParseQRServerRejectsInsecure covers the QR import path: a payload that
// disables certificate verification is refused, because whoever supplied the
// code would otherwise be able to intercept the connection.
func TestParseQRServerRejectsInsecure(t *testing.T) {
	payload, err := json.Marshal(QRServer{
		App:      "umbralink",
		V:        1,
		Host:     "vpn.example.org",
		Port:     8443,
		Insecure: true,
	})

	if err != nil {
		t.Fatal(err)
	}

	if _, err := ParseQRServer(string(payload)); err == nil {
		t.Fatal("ParseQRServer accepted insecure: true")
	} else if !strings.Contains(err.Error(), "insecure") {
		t.Fatalf("error = %v, want it to mention insecure", err)
	}
}

func TestParseQRServerAcceptsPinnedServer(t *testing.T) {
	payload, err := json.Marshal(QRServer{
		App:  "umbralink",
		V:    1,
		Host: "vpn.example.org",
		Port: 8443,
		Pin:  "abc123",
	})

	if err != nil {
		t.Fatal(err)
	}

	entry, err := ParseQRServer(string(payload))

	if err != nil {
		t.Fatalf("ParseQRServer: %v", err)
	}

	if entry.Host != "vpn.example.org" || entry.Port != 8443 || entry.Pin != "abc123" {
		t.Fatalf("entry = %+v", entry)
	}
}

// TestParseQRServerRequiresApp covers the app-field requirement: a payload
// from another app (or without the field) is not a umbralink server address.
func TestParseQRServerRequiresApp(t *testing.T) {
	cases := map[string]string{
		"wrong app": `{"app":"other-app","v":1,"host":"vpn.example.org"}`,
		"no app":    `{"v":1,"host":"vpn.example.org"}`,
	}
	for name, payload := range cases {
		if _, err := ParseQRServer(payload); err == nil {
			t.Fatalf("%s: ParseQRServer accepted payload without umbralink app", name)
		}
	}
}

// TestParseQRServerValidatesHost covers the host validation of both payload
// forms: JSON hosts and the bare host/host:port shorthand must be dialable
// addresses, not arbitrary text.
func TestParseQRServerValidatesHost(t *testing.T) {
	validShorthand := []string{
		"vpn.example.org",
		"vpn.example.org:8443",
		"192.168.1.10",
		"192.168.1.10:9000",
		"127.0.0.1:8443",
		"[::1]:8443",
		"[fe80::1]",
	}

	for _, in := range validShorthand {
		e, err := ParseQRServer(in)

		if err != nil {
			t.Fatalf("ParseQRServer(%q): %v", in, err)
		}

		got := e.Host

		if e.Port != 0 {
			got = net.JoinHostPort(e.Host, fmt.Sprint(e.Port))
		} else if strings.HasPrefix(in, "[") {
			got = "[" + e.Host + "]"
		}

		if e.Host != in && got != in {
			t.Fatalf("ParseQRServer(%q) = host %q port %d", in, e.Host, e.Port)
		}
	}

	invalidShorthand := []string{
		"bad host",
		"host\tname",
		"host\r\nname",
		"host\x00name",
		"host:99999",
		"host:abc",
		"-host.example.org",
		"host..example.org",
		"under_score.example.org",
	}

	for _, in := range invalidShorthand {
		if _, err := ParseQRServer(in); err == nil {
			t.Fatalf("ParseQRServer(%q) succeeded, want an error", in)
		}
	}

	jsonCases := map[string]string{
		"whitespace host": `{"app":"umbralink","host":"bad host"}`,
		"control host":    `{"app":"umbralink","host":"host\x00name"}`,
		"bad port host":   `{"app":"umbralink","host":"vpn.example.org:99999"}`,
		"garbage host":    `{"app":"umbralink","host":"-x..y_"}`,
		"valid host":      `{"app":"umbralink","host":"vpn.example.org"}`,
		"valid ip":        `{"app":"umbralink","host":"10.0.0.2"}`,
	}

	for name, payload := range jsonCases {
		_, err := ParseQRServer(payload)

		if strings.HasPrefix(name, "valid") {
			if err != nil {
				t.Fatalf("%s: ParseQRServer: %v", name, err)
			}

			continue
		}

		if err == nil {
			t.Fatalf("%s: ParseQRServer accepted the host", name)
		}
	}
}
