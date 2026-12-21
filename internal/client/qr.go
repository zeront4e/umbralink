package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// QRServer is the payload encoded in a umbralink server QR code. It is a
// compact JSON document so QRs stay small and human-readable.
type QRServer struct {
	App         string `json:"app"`
	V           int    `json:"v"`
	Name        string `json:"name,omitempty"`
	Host        string `json:"host"`
	Port        int    `json:"port,omitempty"`
	Description string `json:"description,omitempty"`
	Pin         string `json:"pin,omitempty"`
	Insecure    bool   `json:"insecure,omitempty"`
}

// QRPayload renders the QR payload for a server entry.
func (e ServerEntry) QRPayload() string {
	q := QRServer{
		App:         "umbralink",
		V:           1,
		Name:        e.Name,
		Host:        e.Host,
		Port:        e.Port,
		Description: e.Description,
		Pin:         e.Pin,
		Insecure:    e.Insecure,
	}
	data, _ := json.Marshal(&q)
	return string(data)
}

// splitHostPortMaybe splits a "host:port" value (bracketed IPv6 supported)
// into its host and numeric port. A value without a port is returned with
// port 0.
func splitHostPortMaybe(value string) (string, int) {
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		return strings.Trim(value, "[]"), 0
	}

	if h, p, err := net.SplitHostPort(value); err == nil {
		if n, perr := strconv.Atoi(p); perr == nil && n >= 1 && n <= 65535 {
			return h, n
		}
	}

	return value, 0
}

// ParseQRServer parses a QR payload into a server entry. It also tolerates a
// plain "host" or "host:port" string for convenience.
func ParseQRServer(text string) (ServerEntry, error) {
	text = strings.TrimSpace(text)

	if text == "" {
		return ServerEntry{}, errors.New("empty QR payload")
	}

	// Plain host or host:port shorthand.
	if !strings.Contains(text, "{") {
		if err := validateServerHost(text); err != nil {
			return ServerEntry{}, fmt.Errorf("invalid QR payload: %w", err)
		}

		host, port := splitHostPortMaybe(text)

		return ServerEntry{Host: host, Port: port, Name: text}, nil
	}

	var q QRServer

	if err := json.Unmarshal([]byte(text), &q); err != nil {
		return ServerEntry{}, fmt.Errorf("invalid QR payload: %w", err)
	}

	// The app field must identify a umbralink QR (every umbralink payload
	// carries it): a payload from another app is not a server address.
	if q.App != "umbralink" {
		if q.App == "" {
			return ServerEntry{}, errors.New("QR payload has no app field (expected \"umbralink\")")
		}

		return ServerEntry{}, fmt.Errorf("QR payload is for %q, not umbralink", q.App)
	}

	if q.Host == "" {
		return ServerEntry{}, errors.New("QR payload has no host")
	}

	// Reject hosts that cannot be dialed (whitespace, control characters,
	// garbage) before the entry is offered for import.
	if err := validateServerHost(q.Host); err != nil {
		return ServerEntry{}, fmt.Errorf("invalid QR payload: %w", err)
	}

	// `insecure` disables certificate verification. Never import that from a
	// QR code: whoever supplied the code could then intercept the connection.
	// The user must add the server manually and enable it explicitly.
	if q.Insecure {
		return ServerEntry{}, errors.New("QR payload disables certificate verification (insecure: true); add the server manually to accept that risk")
	}

	if q.Port < 0 || q.Port > 65535 {
		return ServerEntry{}, fmt.Errorf("QR payload has invalid port %d", q.Port)
	}

	host, hostPort := splitHostPortMaybe(q.Host)

	if hostPort != 0 {
		if q.Port != 0 && q.Port != hostPort {
			return ServerEntry{}, fmt.Errorf("QR payload host port %d conflicts with port %d", hostPort, q.Port)
		}

		q.Port = hostPort
	}

	name := q.Name

	if name == "" {
		name = host
	}

	return ServerEntry{
		ID:          NewServerID(),
		Name:        name,
		Host:        host,
		Port:        q.Port,
		Description: q.Description,
		Pin:         q.Pin,
		Insecure:    q.Insecure,
	}, nil
}
