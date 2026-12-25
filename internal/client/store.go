package client

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeront4e/umbralink/internal/platform"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// BaseDir is the per-user umbralink data directory (e.g.
// ~/.config/umbralink on Linux, %AppData%\umbralink on Windows,
// /data/data/<pkg>/files/umbralink on Android).
func BaseDir() (string, error) {
	root, err := baseDirRoot()

	if err != nil {
		return "", fmt.Errorf("cannot determine user config dir: %w", err)
	}

	return filepath.Join(root, "umbralink"), nil
}

func defaultPath(file string) (string, error) {
	dir, err := DataDir()

	if err != nil {
		return "", err
	}

	return filepath.Join(dir, file), nil
}

// maxStoreBytes bounds how much of any persisted store file is read, so a
// corrupted or hostile file cannot exhaust memory.
const maxStoreBytes = 4 << 20

// readFileLimited reads path, rejecting files larger than limit bytes.
func readFileLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))

	if err != nil {
		return nil, err
	}

	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file %s is too large (limit %d bytes)", path, limit)
	}

	return data, nil
}

// dataDirPointerName is the file inside BaseDir that records a non-default
// data directory (a plain-text absolute path). It always lives in the default
// location so the choice survives moving the data.
const dataDirPointerName = "umbralink-data-dir"

// checkPrivateDataDir verifies that an existing directory is owned by the
// current user and is not group/other-writable. A missing directory is fine
// (the stores create it 0700 on first save).
func checkPrivateDataDir(dir string) error {
	info, err := os.Stat(dir)

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	owned, err := platform.UserOwned(dir)

	if err != nil {
		return fmt.Errorf("cannot verify %s: %w", dir, err)
	}

	if !owned {
		return fmt.Errorf("%s is not owned by the current user", dir)
	}

	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is group/other-writable (mode %04o)", dir, info.Mode().Perm())
	}

	return nil
}

// DataDir returns the client data directory: the target recorded in the
// pointer file when it is set and safe, otherwise BaseDir (the default
// location).
//
// The pointer file and target are attacker-controlled local files on a shared
// host, so the same ownership/permission chain the GUI validates is enforced
// here for every caller (headless client, peers CLI, trust store): a foreign
// default directory is refused, while a foreign or group/other-writable
// pointer/target is ignored in favour of the default directory.
func DataDir() (string, error) {
	def, err := BaseDir()

	if err != nil {
		return "", err
	}

	if err := checkPrivateDataDir(def); err != nil {
		return "", fmt.Errorf("unsafe data directory: %w", err)
	}

	pointer := filepath.Join(def, dataDirPointerName)

	data, err := os.ReadFile(pointer)

	if err != nil {
		return def, nil // no pointer (or unreadable) → the default location
	}

	if owned, err := platform.UserOwned(pointer); err != nil || !owned {
		return def, nil // planted pointer → ignore it
	}

	dir := strings.TrimSpace(string(data))

	if dir == "" || dir == def || !filepath.IsAbs(dir) {
		return def, nil // unset or malformed → the default location
	}

	if err := checkPrivateDataDir(dir); err != nil {
		return def, nil // foreign/unsafe target → ignore the pointer
	}

	return dir, nil
}

// SetDataDir records dir as the client data directory ("" restores the
// default).
func SetDataDir(dir string) error {
	def, err := BaseDir()

	if err != nil {
		return err
	}

	if dir == "" || dir == def {
		err := os.Remove(filepath.Join(def, dataDirPointerName))

		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return err
	}

	if err := os.MkdirAll(def, 0o700); err != nil {
		return err
	}

	return writeFileAtomic(filepath.Join(def, dataDirPointerName), []byte(dir+"\n"))
}

// writeFileAtomic writes data to path with mode 0600: a temp file in the
// same directory is written fully, then renamed over the target. A crash
// mid-write can never leave a torn store file behind, and a pre-existing
// symlink at path is replaced rather than followed.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)

	if dir == "" {
		dir = "."
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")

	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	defer os.Remove(tmpName) // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Chmod(0o600); err != nil {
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

	if err := os.Rename(tmpName, path); err != nil {
		return err
	}

	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}

	return nil
}

// Theme values persisted in the settings file.
const (
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// Keep-alive defaults and bounds. They are deliberately conservative for
// mobile: an idle keep-alive session costs roughly 1-3 KB per minute (QUIC
// keep-alive pings, the latency ping and the service-status refresh) plus a
// radio wake-up every ~20 seconds. The idle power-saving cutoff is OFF by
// default (a session the user set up should just stay up. The background cost
// is small), and the user can turn it on with a 10 minute window in the
// Settings tab.
const (
	// DefaultKeepAlive enables background reconnection.
	DefaultKeepAlive = true
	// DefaultIdleDisconnect leaves the idle power-saving cutoff disabled:
	// an established session stays connected while idle instead of being
	// dropped to save power (the user can enable it in Settings).
	DefaultIdleDisconnect = false
	// DefaultIdleTimeoutMinutes is the default idle window; "a few minutes"
	// is too short for a browser the user stepped away from, ten minutes is
	// the sweet spot between usability and battery.
	DefaultIdleTimeoutMinutes = 10
	// MinIdleTimeoutMinutes is the shortest selectable idle window.
	MinIdleTimeoutMinutes = 1
	// MaxIdleTimeoutMinutes is the longest selectable idle window (a day).
	MaxIdleTimeoutMinutes = 1440
	// DefaultReconnectMaxSeconds is the default maximum delay between
	// reconnection attempts.
	DefaultReconnectMaxSeconds = 30
	// MinReconnectMaxSeconds is the shortest selectable retry delay.
	MinReconnectMaxSeconds = 5
	// MaxReconnectMaxSeconds is the longest selectable retry delay.
	MaxReconnectMaxSeconds = 600
)

// Settings is the client's persisted preferences (settings.json in the data
// directory).
type Settings struct {
	// Theme is ThemeDark or ThemeLight ("" = follow the desktop).
	Theme string `json:"theme,omitempty"`
	// RequireVerified refuses client-to-client tunnels to peers the user has
	// not marked verified (strict trust mode).
	RequireVerified bool `json:"require-verified,omitempty"`
	// TrustIntroShown records that the peer-verification introduction was
	// already displayed, so it is shown only once.
	TrustIntroShown bool `json:"trust-intro-shown,omitempty"`
	// KeepAlive enables reconnecting after a network drop and the background
	// keep-alive (wake lock + foreground service on Android). Nil means the
	// default (on). A pointer is used so a pre-existing settings.json without
	// the field keeps the default instead of silently turning it off.
	KeepAlive *bool `json:"keep-alive,omitempty"`
	// IdleDisconnect disconnects after the idle timeout when no application
	// uses the tunnel. Nil means the default (on).
	IdleDisconnect *bool `json:"idle-disconnect,omitempty"`
	// IdleTimeoutMinutes is the idle window in minutes (0/unset = default).
	IdleTimeoutMinutes *int `json:"idle-timeout-minutes,omitempty"`
	// ReconnectMaxSeconds is the maximum delay between reconnection attempts
	// (0/unset = default).
	ReconnectMaxSeconds *int `json:"reconnect-max-seconds,omitempty"`
	// LogEnabled enables recording the client log (the Log tab and the
	// on-disk history). Nil means the default (on).
	LogEnabled *bool `json:"log-enabled,omitempty"`
	// LogLevel is the minimum recorded log level ("debug", "info", "warn",
	// "error"; "" = the default, info).
	LogLevel string `json:"log-level,omitempty"`
	// LogRetentionHours is how long log entries are kept (0/unset = the
	// default, 24 hours).
	LogRetentionHours *int `json:"log-retention-hours,omitempty"`
	// NotificationMaxPerWindow is the maximum number of service
	// notifications displayed per window (0/unset = default 10).
	NotificationMaxPerWindow *int `json:"notification-max-per-window,omitempty"`
	// NotificationWindowMinutes is the rate-limit window in minutes
	// (0/unset = default 1 minute).
	NotificationWindowMinutes *int `json:"notification-window-minutes,omitempty"`
	// NotificationMutedServices maps "owner/service" to true for services
	// whose notifications are muted.
	NotificationMutedServices map[string]bool `json:"notification-muted-services,omitempty"`
	// NotificationServiceSounds maps "owner/service" to a stored sound file
	// name in the notification-sounds directory (local override).
	NotificationServiceSounds map[string]string `json:"notification-service-sounds,omitempty"`
	// NotificationDefaultSound is a stored sound file name in the
	// notification-sounds directory used when a service has no local
	// override (local global sound).
	NotificationDefaultSound string `json:"notification-default-sound,omitempty"`
}

// KeepAliveEnabled reports whether automatic reconnection is enabled.
func (s Settings) KeepAliveEnabled() bool {
	if s.KeepAlive != nil {
		return *s.KeepAlive
	}

	return DefaultKeepAlive
}

// IdleDisconnectEnabled reports whether the idle power-saving cutoff is
// enabled.
func (s Settings) IdleDisconnectEnabled() bool {
	if s.IdleDisconnect != nil {
		return *s.IdleDisconnect
	}

	return DefaultIdleDisconnect
}

// IdleTimeout returns the configured idle window (always in [Min, Max]
// minutes), regardless of whether the cutoff is enabled.
func (s Settings) IdleTimeout() time.Duration {
	minutes := DefaultIdleTimeoutMinutes

	if s.IdleTimeoutMinutes != nil {
		minutes = *s.IdleTimeoutMinutes
	}

	minutes = clampInt(minutes, MinIdleTimeoutMinutes, MaxIdleTimeoutMinutes)

	return time.Duration(minutes) * time.Minute
}

// ReconnectMaxDelay returns the configured maximum delay between reconnection
// attempts (always in [Min, Max] seconds).
func (s Settings) ReconnectMaxDelay() time.Duration {
	seconds := DefaultReconnectMaxSeconds

	if s.ReconnectMaxSeconds != nil {
		seconds = *s.ReconnectMaxSeconds
	}

	seconds = clampInt(seconds, MinReconnectMaxSeconds, MaxReconnectMaxSeconds)

	return time.Duration(seconds) * time.Second
}

// Logging defaults and bounds. A day of history is enough to investigate a
// problem without letting the log file (and the memory ring) grow forever.
const (
	// DefaultLogEnabled enables recording the client log.
	DefaultLogEnabled = true
	// DefaultLogLevel is the minimum recorded level when unset.
	DefaultLogLevel = "info"
	// DefaultLogRetentionHours keeps one day of entries.
	DefaultLogRetentionHours = 24
	// MinLogRetentionHours is the shortest selectable retention window.
	MinLogRetentionHours = 1
	// MaxLogRetentionHours is the longest selectable retention window
	// (a week).
	MaxLogRetentionHours = 24 * 7
)

// LoggingEnabled reports whether the client log is recorded.
func (s Settings) LoggingEnabled() bool {
	if s.LogEnabled != nil {
		return *s.LogEnabled
	}

	return DefaultLogEnabled
}

// LogMinLevel returns the configured minimum recorded log level (one of
// "debug", "info", "warn", "error". The default when unset).
func (s Settings) LogMinLevel() string {
	switch s.LogLevel {
	case "debug", "info", "warn", "error":
		return s.LogLevel
	default:
		return DefaultLogLevel
	}
}

// LogRetention returns the configured retention window (always in
// [MinLogRetentionHours, MaxLogRetentionHours] hours).
func (s Settings) LogRetention() time.Duration {
	hours := DefaultLogRetentionHours

	if s.LogRetentionHours != nil {
		hours = *s.LogRetentionHours
	}

	hours = clampInt(hours, MinLogRetentionHours, MaxLogRetentionHours)

	return time.Duration(hours) * time.Hour
}

// Service notification preference defaults and bounds.
const (
	DefaultNotificationMaxPerWindow = 10
	MinNotificationMaxPerWindow     = 1
	MaxNotificationMaxPerWindow     = 1000
	DefaultNotificationWindowMin    = 1
	MinNotificationWindowMinutes    = 1
	MaxNotificationWindowMinutes    = 1440
)

// NotificationRateLimit returns the configured notification count and window.
func (s Settings) NotificationRateLimit() (count int, window time.Duration) {
	count = DefaultNotificationMaxPerWindow

	if s.NotificationMaxPerWindow != nil {
		count = *s.NotificationMaxPerWindow
	}

	count = clampInt(count, MinNotificationMaxPerWindow, MaxNotificationMaxPerWindow)

	minutes := DefaultNotificationWindowMin

	if s.NotificationWindowMinutes != nil {
		minutes = *s.NotificationWindowMinutes
	}

	minutes = clampInt(minutes, MinNotificationWindowMinutes, MaxNotificationWindowMinutes)

	return count, time.Duration(minutes) * time.Minute
}

// EffectiveIdleTimeout returns the idle timeout the session should use, or 0
// when the user disabled the idle cutoff.
func (s Settings) EffectiveIdleTimeout() time.Duration {
	if !s.IdleDisconnectEnabled() {
		return 0
	}

	return s.IdleTimeout()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}

	if v > hi {
		return hi
	}

	return v
}

// SettingsStore persists the client settings (settings.json) in dir.
type SettingsStore struct {
	dir  string
	path string
}

// NewSettingsStore creates a store rooted in dir ("" = the default BaseDir).
func NewSettingsStore(dir string) (*SettingsStore, error) {
	if dir == "" {
		d, err := DataDir()

		if err != nil {
			return nil, err
		}

		dir = d
	}

	return &SettingsStore{dir: dir, path: filepath.Join(dir, "settings.json")}, nil
}

// Dir returns the directory the settings file lives in.
func (s *SettingsStore) Dir() string { return s.dir }

// Path returns the settings file path.
func (s *SettingsStore) Path() string { return s.path }

// Load reads the settings (a zero Settings when the file does not exist).
func (s *SettingsStore) Load() (Settings, error) {
	data, err := readFileLimited(s.path, maxStoreBytes)

	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}

	if err != nil {
		return Settings{}, err
	}

	var st Settings

	if err := json.Unmarshal(data, &st); err != nil {
		return Settings{}, fmt.Errorf("corrupt settings file: %w", err)
	}

	return st, nil
}

// Save writes the settings.
func (s *SettingsStore) Save(st Settings) error {
	data, err := json.MarshalIndent(st, "", "  ")

	if err != nil {
		return err
	}

	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	return writeFileAtomic(s.path, data)
}

// IdentityMeta is the non-secret part of the stored identity.
type IdentityMeta struct {
	Name      string
	CreatedAt time.Time
	PubKey    []byte
}

// IdentityStore manages the client identity file (a composite Ed25519 +
// ML-DSA-65 keypair encrypted with the user's passphrase).
type IdentityStore struct {
	path string
}

// NewIdentityStore creates a store for the given path. An empty path uses the
// default location.
func NewIdentityStore(path string) (*IdentityStore, error) {
	if path == "" {
		p, err := defaultPath("identity.json")

		if err != nil {
			return nil, err
		}

		path = p
	}

	return &IdentityStore{path: path}, nil
}

// Path returns the identity file path.
func (s *IdentityStore) Path() string { return s.path }

// Exists reports whether an identity is stored.
func (s *IdentityStore) Exists() bool {
	_, err := os.Stat(s.path)
	return err == nil
}

// Delete removes the stored identity.
func (s *IdentityStore) Delete() error {
	err := os.Remove(s.path)

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

type identityFile struct {
	// V is the file format version: the KDF parameter set the encrypted
	// blob was sealed with (1 = the original, 2 = stronger scrypt). Files
	// keep their own version, so existing identities keep unlocking.
	V       int    `json:"v"`
	Name    string `json:"name"`
	Created int64  `json:"created"`
	Pub     string `json:"pub"`
	Salt    string `json:"salt"`
	Nonce   string `json:"nonce"`
	Cipher  string `json:"cipher"`
}

// Meta returns the non-encrypted metadata of the stored identity.
func (s *IdentityStore) Meta() (IdentityMeta, error) {
	data, err := readFileLimited(s.path, maxStoreBytes)

	if err != nil {
		return IdentityMeta{}, err
	}

	var f identityFile

	if err := json.Unmarshal(data, &f); err != nil {
		return IdentityMeta{}, fmt.Errorf("corrupt identity file: %w", err)
	}

	pub, err := security.ParsePublicKey(f.Pub)

	if err != nil {
		return IdentityMeta{}, fmt.Errorf("corrupt identity file: %w", err)
	}

	return IdentityMeta{
		Name:      f.Name,
		CreatedAt: time.Unix(f.Created, 0),
		PubKey:    pub,
	}, nil
}

// Generate creates a new keypair, encrypts it with password, and stores it.
// Any existing identity is replaced.
func (s *IdentityStore) Generate(name, password string) (*Identity, error) {
	if name == "" {
		return nil, errors.New("client name is required")
	}

	if password == "" {
		return nil, errors.New("a password is required to protect the key")
	}

	kp, err := security.GenerateKeyPair()

	if err != nil {
		return nil, err
	}

	ek, err := security.EncryptPrivateKey(kp.PrivateKey, password)

	if err != nil {
		return nil, err
	}

	f := identityFile{
		V:       ek.Version,
		Name:    name,
		Created: kp.CreatedAt.Unix(),
		Pub:     security.EncodePublicKey(kp.PublicKey),
		Salt:    base64.StdEncoding.EncodeToString(ek.Salt),
		Nonce:   base64.StdEncoding.EncodeToString(ek.Nonce),
		Cipher:  base64.StdEncoding.EncodeToString(ek.Ciphertext),
	}

	if err := s.write(f); err != nil {
		return nil, err
	}

	return &Identity{
		Name:      name,
		CreatedAt: kp.CreatedAt,
		PrivKey:   kp.PrivateKey,
		PubKey:    kp.PublicKey,
	}, nil
}

// Unlock decrypts the stored identity with the given password.
func (s *IdentityStore) Unlock(password string) (*Identity, error) {
	data, err := readFileLimited(s.path, maxStoreBytes)

	if err != nil {
		return nil, err
	}

	var f identityFile

	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("corrupt identity file: %w", err)
	}

	if f.V < 1 || f.V > 3 {
		return nil, fmt.Errorf("corrupt identity file: unsupported version %d", f.V)
	}

	salt, err := decodeB64Strict(f.Salt)

	if err != nil {
		return nil, fmt.Errorf("corrupt identity file: invalid salt: %w", err)
	}

	nonce, err := decodeB64Strict(f.Nonce)

	if err != nil {
		return nil, fmt.Errorf("corrupt identity file: invalid nonce: %w", err)
	}

	cipherText, err := decodeB64Strict(f.Cipher)

	if err != nil {
		return nil, fmt.Errorf("corrupt identity file: invalid ciphertext: %w", err)
	}

	ek := security.EncryptedKey{
		Version:    f.V,
		Salt:       salt,
		Nonce:      nonce,
		Ciphertext: cipherText,
	}

	priv, err := ek.Decrypt(password)

	if err != nil {
		return nil, err
	}

	if len(priv) != security.PrivKeySize {
		// Legacy (pre-3.0) identities hold a bare 32-byte Ed25519 seed and
		// cannot authenticate against the composite-key protocol.
		return nil, fmt.Errorf("the stored identity predates the post-quantum key format; regenerate it with `umbralink keygen -force` and re-register the client")
	}

	pub, err := security.ParsePublicKey(f.Pub)

	if err != nil {
		return nil, fmt.Errorf("corrupt identity file: %w", err)
	}

	// Derive the public key from the decrypted seed and compare it with the
	// stored one: a file whose seed and public key no longer match (tampered
	// or corrupted) fails here with a clear local error instead of later as
	// a confusing server-side authentication rejection.
	derived, err := derivePublicKey(priv)

	if err != nil {
		return nil, fmt.Errorf("corrupt identity file: %w", err)
	}

	if !bytes.Equal(derived, pub) {
		return nil, errors.New("corrupt identity file: the private key does not match the stored public key")
	}

	return &Identity{
		Name:      f.Name,
		CreatedAt: time.Unix(f.Created, 0),
		PrivKey:   priv,
		PubKey:    pub,
	}, nil
}

// derivePublicKey rebuilds the composite public key from a composite private
// key seed.
func derivePublicKey(priv []byte) ([]byte, error) {
	edSeed, mlSeed, err := security.SplitPrivateKey(priv)

	if err != nil {
		return nil, err
	}

	edPub := ed25519.NewKeyFromSeed(edSeed).Public().(ed25519.PublicKey)

	mlKey, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), mlSeed)

	if err != nil {
		return nil, fmt.Errorf("invalid ml-dsa-65 seed: %w", err)
	}

	pub := make([]byte, 0, security.PubKeySize)

	pub = append(pub, edPub...)
	pub = append(pub, mlKey.PublicKey().Bytes()...)

	return pub, nil
}

func (s *IdentityStore) write(f identityFile) error {
	data, err := json.MarshalIndent(f, "", "  ")

	if err != nil {
		return err
	}

	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	return writeFileAtomic(s.path, data)
}

func decodeB64Strict(s string) ([]byte, error) {
	return base64.StdEncoding.Strict().DecodeString(s)
}

// ServerEntry is one saved server in the client's server list.
type ServerEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port,omitempty"`
	Path        string `json:"path,omitempty"` // join path ("" = server default)
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"` // base64 PNG
	Pin         string `json:"pin,omitempty"`  // base64 SHA-256 leaf cert pin
	Insecure    bool   `json:"insecure,omitempty"`
}

// EffectivePort returns the port to dial (default applied).
func (e ServerEntry) EffectivePort() int {
	if e.Port > 0 {
		return e.Port
	}

	return protocol.DefaultPort
}

// EffectivePath returns the WebTransport path to dial (default applied).
func (e ServerEntry) EffectivePath() string {
	if e.Path != "" {
		return e.Path
	}

	return protocol.DefaultPath
}

// Addr renders host:port.
func (e ServerEntry) Addr() string {
	return fmt.Sprintf("%s:%d", e.Host, e.EffectivePort())
}

// ServerStore persists the client's saved servers.
type ServerStore struct {
	path string
}

// NewServerStore creates a store for the given path (default when empty).
func NewServerStore(path string) (*ServerStore, error) {
	if path == "" {
		p, err := defaultPath("servers.json")

		if err != nil {
			return nil, err
		}

		path = p
	}

	return &ServerStore{path: path}, nil
}

// Path returns the file path.
func (s *ServerStore) Path() string { return s.path }

// Load reads the saved servers (empty list when the file does not exist).
func (s *ServerStore) Load() ([]ServerEntry, error) {
	data, err := readFileLimited(s.path, maxStoreBytes)

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var out []ServerEntry

	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("corrupt server list: %w", err)
	}

	return out, nil
}

// Save writes the server list.
func (s *ServerStore) Save(entries []ServerEntry) error {
	data, err := json.MarshalIndent(entries, "", "  ")

	if err != nil {
		return err
	}

	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	return writeFileAtomic(s.path, data)
}

// NewServerID returns a new server entry ID.
func NewServerID() string {
	return fmt.Sprintf("srv-%d", time.Now().UnixNano())
}

// ServiceStore persists the services a client wants to expose.
type ServiceStore struct {
	path string
}

// Path returns the file path.
func (s *ServiceStore) Path() string { return s.path }

// NewServiceStore creates a store for the given path (default when empty).
func NewServiceStore(path string) (*ServiceStore, error) {
	if path == "" {
		p, err := defaultPath("myservices.json")

		if err != nil {
			return nil, err
		}

		path = p
	}

	return &ServiceStore{path: path}, nil
}

// Load reads the exposed services (empty list when missing).
func (s *ServiceStore) Load() ([]protocol.Service, error) {
	data, err := readFileLimited(s.path, maxStoreBytes)

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var out []protocol.Service

	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("corrupt service list: %w", err)
	}

	return out, nil
}

// Save writes the exposed service list.
func (s *ServiceStore) Save(services []protocol.Service) error {
	data, err := json.MarshalIndent(services, "", "  ")

	if err != nil {
		return err
	}

	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	return writeFileAtomic(s.path, data)
}
