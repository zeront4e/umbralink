package httpapi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	stateVersion = 1
	// MaxTokens bounds the per-request comparison work and the token store.
	MaxTokens = 256
	// MaxTokenLabelLength is the maximum length of a token label in runes.
	MaxTokenLabelLength = 64

	tokenPrefix = "ulapi_v1_"
	hashDomain  = "umbralink-http-api-token-v1\x00"
)

// Settings is the desired listener configuration.
type Settings struct {
	Enabled       bool
	ListenAddress string
	Port          int
}

// TokenView is the non-secret description of an access token.
type TokenView struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"createdAt"`
}

// CreatedToken is returned once when a token is created. Token is never
// available again.
type CreatedToken struct {
	TokenView
	Token string `json:"token"`
}

type tokenRecord struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
}

type persistedState struct {
	Version       int           `json:"version"`
	Enabled       bool          `json:"enabled"`
	ListenAddress string        `json:"listenAddress"`
	Port          int           `json:"port"`
	Tokens        []tokenRecord `json:"tokens,omitempty"`
}

// Store is the process-local, atomically persisted API state. It contains
// only token hashes, never token secrets.
type Store struct {
	mu    sync.RWMutex
	path  string
	state persistedState
}

// DefaultSettings returns the off-by-default settings.
func DefaultSettings() Settings {
	return Settings{Enabled: false, ListenAddress: DefaultListenAddress, Port: DefaultPort}
}

// ValidateSettings checks the desired listener configuration.
func ValidateSettings(s Settings) error {
	ip := net.ParseIP(strings.TrimSpace(s.ListenAddress))

	if ip == nil {
		return errors.New("listen interface must be an IP address (for example 127.0.0.1)")
	}

	if s.Port < 1 || s.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}

	return nil
}

// IsLoopbackAddress reports whether the configured interface is loopback.
func IsLoopbackAddress(addr string) bool {
	ip := net.ParseIP(strings.TrimSpace(addr))

	return ip != nil && ip.IsLoopback()
}

// OpenStore opens path, creating an in-memory default when it does not exist.
// A corrupt or invalid existing file is an error: the API fails closed rather
// than silently discarding token hashes or enabling itself.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}

	state, err := loadState(path)

	if err != nil {
		return nil, err
	}

	s.state = state

	return s, nil
}

func loadState(path string) (persistedState, error) {
	def := persistedState{
		Version:       stateVersion,
		ListenAddress: DefaultListenAddress,
		Port:          DefaultPort,
	}

	if path == "" {
		return def, nil
	}

	data, err := os.ReadFile(path)

	if errors.Is(err, os.ErrNotExist) {
		return def, nil
	}

	if err != nil {
		return persistedState{}, err
	}

	var st persistedState

	dec := json.NewDecoder(bytes.NewReader(data))

	dec.DisallowUnknownFields()

	if err := dec.Decode(&st); err != nil {
		return persistedState{}, fmt.Errorf("http API state: %w", err)
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return persistedState{}, errors.New("http API state: trailing data after state object")
	}

	if st.Version != stateVersion {
		return persistedState{}, fmt.Errorf("http API state: unsupported version %d", st.Version)
	}

	if st.ListenAddress == "" {
		st.ListenAddress = DefaultListenAddress
	}

	if st.Port == 0 {
		st.Port = DefaultPort
	}

	if err := ValidateSettings(Settings{ListenAddress: st.ListenAddress, Port: st.Port}); err != nil {
		return persistedState{}, fmt.Errorf("http API state: %w", err)
	}

	if len(st.Tokens) > MaxTokens {
		return persistedState{}, fmt.Errorf("http API state: too many access tokens")
	}

	seen := make(map[string]bool, len(st.Tokens))

	for _, tok := range st.Tokens {
		if len(tok.ID) != 16 {
			return persistedState{}, errors.New("http API state: invalid token id")
		}

		if _, err := hex.DecodeString(tok.ID); err != nil {
			return persistedState{}, errors.New("http API state: invalid token id")
		}

		if seen[tok.ID] {
			return persistedState{}, errors.New("http API state: duplicate token id")
		}

		seen[tok.ID] = true

		hash, err := hex.DecodeString(tok.Hash)

		if err != nil || len(hash) != sha256.Size {
			return persistedState{}, errors.New("http API state: invalid token hash")
		}

		if err := validateLabel(tok.Label); err != nil {
			return persistedState{}, fmt.Errorf("http API state: token %s: %w", tok.ID, err)
		}
	}

	return st, nil
}

// SnapshotSettings returns the desired listener settings.
func (s *Store) SnapshotSettings() Settings {
	s.mu.RLock()

	defer s.mu.RUnlock()

	return Settings{Enabled: s.state.Enabled, ListenAddress: s.state.ListenAddress, Port: s.state.Port}
}

// Tokens returns non-secret token descriptions in creation order.
func (s *Store) Tokens() []TokenView {
	s.mu.RLock()

	defer s.mu.RUnlock()

	return s.tokenViewsLocked()
}

func (s *Store) tokenViewsLocked() []TokenView {
	out := make([]TokenView, 0, len(s.state.Tokens))

	for _, t := range s.state.Tokens {
		out = append(out, TokenView{ID: t.ID, Label: t.Label, CreatedAt: t.CreatedAt})
	}

	return out
}

// SetSettings validates and persists the desired listener settings.
func (s *Store) SetSettings(settings Settings) error {
	settings.ListenAddress = strings.TrimSpace(settings.ListenAddress)

	if err := ValidateSettings(settings); err != nil {
		return err
	}

	s.mu.Lock()

	defer s.mu.Unlock()

	next := s.state

	next.Enabled = settings.Enabled

	next.ListenAddress = settings.ListenAddress

	next.Port = settings.Port

	if err := s.saveLocked(next); err != nil {
		return err
	}

	s.state = next

	return nil
}

// AddToken creates and persists a token, returning its secret exactly once.
func (s *Store) AddToken(label string) (CreatedToken, error) {
	label = strings.TrimSpace(label)

	if label == "" {
		label = "Token"
	}

	if err := validateLabel(label); err != nil {
		return CreatedToken{}, err
	}

	secret, err := newTokenSecret()

	if err != nil {
		return CreatedToken{}, err
	}

	id, err := newTokenID()

	if err != nil {
		return CreatedToken{}, err
	}

	s.mu.Lock()

	defer s.mu.Unlock()

	if len(s.state.Tokens) >= MaxTokens {
		return CreatedToken{}, fmt.Errorf("at most %d access tokens are supported", MaxTokens)
	}

	for _, existing := range s.state.Tokens {
		if existing.ID == id {
			return CreatedToken{}, errors.New("could not allocate a unique token id")
		}
	}

	now := time.Now().UTC()

	rec := tokenRecord{ID: id, Label: label, Hash: hashToken(secret), CreatedAt: now}

	next := s.state

	next.Tokens = append(append([]tokenRecord(nil), s.state.Tokens...), rec)

	if err := s.saveLocked(next); err != nil {
		return CreatedToken{}, err
	}

	s.state = next

	return CreatedToken{
		TokenView: TokenView{ID: id, Label: label, CreatedAt: now},
		Token:     secret,
	}, nil
}

// RevokeToken removes a token. Revoking an unknown id is a conflict, not a
// silent success, so two UIs cannot race a revocation unnoticed.
func (s *Store) RevokeToken(id string) error {
	s.mu.Lock()

	defer s.mu.Unlock()

	idx := -1

	for i, t := range s.state.Tokens {
		if t.ID == id {
			idx = i

			break
		}
	}

	if idx < 0 {
		return os.ErrNotExist
	}

	next := s.state

	next.Tokens = make([]tokenRecord, 0, len(s.state.Tokens)-1)

	next.Tokens = append(next.Tokens, s.state.Tokens[:idx]...)

	next.Tokens = append(next.Tokens, s.state.Tokens[idx+1:]...)

	if err := s.saveLocked(next); err != nil {
		return err
	}

	s.state = next

	return nil
}

// Authenticate reports the id of a valid token without leaking which check
// failed. The comparison is constant-time across all stored hashes.
func (s *Store) Authenticate(token string) (string, bool) {
	if !strings.HasPrefix(token, tokenPrefix) {
		return "", false
	}

	candidate, err := hex.DecodeString(hashToken(token))

	if err != nil {
		return "", false
	}

	s.mu.RLock()

	defer s.mu.RUnlock()

	var id string

	matched := 0

	for _, rec := range s.state.Tokens {
		stored, err := hex.DecodeString(rec.Hash)

		if err != nil || len(stored) != len(candidate) {
			continue
		}

		eq := subtle.ConstantTimeCompare(candidate, stored)

		// Keep comparing every stored hash instead of returning early.
		if eq == 1 {
			id = rec.ID
		}

		matched |= eq
	}

	return id, matched == 1
}

// LookupToken returns a token description by id.
func (s *Store) LookupToken(id string) (TokenView, bool) {
	s.mu.RLock()

	defer s.mu.RUnlock()

	for _, t := range s.state.Tokens {
		if t.ID == id {
			return TokenView{ID: t.ID, Label: t.Label, CreatedAt: t.CreatedAt}, true
		}
	}

	return TokenView{}, false
}

func (s *Store) saveLocked(st persistedState) error {
	if s.path == "" {
		return nil
	}

	st.Version = stateVersion

	data, err := json.MarshalIndent(st, "", "  ")

	if err != nil {
		return err
	}

	data = append(data, '\n')

	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".http-api-*.tmp")

	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()

		return err
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmpName, s.path)
}

func validateLabel(label string) error {
	if !utf8.ValidString(label) {
		return errors.New("label must be valid UTF-8")
	}

	if utf8.RuneCountInString(label) > MaxTokenLabelLength {
		return fmt.Errorf("label must be at most %d characters", MaxTokenLabelLength)
	}

	for _, r := range label {
		if r < 0x20 || r == 0x7f {
			return errors.New("label must not contain control characters")
		}
	}

	return nil
}

func newTokenSecret() (string, error) {
	buf := make([]byte, 32)

	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return tokenPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func newTokenID() (string, error) {
	buf := make([]byte, 8)

	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return hex.EncodeToString(buf), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(hashDomain + token))

	return hex.EncodeToString(sum[:])
}

// ListenAddress joins the configured IP and port for net.Listen.
func (s Settings) ListenAddressHostPort() string {
	return net.JoinHostPort(s.ListenAddress, strconv.Itoa(s.Port))
}

// BaseURL is the browser/curl base URL for a listener address.
func (s Settings) BaseURL() string {
	return "http://" + s.ListenAddressHostPort()
}
