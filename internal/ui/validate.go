//go:build !nogui

package ui

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// nameRe matches valid peer names (lowercase labels, max 63 characters). It
// mirrors config.ValidateName on the server: client and service names that do
// not match are rejected there, so they are validated here before the round
// trip.
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// hostRe matches a DNS host name (RFC 1123 labels, dot separated).
var hostRe = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*$`)

// The announcement limits below mirror the server (internal/server/registry.go:
// maxAnnouncedDescription, maxAnnouncedPorts) so the UI rejects input the
// server would refuse. Keep them in sync.
const (
	maxDescription  = 256
	maxServicePorts = 32
)

// requiredValidator rejects a field that is empty (or whitespace only).
func requiredValidator(what string) fyne.StringValidator {
	return func(text string) error {
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("%s is required", what)
		}

		return nil
	}
}

// nameValidator rejects a field that must hold a valid peer name.
func nameValidator(what string) fyne.StringValidator {
	return func(text string) error {
		if err := requiredValidator(what)(text); err != nil {
			return err
		}

		if !nameRe.MatchString(strings.TrimSpace(text)) {
			return errors.New("must be lowercase letters, digits or dashes (up to 63 characters)")
		}

		return nil
	}
}

// hostValidator rejects a field that must hold a host name or IP address.
func hostValidator(what string) fyne.StringValidator {
	return func(text string) error {
		host := strings.TrimSpace(text)

		if host == "" {
			return fmt.Errorf("%s is required", what)
		}

		if net.ParseIP(host) != nil {
			return nil
		}

		// Reject numeric-only shorthand such as 127.1 or 2130706433, which
		// resolvers expand to a different IP than the trust scope records.
		numeric := true

		for i := 0; i < len(host); i++ {
			if (host[i] < '0' || host[i] > '9') && host[i] != '.' {
				numeric = false

				break
			}
		}

		if numeric {
			return errors.New("must be a canonical IP address or a domain name")
		}

		if len(host) > 253 || !hostRe.MatchString(host) {
			return errors.New("must be a domain name or IP address")
		}

		return nil
	}
}

// portValidator validates an optional port field ("" = the default port).
func portValidator() fyne.StringValidator {
	return func(text string) error {
		p := strings.TrimSpace(text)

		if p == "" {
			return nil
		}

		n, err := strconv.Atoi(p)

		if err != nil || n < 1 || n > 65535 {
			return errors.New("must be a number between 1 and 65535")
		}

		return nil
	}
}

// pathValidator validates an optional WebTransport path ("" = the default
// path).
func pathValidator() fyne.StringValidator {
	return func(text string) error {
		p := strings.TrimSpace(text)

		if p == "" {
			return nil
		}

		if !strings.HasPrefix(p, "/") {
			return errors.New("must start with /")
		}

		return nil
	}
}

// serverURLValidator validates the "From URL" field of the server dialog: a
// parseable server URL (with or without a scheme) whose host is a domain
// name or IP address - the same host rules as the manual host field.
func serverURLValidator() fyne.StringValidator {
	return func(text string) error {
		host, _, _, err := client.ParseServerURL(text)

		if err != nil {
			return err
		}

		if net.ParseIP(host) == nil {
			if len(host) > 253 || !hostRe.MatchString(host) {
				return errors.New("host is not a domain name or IP address")
			}
		}

		return nil
	}
}

// pinValidator validates an optional certificate pin ("" = no pinning): a
// base64-encoded 32-byte SHA-256 hash, standard or unpadded.
func pinValidator() fyne.StringValidator {
	return func(text string) error {
		pin := strings.TrimSpace(text)

		if pin == "" {
			return nil
		}

		if b, err := security.DecodeFingerprint(pin); err != nil || len(b) != 32 {
			return errors.New("must be a base64 SHA-256 hash (32 bytes, standard or unpadded)")
		}

		return nil
	}
}

// descriptionValidator caps a free-text field at the server's announcement
// limit.
func descriptionValidator() fyne.StringValidator {
	return func(text string) error {
		if len(strings.TrimSpace(text)) > maxDescription {
			return fmt.Errorf("description is limited to %d characters", maxDescription)
		}

		return nil
	}
}

// intRangeValidator validates a required integer between lo and hi.
func intRangeValidator(lo, hi int) fyne.StringValidator {
	return func(text string) error {
		v := strings.TrimSpace(text)

		if v == "" {
			return errors.New("is required")
		}

		n, err := strconv.Atoi(v)

		if err != nil {
			return errors.New("must be a whole number")
		}

		if n < lo || n > hi {
			return fmt.Errorf("must be between %d and %d", lo, hi)
		}

		return nil
	}
}

// parseServicePorts parses a "80/tcp, 53/udp" port list. Blank entries are
// ignored. It reports the first problem found.
func parseServicePorts(text string) ([]protocol.ServicePort, error) {
	ports := []protocol.ServicePort{}

	for _, p := range strings.Split(text, ",") {
		p = strings.TrimSpace(p)

		if p == "" {
			continue
		}

		portStr, proto, found := strings.Cut(p, "/")

		port, err := strconv.Atoi(strings.TrimSpace(portStr))

		if !found || err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid port spec %q (want e.g. 80/tcp)", p)
		}

		proto = strings.ToLower(strings.TrimSpace(proto))

		if proto != "tcp" && proto != "udp" {
			return nil, fmt.Errorf("protocol for %q must be tcp or udp", p)
		}

		ports = append(ports, protocol.ServicePort{Port: port, Protocol: proto})
	}

	if len(ports) == 0 {
		return nil, errors.New("at least one port is required")
	}

	if len(ports) > maxServicePorts {
		return nil, fmt.Errorf("at most %d ports are allowed", maxServicePorts)
	}

	return ports, nil
}

// servicePortsValidator validates the service dialog's port list field.
func servicePortsValidator() fyne.StringValidator {
	return func(text string) error {
		_, err := parseServicePorts(text)
		return err
	}
}
