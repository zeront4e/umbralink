package client

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ParseServerURL parses a server address into its host, port, and path. It
// accepts a full URL or a bare address, with or without a scheme:
//
//	https://vpn.example.org:8443/umbralink/tok
//	vpn.example.org:8443/umbralink/tok
//	192.168.1.10
//	[::1]:8443
//
// The scheme itself is not used (the client always dials the host over
// TLS/QUIC), a missing port or path means the server defaults (represented
// as 0 and ""), a lone trailing slash is treated as no path, and an IPv6
// host must be bracketed ("[::1]:8443").
func ParseServerURL(text string) (host string, port int, path string, err error) {
	t := strings.TrimSpace(text)

	if t == "" {
		return "", 0, "", errors.New("empty URL")
	}

	// A bare address ("host[:port][/path]") is parsed as an https URL; the
	// scheme is never used.
	if !strings.Contains(t, "://") {
		t = "https://" + t
	}

	u, err := url.Parse(t)

	if err != nil {
		return "", 0, "", fmt.Errorf("invalid URL: %w", err)
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return "", 0, "", fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}

	if u.Host == "" || u.Hostname() == "" {
		return "", 0, "", errors.New("URL has no host")
	}

	if u.User != nil {
		return "", 0, "", errors.New("URL must not contain a user name")
	}

	if u.RawQuery != "" || u.Fragment != "" {
		return "", 0, "", errors.New("URL must not contain a query or fragment")
	}

	// The host part of a URL is case-insensitive. Store it lowercased and
	// without a trailing FQDN dot so the trust scope matches other spellings.
	host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))

	if host == "" {
		return "", 0, "", errors.New("URL has no host")
	}

	// A numeric-only host that is not a valid canonical IP is ambiguous
	// shorthand (for example 127.1 or 2130706433). Reject it rather than let
	// the resolver expand it to a different address than the trust scope.
	if isNumericHost(host) && net.ParseIP(host) == nil {
		return "", 0, "", fmt.Errorf("host %q is not a canonical IP address", host)
	}

	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)

		if perr != nil || n < 1 || n > 65535 {
			return "", 0, "", fmt.Errorf("URL has an invalid port %q", p)
		}

		port = n
	}

	if strings.ContainsAny(u.Path, "?#\r\n") {
		return "", 0, "", errors.New("URL path must not contain encoded query, fragment or control characters")
	}

	path = u.EscapedPath()

	if path == "/" {
		path = ""
	}

	return host, port, path, nil
}

// hostLabelRe matches one DNS label: letters, digits and hyphens (no
// leading/trailing hyphen), 1-63 characters.
var hostLabelRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func isNumericHost(host string) bool {
	if host == "" {
		return false
	}

	for i := 0; i < len(host); i++ {
		if (host[i] < '0' || host[i] > '9') && host[i] != '.' {
			return false
		}
	}

	return true
}

// validateServerHost checks that host names a server we can dial: a valid IP
// address (v4 or v6, optionally bracketed) or a hostname of dot-separated
// labels. A trailing ":port" (as in the "host:port" QR shorthand) is
// accepted and must be in range. Whitespace and control characters are
// rejected - they can sneak in from scanned images or pasted text and would
// make the dial target ambiguous.
func validateServerHost(host string) error {
	if host == "" {
		return errors.New("empty host")
	}

	for _, r := range host {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("host %q contains whitespace or control characters", host)
		}
	}

	// A bare bracketed IPv6 address ("[::1]") has no port; check it before
	// the SplitHostPort step, which would misread its colons.
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		if net.ParseIP(host[1:len(host)-1]) == nil {
			return fmt.Errorf("host %q is not a valid IP address or hostname", host)
		}

		return nil
	}

	if h, p, err := net.SplitHostPort(host); err == nil {
		if n, perr := strconv.Atoi(p); perr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("host %q has an invalid port %q", host, p)
		}

		host = h
	}

	if net.ParseIP(host) != nil {
		return nil
	}

	if isNumericHost(host) {
		return fmt.Errorf("host %q is not a canonical IP address", host)
	}

	for _, label := range strings.Split(host, ".") {
		if !hostLabelRe.MatchString(label) {
			return fmt.Errorf("host %q is not a valid IP address or hostname", host)
		}
	}

	return nil
}
