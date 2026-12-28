// Package config implements the umbralink server configuration file
// (configuration.yml): schema, parsing, strict validation, persistence, and
// runtime watching for reloads.
//
// A config is only ever applied atomically: Load/validate happens on the raw
// bytes first, and the server swaps in the new config only when the whole
// file is valid. Invalid files are rejected and the previous config stays in
// effect.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// DefaultConfigPath is the default configuration file name.
const DefaultConfigPath = "configuration.yml"

// nameRe matches valid peer/client names: lowercase labels.
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// acmeDomainRe matches a fully-qualified public domain name: two or more
// dot-separated lowercase labels of up to 63 chars each. A single host name
// is not accepted, because a public certificate for it is meaningless.
var acmeDomainRe = regexp.MustCompile(
	`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// Duration is a time.Duration that (un)marshals from human-friendly strings
// like "24h", "30m" or "90d".
type Duration time.Duration

// Std converts to time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// String renders the duration in the human-friendly form used on disk
// ("90d", "24h", "10s"). A non-positive duration renders as "0s".
func (d Duration) String() string { return formatDuration(d.Std()) }

// MarshalYAML renders as a string.
func (d Duration) MarshalYAML() (any, error) {
	return formatDuration(d.Std()), nil
}

// UnmarshalYAML parses a duration string.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string

	if err := value.Decode(&s); err != nil {
		return err
	}

	dur, err := ParseDuration(s)

	if err != nil {
		return err
	}

	*d = Duration(dur)

	return nil
}

// ParseDuration parses "90d", "24h", "10s", "300" (bare seconds) etc.
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)

	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}

	// Support day/week suffixes that time.ParseDuration lacks.
	for end := 0; end < len(s); end++ {
		switch s[end] {
		case 'd':
			n, err := parseNum(s[:end])

			if err != nil {
				return 0, err
			}

			var rest time.Duration

			if r := s[end+1:]; r != "" {
				rest, err = time.ParseDuration(r)

				if err != nil {
					return 0, fmt.Errorf("invalid duration %q: %w", s, err)
				}
			}

			if n > math.MaxInt64/int64(24*time.Hour) {
				return 0, fmt.Errorf("duration out of range: %q", s)
			}

			base := time.Duration(n) * 24 * time.Hour

			if rest > 0 && base > math.MaxInt64-rest {
				return 0, fmt.Errorf("duration out of range: %q", s)
			}

			return base + rest, nil
		case 'w':
			n, err := parseNum(s[:end])

			if err != nil {
				return 0, err
			}

			var rest time.Duration

			if r := s[end+1:]; r != "" {
				rest, err = time.ParseDuration(r)

				if err != nil {
					return 0, fmt.Errorf("invalid duration %q: %w", s, err)
				}
			}

			if n > math.MaxInt64/int64(7*24*time.Hour) {
				return 0, fmt.Errorf("duration out of range: %q", s)
			}

			base := time.Duration(n) * 7 * 24 * time.Hour

			if rest > 0 && base > math.MaxInt64-rest {
				return 0, fmt.Errorf("duration out of range: %q", s)
			}

			return base + rest, nil
		}
	}

	d, err := time.ParseDuration(s)

	if err != nil {
		if n, numErr := parseNum(s); numErr == nil {
			if n > math.MaxInt64/int64(time.Second) {
				return 0, fmt.Errorf("duration out of range: %q", s)
			}

			return time.Duration(n) * time.Second, nil
		}

		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}

	return d, nil
}

func parseNum(s string) (int64, error) {
	var n int64

	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid duration %q", s)
		}

		// Reject before the multiply-and-accumulate would wrap int64: a
		// wrapped value would silently become a bogus (often still
		// "plausible") duration instead of an error.
		if n > (math.MaxInt64-9)/10 {
			return 0, fmt.Errorf("duration number out of range: %q", s)
		}

		n = n*10 + int64(c-'0')
	}

	if n == 0 && s != "0" {
		return 0, fmt.Errorf("invalid duration %q", s)
	}

	return n, nil
}

func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}

	days := int64(d / (24 * time.Hour))

	rem := d % (24 * time.Hour)

	if rem == 0 {
		return fmt.Sprintf("%dd", days)
	}

	if days > 0 {
		return fmt.Sprintf("%dd%s", days, rem.Round(time.Second))
	}

	return d.Round(time.Second).String()
}

// TLSConfig configures the server's TLS layer.
type TLSConfig struct {
	// Cert and Key load an existing PEM certificate/key pair. When either is
	// empty (or SelfSigned is true), a self-signed certificate is generated.
	// Ignored when AcmeDomain is set.
	Cert        string   `yaml:"cert,omitempty"`
	Key         string   `yaml:"key,omitempty"`
	SelfSigned  bool     `yaml:"self-signed,omitempty"`
	Validity    Duration `yaml:"validity,omitempty"`     // lifetime of the generated cert (default 24h)
	DNSNames    []string `yaml:"dns-names,omitempty"`    // SANs for the generated cert
	IPAddresses []string `yaml:"ip-addresses,omitempty"` // IP SANs for the generated cert
	// AcmeDomain, when set, enables in-process Let's Encrypt management
	// (ACME, HTTP-01) for that domain: the server obtains and renews a real
	// certificate itself, so clients can rely on normal system trust. It is
	// mutually exclusive with SelfSigned and with Cert/Key.
	AcmeDomain string `yaml:"acme-domain,omitempty"`
	// AcmeEmail is the optional contact address registered with the ACME
	// account (Lets's Encrypt certificate-expiration notices).
	AcmeEmail string `yaml:"acme-email,omitempty"`
	// AcmeHTTPPort is the port the in-process ACME HTTP-01 challenge solver
	// listens on (default 80). In an unprivileged container this should be a
	// non-privileged port (e.g. 8081) with the host's 80 forwarded to it.
	AcmeHTTPPort int `yaml:"acme-http-port,omitempty"`
}

// EffectiveValidity returns the certificate validity, applying the default.
func (t TLSConfig) EffectiveValidity() time.Duration {
	if t.Validity.Std() > 0 {
		return t.Validity.Std()
	}

	return 24 * time.Hour
}

// EffectiveAcmeHTTPPort returns the ACME HTTP-01 challenge port, applying the
// default (80).
func (t TLSConfig) EffectiveAcmeHTTPPort() int {
	if t.AcmeHTTPPort > 0 {
		return t.AcmeHTTPPort
	}

	return 80
}

// DefaultSubnet is the default loopback subnet peer local IPs are taken
// from.
const DefaultSubnet = "127.0.42.0/24"

// ServerConfig holds the top-level server settings.
type ServerConfig struct {
	// Name is the identifier clients use to address the server itself
	// (default "server").
	Name string `yaml:"name,omitempty"`
	// Listen is the listen address (host:port, default 127.0.0.1:8443).
	Listen string `yaml:"listen,omitempty"`
	// Subnet is the loopback subnet (CIDR inside 127.0.0.0/8) every peer
	// local IP must live in (default 127.0.42.0/24).
	Subnet string `yaml:"subnet,omitempty"`
	// LocalIP is the local loopback IP the server itself maps to on clients
	// (must be inside the configured subnet. When unset it defaults to the
	// first usable address of the subnet, 127.0.42.1 for the default).
	LocalIP string    `yaml:"local-ip,omitempty"`
	TLS     TLSConfig `yaml:"tls,omitempty"`
	// KeyExpiry is how long a client keypair may be old before authentication
	// is rejected (default 90d).
	KeyExpiry Duration `yaml:"key-expiry,omitempty"`
	// AuthTimeout is how long the server waits for the client's Auth message
	// after the hello (default 10s).
	AuthTimeout Duration `yaml:"auth-timeout,omitempty"`
	// ServiceProbeInterval is how often the server checks the reachability of
	// its own services and reports the result to connected clients
	// (default 5s).
	ServiceProbeInterval Duration `yaml:"service-probe-interval,omitempty"`
	// JoinPath is the token for the non-public join endpoint. Unregistered
	// clients dial "/umbralink/<token>" to be recorded for admin approval
	// (EffectiveJoinPath). When empty, join requests are also accepted on
	// the default path (back-compat).
	JoinPath string `yaml:"join-path,omitempty"`
	// JoinRequestExpiry is how long a recorded join request stays pending
	// before it is pruned (default 30d).
	JoinRequestExpiry Duration `yaml:"join-request-expiry,omitempty"`
	// MaxSessions is the maximum number of simultaneous client sessions the
	// server accepts before new connections are rejected (default 512). It
	// bounds the memory and goroutines a burst of inbound connections can
	// force the server to allocate.
	MaxSessions int `yaml:"max-sessions,omitempty"`
	// MaxSessionsPerIP bounds how many simultaneous sessions one source IP
	// may hold (default 32), so a single host cannot occupy every session
	// slot before authenticating. Raise it behind a large NAT.
	MaxSessionsPerIP int `yaml:"max-sessions-per-ip,omitempty"`
}

// EffectiveName returns the server name with default applied.
func (s ServerConfig) EffectiveName() string {
	if s.Name != "" {
		return s.Name
	}

	return "server"
}

// EffectiveListen returns the listen address with default applied.
func (s ServerConfig) EffectiveListen() string {
	if s.Listen != "" {
		return s.Listen
	}

	return "127.0.0.1:8443"
}

// EffectiveSubnet returns the loopback subnet with default applied.
func (s ServerConfig) EffectiveSubnet() string {
	if s.Subnet != "" {
		return s.Subnet
	}

	return DefaultSubnet
}

// EffectiveLocalIP returns the server's local IP with default applied. When
// LocalIP is unset it is the first usable address of the effective subnet
// (network address plus one; 127.0.42.1 for the default subnet).
func (s ServerConfig) EffectiveLocalIP() string {
	if s.LocalIP != "" {
		return s.LocalIP
	}

	if _, n, err := net.ParseCIDR(s.EffectiveSubnet()); err == nil {
		return firstUsableIn(n).String()
	}

	return "127.0.42.1"
}

// firstUsableIn returns the first usable address of an IPv4 network (the
// network address plus one), or the network address itself for networks with
// no other addresses (/31, /32).
func firstUsableIn(n *net.IPNet) net.IP {
	ip := n.IP.To4()

	if ip == nil {
		return n.IP
	}

	out := make(net.IP, 4)

	copy(out, ip)

	if ones, _ := n.Mask.Size(); ones < 31 {
		incrementIP4(out)
	}

	return out
}

// incrementIP4 adds one to a 4-byte IPv4 address, carrying across octets.
func incrementIP4(ip net.IP) {
	for i := len(ip) - 1; i >= 0; i-- {
		ip[i]++

		if ip[i] != 0 {
			break
		}
	}
}

// EffectiveKeyExpiry returns the key expiry with default applied.
func (s ServerConfig) EffectiveKeyExpiry() time.Duration {
	if s.KeyExpiry.Std() > 0 {
		return s.KeyExpiry.Std()
	}

	return 90 * 24 * time.Hour
}

// EffectiveAuthTimeout returns the auth timeout with default applied.
func (s ServerConfig) EffectiveAuthTimeout() time.Duration {
	if s.AuthTimeout.Std() > 0 {
		return s.AuthTimeout.Std()
	}

	return 10 * time.Second
}

// EffectiveServiceProbeInterval returns the service probe interval with
// default applied.
func (s ServerConfig) EffectiveServiceProbeInterval() time.Duration {
	if s.ServiceProbeInterval.Std() > 0 {
		return s.ServiceProbeInterval.Std()
	}

	return 5 * time.Second
}

// EffectiveJoinPath returns the HTTP path that unregistered clients dial to
// request a join: "/umbralink/<token>" when JoinPath is set, or "" when no
// join path is configured (join requests are then disabled. Registered
// clients still use the default path).
func (s ServerConfig) EffectiveJoinPath() string {
	if s.JoinPath == "" {
		return ""
	}

	return protocol.DefaultPath + "/" + s.JoinPath
}

// EffectiveJoinRequestExpiry returns the join-request pending time with
// default applied.
func (s ServerConfig) EffectiveJoinRequestExpiry() time.Duration {
	if s.JoinRequestExpiry.Std() > 0 {
		return s.JoinRequestExpiry.Std()
	}

	return 30 * 24 * time.Hour
}

// EffectiveMaxSessions returns the maximum simultaneous sessions with default
// applied (512). A non-positive MaxSessions selects the default.
func (s ServerConfig) EffectiveMaxSessions() int {
	if s.MaxSessions > 0 {
		return s.MaxSessions
	}

	return 512
}

// EffectiveMaxSessionsPerIP returns the per-source-IP session cap with default
// applied (32). A non-positive MaxSessionsPerIP selects the default.
func (s ServerConfig) EffectiveMaxSessionsPerIP() int {
	if s.MaxSessionsPerIP > 0 {
		return s.MaxSessionsPerIP
	}

	return 32
}

// joinTokenRe matches valid join-path tokens: 16-24 chars of an unambiguous
// lowercase alphanumeric alphabet (no i, l, o, 0, 1). The minimum matches the
// generator's 16-char (~78-bit) token so a hand-written short token cannot
// weaken the bearer secret.
var joinTokenRe = regexp.MustCompile(`^[a-hjkmnp-tv-z2-9]{16,24}$`)

// NewJoinToken generates a random join-path token.
func NewJoinToken() (string, error) {
	const alphabet = "abcdefghjkmnpqrstvwxz23456789"

	// Reject bytes that fall outside the largest multiple of the alphabet
	// size that fits in a byte, so every character is equally likely (a
	// plain v % len(alphabet) would bias the first 256%len(alphabet) chars).
	accept := byte(256 - 256%len(alphabet))

	var out []byte

	for len(out) < 16 {
		var b [8]byte

		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}

		for _, v := range b {
			if len(out) == 16 {
				break
			}

			if v < accept {
				out = append(out, alphabet[v%byte(len(alphabet))])
			}
		}
	}

	return string(out), nil
}

// ClientConfig is one configured client.
type ClientConfig struct {
	// Name is the unique client ID.
	Name string `yaml:"name"`
	// Description is optional free text.
	Description string `yaml:"description,omitempty"`
	// LocalIP is the unique local loopback IP (inside the configured
	// server.subnet) this client maps to on other clients.
	LocalIP string `yaml:"local-ip"`
	// PublicKey is the composite Ed25519 + ML-DSA-65 public key token this
	// client must authenticate with (umbralink-key-v1:ed25519+ml-dsa-65:<base64>).
	PublicKey string `yaml:"public-key"`
	// CreatedAt is the server-recorded time the keypair was registered. It is
	// the authoritative basis for the key-expiry check. The timestamp the
	// client claims during authentication is only used for legacy entries
	// where this field is zero (and for the join-request listing).
	CreatedAt time.Time `yaml:"created-at,omitempty"`
}

// ServicePortConfig is one exposed port of a service.
type ServicePortConfig struct {
	Port     int    `yaml:"port"`
	Protocol string `yaml:"protocol"` // "tcp" or "udp"
}

// Access controls who may reach a service: all clients, or an explicit list.
type Access struct {
	All     bool
	Clients []string
}

// UnmarshalYAML accepts either "all" or a list of client names.
func (a *Access) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		var s string

		if err := value.Decode(&s); err != nil {
			return err
		}

		switch strings.ToLower(strings.TrimSpace(s)) {
		case "all", "any", "*":
			a.All = true
			return nil
		case "":
			// Explicitly empty access means owner-only (same as omitted).
			return nil
		}

		// single client name
		a.Clients = []string{s}

		return nil
	}

	if value.Kind == yaml.SequenceNode {
		var list []string

		if err := value.Decode(&list); err != nil {
			return err
		}

		a.Clients = list

		return nil
	}

	return fmt.Errorf("invalid access value (want \"all\" or a list of client names)")
}

// MarshalYAML renders as "all" or a list. An empty access (owner-only) is
// written as an empty list, never rewritten to "all": a save must not widen
// access.
func (a Access) MarshalYAML() (any, error) {
	if a.All {
		return "all", nil
	}

	if a.Clients == nil {
		return []string{}, nil
	}

	return a.Clients, nil
}

// Allows reports whether client may reach this service.
func (a Access) Allows(client string) bool {
	if a.All {
		return true
	}

	for _, c := range a.Clients {
		if c == client {
			return true
		}
	}

	return false
}

// Service sound limits. Sounds are base64 WAV/OGG/MP3 payloads used as the
// notification sound for the service. They are validated with the same
// decoder/limits as client notifications (see internal/notify).
const (
	// MaxSoundBytes bounds the base64 sound payload per service.
	MaxSoundBytes = (notify.MaxSoundBytes/3 + 1) * 4
)

// ValidateSound checks that a base64 service sound is a valid WAV, OGG Vorbis
// or MP3 notification sound within the notification limits. An empty sound is
// valid (sounds are optional).
func ValidateSound(b64 string) error {
	if b64 == "" {
		return nil
	}

	if len(b64) > MaxSoundBytes {
		return fmt.Errorf("sound too large (%d > %d bytes)", len(b64), MaxSoundBytes)
	}

	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))

	if err != nil {
		return fmt.Errorf("sound is not valid base64: %w", err)
	}

	if _, err := notify.ValidateSound(data); err != nil {
		return fmt.Errorf("sound is invalid: %w", err)
	}

	return nil
}

// ValidateNotificationURL checks the optional notification click URL for a
// service. An empty URL means the notification has no click action.
func ValidateNotificationURL(raw string) error {
	return notify.ValidateClickURL(strings.TrimSpace(raw))
}

// ServiceConfig is one configured service, exposed by the server or a client.
type ServiceConfig struct {
	// Name is the service name (unique per owner).
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
	Icon        string `yaml:"icon,omitempty"` // base64 PNG
	// Sound is an optional base64 WAV/OGG/MP3 notification sound for
	// notifications broadcast for this service.
	Sound string `yaml:"sound,omitempty"`
	// NotificationURL is an optional URL (http/https or a custom app scheme)
	// opened when a notification for this service is clicked.
	NotificationURL string `yaml:"notification-url,omitempty"`
	// HTTP marks the service as an HTTP (web) service: the GUI and the web
	// UI show a browser button that opens it at
	// http://<peer local IP>:<first tcp port>/.
	HTTP bool `yaml:"http,omitempty"`
	// Owner is "server" or a client name.
	Owner string `yaml:"owner"`
	// Ports lists the exposed ports and their protocols.
	Ports []ServicePortConfig `yaml:"ports"`
	// Access controls which clients may reach the service.
	Access Access `yaml:"access,omitempty"`
	// ListenAddress is where the owning peer listens locally
	// (default 127.0.0.1).
	ListenAddress string `yaml:"listen-address,omitempty"`
}

// EffectiveListenAddress returns the listen address with default applied.
func (s ServiceConfig) EffectiveListenAddress() string {
	if s.ListenAddress != "" {
		return s.ListenAddress
	}

	return "127.0.0.1"
}

// File is the full configuration.yml contents.
type File struct {
	Server   ServerConfig    `yaml:"server"`
	Clients  []ClientConfig  `yaml:"clients,omitempty"`
	Services []ServiceConfig `yaml:"services,omitempty"`
}

// NextFreeLocalIP returns a free local loopback IP for a new client: the
// first address of the configured subnet (starting right after the network
// address) not already used by the server or any configured client.
func (f *File) NextFreeLocalIP() (string, error) {
	subnet := f.Server.EffectiveSubnet()
	_, n, err := net.ParseCIDR(subnet)

	if err != nil {
		return "", fmt.Errorf("server.subnet %q: not a valid CIDR network", subnet)
	}

	network := n.IP.To4()

	if network == nil {
		return "", fmt.Errorf("server.subnet %q: must be an IPv4 network", subnet)
	}

	ones, _ := n.Mask.Size()

	total := 1 << uint(32-ones)

	inUse := map[string]bool{canonicalIPv4(f.Server.EffectiveLocalIP()): true}

	for i := range f.Clients {
		inUse[canonicalIPv4(f.Clients[i].LocalIP)] = true
	}

	addr := make(net.IP, 4)

	copy(addr, network)

	incrementIP4(addr) // skip the network address itself

	// Skip the broadcast address as well (the last address in the subnet).
	for i := 1; i < total-1; i++ {
		if !inUse[addr.String()] {
			return addr.String(), nil
		}

		incrementIP4(addr)
	}

	return "", fmt.Errorf("no free local IP available in %s", subnet)
}

// ClientByName returns the client config with the given name, or nil.
func (f *File) ClientByName(name string) *ClientConfig {
	for i := range f.Clients {
		if f.Clients[i].Name == name {
			return &f.Clients[i]
		}
	}

	return nil
}

// ServicesForOwner returns the configured services owned by the given peer
// ("server" or a client name).
func (f *File) ServicesForOwner(owner string) []ServiceConfig {
	var out []ServiceConfig

	for _, s := range f.Services {
		if s.Owner == owner {
			out = append(out, s)
		}
	}

	return out
}

// LoadFile reads and validates the config file at path.
func LoadFile(path string) (*File, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, err
	}

	return Load(data)
}

// Load parses and strictly validates raw config bytes. It returns an error if
// the file is invalid. Callers must keep the previous config in that case.
func Load(data []byte) (*File, error) {
	var f File

	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	// Reject unknown keys: a misspelled security-relevant option (access,
	// self-signed, key-expiry, ...) must be an error, never silently ignored.
	dec.KnownFields(true)

	if err := dec.Decode(&f); err != nil {
		if err.Error() == "EOF" {
			return nil, fmt.Errorf("empty configuration file")
		}

		return nil, fmt.Errorf("parse configuration: %w", err)
	}

	// A second "---" document would be silently ignored, hiding a stray or
	// appended (and possibly malicious) config. Make it an error.
	var rest struct{}

	if err := dec.Decode(&rest); err != nil {
		if !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("parse configuration: %w", err)
		}
	} else {
		return nil, errors.New("parse configuration: unexpected second YAML document (a config is a single document)")
	}

	if err := f.Validate(); err != nil {
		return nil, err
	}

	return &f, nil
}

// Validate strictly validates the configuration.
func (f *File) Validate() error {
	if err := validateName(f.Server.EffectiveName(), "server name"); err != nil {
		return err
	}

	if _, _, err := net.SplitHostPort(f.Server.EffectiveListen()); err != nil {
		return fmt.Errorf("server.listen %q: %w", f.Server.EffectiveListen(), err)
	}

	if err := f.validateSubnet(); err != nil {
		return err
	}

	if f.Server.KeyExpiry.Std() < 0 {
		return fmt.Errorf("server.key-expiry must be positive")
	}

	if f.Server.AuthTimeout.Std() < 0 {
		return fmt.Errorf("server.auth-timeout must be positive")
	}

	if f.Server.ServiceProbeInterval.Std() < 0 {
		return fmt.Errorf("server.service-probe-interval must be non-negative")
	}

	if f.Server.JoinPath != "" && !joinTokenRe.MatchString(f.Server.JoinPath) {
		return fmt.Errorf("server.join-path %q: must match %s", f.Server.JoinPath, joinTokenRe.String())
	}

	if f.Server.JoinRequestExpiry.Std() < 0 {
		return fmt.Errorf("server.join-request-expiry must be non-negative")
	}

	if f.Server.MaxSessions < 0 {
		return fmt.Errorf("server.max-sessions must be non-negative (0 uses the default)")
	}

	if f.Server.MaxSessionsPerIP < 0 {
		return fmt.Errorf("server.max-sessions-per-ip must be non-negative (0 uses the default)")
	}

	if err := f.validateTLS(); err != nil {
		return err
	}

	if err := f.validateClients(); err != nil {
		return err
	}

	return f.validateServices()
}

// validateTLS checks the TLS / ACME certificate configuration.
func (f *File) validateTLS() error {
	t := f.Server.TLS

	if (t.Cert == "") != (t.Key == "") {
		return fmt.Errorf("server.tls.cert and server.tls.key must be set together")
	}

	if t.SelfSigned && (t.Cert != "" || t.Key != "") {
		return fmt.Errorf("server.tls.self-signed cannot be combined with cert/key")
	}

	if p := t.AcmeHTTPPort; p != 0 && (p < 1 || p > 65535) {
		return fmt.Errorf("server.tls.acme-http-port must be 0 (default) or between 1 and 65535")
	}

	if t.AcmeDomain == "" {
		return nil
	}

	if !acmeDomainRe.MatchString(t.AcmeDomain) {
		return fmt.Errorf("server.tls.acme-domain %q: must be a fully-qualified domain name (e.g. vpn.example.com)", t.AcmeDomain)
	}

	if t.SelfSigned {
		return fmt.Errorf("server.tls.acme-domain cannot be combined with self-signed: true")
	}

	if t.Cert != "" || t.Key != "" {
		return fmt.Errorf("server.tls.acme-domain cannot be combined with cert/key")
	}

	return nil
}

// validateSubnet checks that the configured subnet is a valid IPv4 CIDR
// inside 127.0.0.0/8, large enough to hold peers, and that the server's
// local IP (explicit or derived) falls inside it.
func (f *File) validateSubnet() error {
	subnet := f.Server.EffectiveSubnet()
	ip, n, err := net.ParseCIDR(subnet)

	if err != nil {
		return fmt.Errorf("server.subnet %q: not a valid CIDR network", subnet)
	}

	if !ip.Equal(n.IP) {
		return fmt.Errorf("server.subnet %q: must be a network address (no host bits)", subnet)
	}

	network := n.IP.To4()

	if network == nil || network[0] != 127 {
		return fmt.Errorf("server.subnet %q: must be inside 127.0.0.0/8", subnet)
	}

	if isReservedLoopback(network) {
		return fmt.Errorf("server.subnet %q: must not use the host-localhost ranges 127.0.0.0/24 or 127.0.1.0/24", subnet)
	}

	if ones, _ := n.Mask.Size(); ones > 30 {
		return fmt.Errorf("server.subnet %q: must be at most /30 (at least 4 addresses)", subnet)
	}

	if err := validateLocalIP(f.Server.EffectiveLocalIP(), "server local-ip"); err != nil {
		return err
	}

	serverIP := net.ParseIP(f.Server.EffectiveLocalIP()).To4()

	if serverIP == nil || !n.Contains(serverIP) {
		return fmt.Errorf("server local-ip %q: must be inside the configured subnet %s",
			f.Server.EffectiveLocalIP(), subnet)
	}

	if isNetworkOrBroadcast(n, serverIP) {
		return fmt.Errorf("server local-ip %q: must not be the subnet network or broadcast address", f.Server.EffectiveLocalIP())
	}

	return nil
}

// isReservedLoopback reports whether ip is in the host-localhost ranges that
// clients refuse to bind: 127.0.0.0/24 (127.0.0.1 and friends) and
// 127.0.1.0/24 (the common Debian/Ubuntu hostname mapping 127.0.1.1).
func isReservedLoopback(ip net.IP) bool {
	v4 := ip.To4()

	if v4 == nil || v4[0] != 127 {
		return false
	}

	return v4[1] == 0 && (v4[2] == 0 || v4[2] == 1)
}

func isNetworkOrBroadcast(n *net.IPNet, ip net.IP) bool {
	v4 := ip.To4()
	net4 := n.IP.To4()

	if v4 == nil || net4 == nil {
		return false
	}

	ones, bits := n.Mask.Size()

	if bits != 32 || ones >= 31 {
		return false
	}

	if v4.Equal(net4) {
		return true
	}

	broadcast := make(net.IP, 4)

	for i := 0; i < 4; i++ {
		broadcast[i] = net4[i] | ^n.Mask[i]
	}

	return v4.Equal(broadcast)
}

func (f *File) validateClients() error {
	_, subnet, err := net.ParseCIDR(f.Server.EffectiveSubnet())

	if err != nil {
		return fmt.Errorf("server.subnet %q: not a valid CIDR network", f.Server.EffectiveSubnet())
	}

	seen := make(map[string]bool)
	keys := make(map[string]string)

	ips := map[string]bool{canonicalIPv4(f.Server.EffectiveLocalIP()): true}

	for i := range f.Clients {
		c := &f.Clients[i]

		if err := validateName(c.Name, "client name"); err != nil {
			return err
		}

		if c.Name == f.Server.EffectiveName() {
			return fmt.Errorf("client %q: name must not equal the server name", c.Name)
		}

		if seen[c.Name] {
			return fmt.Errorf("duplicate client name %q", c.Name)
		}

		seen[c.Name] = true

		if c.CreatedAt.IsZero() {
			return fmt.Errorf("client %q: created-at is required (re-add the client so the server records its registration time)", c.Name)
		}

		if err := validateLocalIP(c.LocalIP, fmt.Sprintf("client %q local-ip", c.Name)); err != nil {
			return err
		}

		if !subnet.Contains(net.ParseIP(c.LocalIP)) {
			return fmt.Errorf("client %q: local-ip %s is outside the configured subnet %s",
				c.Name, c.LocalIP, f.Server.EffectiveSubnet())
		}

		if isNetworkOrBroadcast(subnet, net.ParseIP(c.LocalIP)) {
			return fmt.Errorf("client %q: local-ip %s must not be the subnet network or broadcast address", c.Name, c.LocalIP)
		}

		if ips[canonicalIPv4(c.LocalIP)] {
			return fmt.Errorf("client %q: local-ip %s is already in use", c.Name, c.LocalIP)
		}

		ips[canonicalIPv4(c.LocalIP)] = true

		pub, err := parseBase64PubKey(c.PublicKey)

		if err != nil {
			return fmt.Errorf("client %q: %w", c.Name, err)
		}

		canon := security.EncodePublicKey(pub)

		if other, dup := keys[canon]; dup {
			return fmt.Errorf("client %q: public key is already registered to client %q", c.Name, other)
		}

		keys[canon] = c.Name
	}

	return nil
}

func (f *File) validateServices() error {
	seen := make(map[string]bool)         // owner/name
	portsByOwner := make(map[string]bool) // owner/port/proto

	for i := range f.Services {
		s := &f.Services[i]

		if err := validateName(s.Name, "service name"); err != nil {
			return fmt.Errorf("service %q: %w", s.Name, err)
		}

		if s.Owner == "" {
			return fmt.Errorf("service %q: owner is required", s.Name)
		}

		if s.Owner != f.Server.EffectiveName() && f.ClientByName(s.Owner) == nil {
			return fmt.Errorf("service %q: unknown owner %q", s.Name, s.Owner)
		}

		key := s.Owner + "/" + s.Name

		if seen[key] {
			return fmt.Errorf("duplicate service %s", key)
		}

		seen[key] = true

		if err := ValidateIcon(s.Icon); err != nil {
			return fmt.Errorf("service %q: %w", s.Name, err)
		}

		if err := ValidateSound(s.Sound); err != nil {
			return fmt.Errorf("service %q: %w", s.Name, err)
		}

		if err := ValidateNotificationURL(s.NotificationURL); err != nil {
			return fmt.Errorf("service %q: invalid notification-url: %w", s.Name, err)
		}

		if len(s.Ports) == 0 {
			return fmt.Errorf("service %q: at least one port is required", s.Name)
		}

		portSeen := make(map[string]bool)

		for _, p := range s.Ports {
			if p.Port < 1 || p.Port > 65535 {
				return fmt.Errorf("service %q: invalid port %d", s.Name, p.Port)
			}

			if p.Protocol != "tcp" && p.Protocol != "udp" {
				return fmt.Errorf("service %q: port %d: protocol must be \"tcp\" or \"udp\"", s.Name, p.Port)
			}

			pk := fmt.Sprintf("%d/%s", p.Port, p.Protocol)

			if portSeen[pk] {
				return fmt.Errorf("service %q: duplicate port %s", s.Name, pk)
			}

			portSeen[pk] = true

			ownerPort := s.Owner + "/" + pk

			if portsByOwner[ownerPort] {
				return fmt.Errorf("service %q: port %s is already exposed by another service of %q", s.Name, pk, s.Owner)
			}

			portsByOwner[ownerPort] = true
		}

		for _, c := range s.Access.Clients {
			if f.ClientByName(c) == nil {
				return fmt.Errorf("service %q: access list references unknown client %q", s.Name, c)
			}
		}

		if s.ListenAddress != "" {
			ip := net.ParseIP(s.ListenAddress)

			if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
				return fmt.Errorf("service %q: invalid listen-address %q (must be a specific unicast IP)", s.Name, s.ListenAddress)
			}
		}
	}

	return nil
}

// ValidateName reports whether name is a valid peer/client name (lowercase
// label). It is exported so that names supplied by clients (join requests)
// can be checked with the same rules as configured names.
func ValidateName(name string) error {
	return validateName(name, "name")
}

func validateName(name, what string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%s %q: must match %s", what, name, nameRe.String())
	}
	return nil
}

// validateLocalIP checks that ip is a valid IPv4 address inside the
// 127.0.0.0/8 loopback range. Mesh addresses are IPv4-only (subnets, peer
// assignment and client-side listeners are all built for it), so an IPv6
// form is rejected outright rather than relying on the containment checks
// alone.
func validateLocalIP(ip, what string) error {
	if strings.Contains(ip, ":") {
		return fmt.Errorf("%s %q: must be an IPv4 address (IPv6 forms are not allowed)", what, ip)
	}

	parsed := net.ParseIP(ip)

	if parsed == nil {
		return fmt.Errorf("%s %q: not a valid IP address", what, ip)
	}

	v4 := parsed.To4()

	if v4 == nil {
		return fmt.Errorf("%s %q: must be an IPv4 address", what, ip)
	}

	if v4.String() != ip {
		return fmt.Errorf("%s %q: not a canonical IPv4 address", what, ip)
	}

	if v4[0] != 127 {
		return fmt.Errorf("%s %q: must be inside 127.0.0.0/8", what, ip)
	}

	if isReservedLoopback(v4) {
		return fmt.Errorf("%s %q: must not use the host-localhost ranges 127.0.0.0/24 or 127.0.1.0/24", what, ip)
	}

	return nil
}

func canonicalIPv4(ip string) string {
	if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil {
		if v4 := parsed.To4(); v4 != nil {
			return v4.String()
		}
	}

	return strings.TrimSpace(ip)
}

func parseBase64PubKey(b64 string) ([]byte, error) {
	key, err := security.ParsePublicKey(b64)

	if err != nil {
		return nil, fmt.Errorf("%w (a pre-3.0 Ed25519-only key must be re-registered: generate a new identity with `umbralink keygen -force` and add it with `umbralink server client add -key <token>`)", err)
	}

	return key, nil
}

// Marshal renders the config as it is written to disk: formatted YAML with
// the standard header comment.
func (f *File) Marshal() ([]byte, error) {
	data, err := yaml.Marshal(f)

	if err != nil {
		return nil, fmt.Errorf("marshal configuration: %w", err)
	}

	out := []byte("# umbralink server configuration\n# See docs/configuration.example.yml / README.md for the full schema.\n")

	out = append(out, data...)

	return out, nil
}

// Save writes the config back to path (formatted YAML, mode 0600) atomically
// (temp file + rename), so a crash mid-write can never leave a truncated
// config that would fail to load on the next start.
func (f *File) Save(path string) error {
	out, err := f.Marshal()

	if err != nil {
		return err
	}

	return writeFileAtomic(path, out)
}

// writeFileAtomic writes data to path with mode 0600: a temp file in the
// same directory is written fully, then renamed over the target, so a reader
// never sees a partial file and a pre-existing symlink at path is replaced
// rather than followed.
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

// NewDefault returns a starter configuration.
func NewDefault() *File {
	return &File{
		Server: ServerConfig{
			Name:      "server",
			Listen:    "0.0.0.0:8443",
			Subnet:    DefaultSubnet,
			LocalIP:   "127.0.42.1",
			KeyExpiry: Duration(90 * 24 * time.Hour),
		},
	}
}
