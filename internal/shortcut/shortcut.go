// Package shortcut stores the user's service shortcuts. A shortcut is an
// opaque id plus a user-configured URI. The native operating-system entry
// contains only the id, so changing the URI never requires recreating it.
package shortcut

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/config"
)

const (
	MaxLabelRunes = 80
	MaxURLLength  = 4096
)

// ErrInvalid marks invalid shortcut input.
var ErrInvalid = errors.New("shortcut: invalid")

// ErrNotFound marks an unknown shortcut id.
var ErrNotFound = errors.New("shortcut: not found")

// ErrUnsupported marks a host that cannot create native shortcuts.
var ErrUnsupported = errors.New("shortcut: native shortcuts are not supported on this host")

// ErrPinRequested is returned after Android asks the launcher to add a pinned
// shortcut. The user confirms it asynchronously in the launcher.
var ErrPinRequested = errors.New("shortcut: confirm the shortcut in your launcher")

// ServiceRef identifies a service independently of its transient loopback IP.
// ServerID is the local saved-server id, not a server-supplied value.
type ServiceRef struct {
	Local    bool   `json:"local,omitempty"`
	ServerID string `json:"serverId,omitempty"`
	PeerID   string `json:"peerId,omitempty"`
	IsServer bool   `json:"isServer,omitempty"`
	// PeerKey pins the advertised client identity. A changed key never
	// inherits a shortcut for the old identity.
	PeerKey string `json:"peerKey,omitempty"`
	Service string `json:"service"`
}

// Key is the uniqueness key: at most one shortcut exists per service.
func (s ServiceRef) Key() string {
	kind := "client"
	owner := s.PeerID

	if s.Local {
		kind, owner = "local", ""
	} else if s.IsServer {
		kind, owner = "server", ""
	}

	return strings.Join([]string{kind, s.ServerID, owner, s.Service}, "\x00")
}

// Shortcut is one stored service shortcut.
type Shortcut struct {
	ID        string     `json:"id"`
	Label     string     `json:"label"`
	URI       string     `json:"uri"`
	Icon      string     `json:"icon,omitempty"` // base64 PNG snapshot
	Service   ServiceRef `json:"service"`
	CreatedAt int64      `json:"createdAt"`
	UpdatedAt int64      `json:"updatedAt"`
}

// NewID returns an unguessable shortcut id.
func NewID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("shortcut: generate id: %w", err)
	}

	return hex.EncodeToString(b), nil
}

// ValidID reports whether id has the shape produced by NewID.
func ValidID(id string) bool {
	if len(id) != 32 {
		return false
	}

	_, err := hex.DecodeString(id)

	return err == nil
}

// Validate checks the editable fields.
func (s *Shortcut) Validate() error {
	s.Label = strings.TrimSpace(s.Label)
	s.URI = strings.TrimSpace(s.URI)
	s.Service.Service = strings.TrimSpace(s.Service.Service)

	if !ValidID(s.ID) {
		return fmt.Errorf("%w: invalid id", ErrInvalid)
	}

	if s.Label == "" {
		return fmt.Errorf("%w: a name is required", ErrInvalid)
	}

	if len([]rune(s.Label)) > MaxLabelRunes {
		return fmt.Errorf("%w: name is too long (maximum %d characters)", ErrInvalid, MaxLabelRunes)
	}

	if strings.ContainsAny(s.Label, "\r\n\x00") {
		return fmt.Errorf("%w: name contains control characters", ErrInvalid)
	}

	if s.Service.Service == "" {
		return fmt.Errorf("%w: service is required", ErrInvalid)
	}

	if !s.Service.Local && s.Service.ServerID == "" {
		return fmt.Errorf("%w: server is required", ErrInvalid)
	}

	if _, err := ValidateURI(s.URI); err != nil {
		return err
	}

	return nil
}

// dangerousSchemes have local or script-execution semantics that a service
// shortcut should not be able to invoke. Schemes such as customappid:// are
// deliberately allowed.
var dangerousSchemes = map[string]bool{
	"file": true, "javascript": true, "data": true, "vbscript": true,
	"ms-msdt": true, "search-ms": true, "shell": true, "intent": true,
	"content": true, "android-app": true,
}

// ValidateURI accepts any absolute URI except schemes with local execution
// semantics. The OS default handler is always used to open it.
func ValidateURI(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: a URL is required", ErrInvalid)
	}

	if len(raw) > MaxURLLength {
		return nil, fmt.Errorf("%w: URL is too long (maximum %d characters)", ErrInvalid, MaxURLLength)
	}

	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, fmt.Errorf("%w: URL contains control characters", ErrInvalid)
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid URL: %v", ErrInvalid, err)
	}

	if u.Scheme == "" {
		return nil, fmt.Errorf("%w: include a scheme, for example https://host or customappid://open", ErrInvalid)
	}

	scheme := strings.ToLower(u.Scheme)
	if dangerousSchemes[scheme] {
		return nil, fmt.Errorf("%w: the %s: scheme is not allowed", ErrInvalid, scheme)
	}

	// A URI carrying only a scheme ("https:") has no target.
	if u.Opaque == "" && u.Host == "" {
		return nil, fmt.Errorf("%w: the URL has no target", ErrInvalid)
	}

	return u, nil
}

// RedactURI renders a target for logs and dialogs without embedded
// credentials, query values or fragments.
func RedactURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(configured URL)"
	}

	if u.User != nil {
		u.User = url.UserPassword("***", "***")
	}

	u.RawQuery = ""
	u.Fragment = ""

	return u.String()
}

// DefaultServiceIcon is the fallback when a service has no configured icon.
func DefaultServiceIcon() []byte {
	return append([]byte(nil), defaultServiceIcon...)
}

// IconFor returns the service's own valid icon, or the umbralink service
// fallback when it has none. The result is always valid PNG bytes, or nil if
// the supplied data was unusable and the embedded fallback somehow failed.
func IconFor(serviceIcon string) []byte {
	if decoded, err := decodeServiceIcon(serviceIcon); err == nil {
		return decoded
	}

	if len(defaultServiceIcon) > 0 {
		return append([]byte(nil), defaultServiceIcon...)
	}

	return nil
}

func decodeServiceIcon(encoded string) ([]byte, error) {
	if strings.TrimSpace(encoded) == "" {
		return nil, errors.New("empty icon")
	}

	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}

	if len(data) == 0 || len(data) > config.MaxIconBytes {
		return nil, errors.New("invalid icon size")
	}

	if _, err := config.DownscalePNG(data, config.MaxIconBytes); err != nil {
		return nil, err
	}

	return data, nil
}

// Touch updates the modification time.
func (s *Shortcut) Touch(now time.Time) {
	unix := now.Unix()

	if s.CreatedAt == 0 {
		s.CreatedAt = unix
	}

	s.UpdatedAt = unix
}
