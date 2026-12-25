package config

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// validKey is a base64-encoded 32-byte dummy Ed25519 public key.
const validKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func validConfigYAML() string {
	kp, _ := security.GenerateKeyPair()
	kp2, _ := security.GenerateKeyPair()
	return `
server:
  name: z
  listen: 0.0.0.0:8443
  subnet: 127.0.42.0/24
  local-ip: 127.0.42.4
  tls:
    self-signed: true
    validity: 24h
    dns-names: [localhost]
  key-expiry: 90d
  auth-timeout: 10s
clients:
  - name: a
    description: client A
    local-ip: 127.0.42.2
    public-key: ` + security.EncodePublicKey(kp.PublicKey) + `
    created-at: 2026-01-01T00:00:00Z
  - name: b
    local-ip: 127.0.42.3
    public-key: ` + security.EncodePublicKey(kp2.PublicKey) + `
    created-at: 2026-01-01T00:00:00Z
services:
  - name: http
    owner: z
    description: web
    ports:
      - port: 80
        protocol: tcp
    access: all
  - name: game
    owner: a
    ports:
      - port: 8475
        protocol: udp
    access: [b]
  - name: private
    owner: b
    ports:
      - port: 9000
        protocol: tcp
    access: all
`
}

func TestLoadValid(t *testing.T) {
	f, err := Load([]byte(validConfigYAML()))

	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if f.Server.EffectiveName() != "z" {
		t.Fatalf("name = %q", f.Server.EffectiveName())
	}

	if len(f.Clients) != 2 {
		t.Fatalf("clients = %d", len(f.Clients))
	}

	if f.ClientByName("a") == nil || f.ClientByName("a").LocalIP != "127.0.42.2" {
		t.Fatal("client a missing")
	}

	if f.Server.EffectiveKeyExpiry() != 90*24*time.Hour {
		t.Fatalf("key expiry = %v", f.Server.EffectiveKeyExpiry())
	}

	if len(f.Services) != 3 {
		t.Fatalf("services = %d", len(f.Services))
	}

	if !f.Services[1].Access.Allows("b") || f.Services[1].Access.Allows("a") {
		t.Fatal("access list not parsed correctly")
	}

	if !f.Services[0].Access.Allows("nobody") {
		t.Fatal("access all should allow everyone")
	}

	if f.ClientByName("a").CreatedAt.IsZero() {
		t.Fatal("created-at not parsed")
	}

	if f.Server.EffectiveServiceProbeInterval() != 5*time.Second {
		t.Fatalf("service probe interval default = %v", f.Server.EffectiveServiceProbeInterval())
	}
}

func TestServiceProbeInterval(t *testing.T) {
	f, err := Load([]byte(`
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, service-probe-interval: 3s}
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if f.Server.EffectiveServiceProbeInterval() != 3*time.Second {
		t.Fatalf("service probe interval = %v", f.Server.EffectiveServiceProbeInterval())
	}
}

func TestLoadInvalid(t *testing.T) {
	cases := map[string]string{
		"empty": "",
		"bad yaml": `
server: [
`,
		"dup client": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
clients:
  - {name: a, local-ip: 127.0.42.2, public-key: ` + validKey + `}
  - {name: a, local-ip: 127.0.42.3, public-key: ` + validKey + `}
`,
		"dup ip": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
clients:
  - {name: a, local-ip: 127.0.42.2, public-key: ` + validKey + `}
  - {name: b, local-ip: 127.0.42.2, public-key: ` + validKey + `}
`,
		"ip outside loopback": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
clients:
  - {name: a, local-ip: 10.0.0.2, public-key: ` + validKey + `}
`,
		"bad port": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
services:
  - {name: s, owner: z, ports: [{port: 99999, protocol: tcp}], access: all}
`,
		"bad protocol": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
services:
  - {name: s, owner: z, ports: [{port: 80, protocol: icmp}], access: all}
`,
		"unknown owner": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
services:
  - {name: s, owner: ghost, ports: [{port: 80, protocol: tcp}], access: all}
`,
		"unknown access client": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
clients:
  - {name: a, local-ip: 127.0.42.2, public-key: ` + validKey + `}
services:
  - {name: s, owner: z, ports: [{port: 80, protocol: tcp}], access: [ghost]}
`,
		"server ip collision": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.2}
clients:
  - {name: a, local-ip: 127.0.42.2, public-key: ` + validKey + `}
`,
		"client name equals server name": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}
clients:
  - {name: z, local-ip: 127.0.42.2, public-key: ` + validKey + `}
`,
		"negative service probe interval": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, service-probe-interval: -5s}
`,
		"acme: single label domain": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: localhost}}
`,
		"acme: uppercase domain": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: VPN.Example.COM}}
`,
		"acme: trailing dot": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: vpn.example.com.}}
`,
		"acme: with self-signed": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: vpn.example.com, self-signed: true}}
`,
		"acme: with cert/key": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: vpn.example.com, cert: /c.pem, key: /k.pem}}
`,
		"acme: port out of range": `
server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4, tls: {acme-domain: vpn.example.com, acme-http-port: 99999}}
`,
	}
	for name, yamlSrc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load([]byte(yamlSrc)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestACMEConfig(t *testing.T) {
	f, err := Load([]byte(`
server:
  name: z
  listen: 0.0.0.0:8443
  subnet: 127.0.42.0/24
  local-ip: 127.0.42.4
  tls:
    acme-domain: vpn.example.com
    acme-email: admin@example.com
    acme-http-port: 8081
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if f.Server.TLS.AcmeDomain != "vpn.example.com" {
		t.Fatalf("acme-domain = %q", f.Server.TLS.AcmeDomain)
	}

	if f.Server.TLS.AcmeEmail != "admin@example.com" {
		t.Fatalf("acme-email = %q", f.Server.TLS.AcmeEmail)
	}

	if f.Server.TLS.EffectiveAcmeHTTPPort() != 8081 {
		t.Fatalf("effective acme-http-port = %d", f.Server.TLS.EffectiveAcmeHTTPPort())
	}

	// Default port applies when unset.
	g, err := Load([]byte(`
server:
  name: z
  listen: 0.0.0.0:8443
  subnet: 127.0.42.0/24
  local-ip: 127.0.42.4
  tls: {acme-domain: vpn.example.com}
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if g.Server.TLS.EffectiveAcmeHTTPPort() != 80 {
		t.Fatalf("default acme-http-port = %d", g.Server.TLS.EffectiveAcmeHTTPPort())
	}
}

func TestDurationParsing(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"90d", 90 * 24 * time.Hour},
		{"1d6h", 30 * time.Hour},
		{"24h", 24 * time.Hour},
		{"30m", 30 * time.Minute},
		{"10s", 10 * time.Second},
		{"300", 300 * time.Second},
		{"1w", 7 * 24 * time.Hour},
	}
	for _, c := range cases {
		got, err := ParseDuration(c.in)

		if err != nil {
			t.Fatalf("ParseDuration(%q): %v", c.in, err)
		}

		if got != c.want {
			t.Fatalf("ParseDuration(%q) = %v, want %v", c.in, got, c.want)
		}
	}

	for _, bad := range []string{"", "abc", "-5"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Fatalf("ParseDuration(%q): expected error", bad)
		}
	}
}

// TestParseDurationRejectsOverflow covers digit strings long enough to wrap
// int64: they must be an error, not a silently wrapped (and possibly still
// "valid") duration.
func TestParseDurationRejectsOverflow(t *testing.T) {
	// 19 digits fit in int64 but are nonsense; 20+ digits would wrap.
	bad := []string{
		"9999999999999999999d", // 19 digits: exceeds MaxInt64, must not wrap
		"99999999999999999999", // 20 digits, bare seconds
		"184467440737095516159",
		strings.Repeat("9", 100) + "w",
	}

	for _, in := range bad {
		if _, err := ParseDuration(in); err == nil {
			t.Fatalf("ParseDuration(%q) succeeded, want an overflow error", in)
		}
	}

	// A large but representable value still parses (the guard must not
	// reject values that fit int64).
	if n, err := parseNum("9223372036854775799"); err != nil || n != 9223372036854775799 {
		t.Fatalf("parseNum = %d, %v; want 9223372036854775799", n, err)
	}
}

// TestLoadRejectsSecondDocument covers multi-document YAML: anything after a
// "---" separator must be an error, not silently ignored.
func TestLoadRejectsSecondDocument(t *testing.T) {
	base := `server: {name: z, listen: 127.0.0.1:8443, subnet: 127.0.42.0/24, local-ip: 127.0.42.4}`

	if _, err := Load([]byte(base + "\n---\n" + base + "\n")); err == nil {
		t.Fatal("Load accepted a second document")
	}

	if _, err := Load([]byte(base + "\n---\n")); err == nil {
		t.Fatal("Load accepted a trailing document separator")
	}

	// A single document still loads.
	if _, err := Load([]byte(base + "\n")); err != nil {
		t.Fatalf("Load of a single document: %v", err)
	}
}

// TestValidateLocalIPRejectsNonIPv4 covers the mesh-address rule: local IPs
// are IPv4-only, so IPv6 forms are rejected outright.
func TestValidateLocalIPRejectsNonIPv4(t *testing.T) {
	valid := []string{"127.0.42.4", "127.42.0.1"}

	for _, ip := range valid {
		if err := validateLocalIP(ip, "local-ip"); err != nil {
			t.Fatalf("validateLocalIP(%q): %v", ip, err)
		}
	}

	invalid := []string{"::1", "2001:db8::4", "127.0.0.1:8443", "127.0.0.4", "127.0.1.1"}

	for _, ip := range invalid {
		if err := validateLocalIP(ip, "local-ip"); err == nil {
			t.Fatalf("validateLocalIP(%q): want error, got nil", ip)
		}
	}

	// And the full validation path: a client with an IPv6 local-ip is
	// rejected.
	f := NewDefault()

	f.Clients = []ClientConfig{{Name: "a", LocalIP: "::1", PublicKey: validKey}}

	if err := f.Validate(); err == nil {
		t.Fatal("Validate accepted an IPv6 client local-ip")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	f, err := Load([]byte(validConfigYAML()))

	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	path := filepath.Join(t.TempDir(), "configuration.yml")

	if err := f.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := LoadFile(path)

	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}

	if len(loaded.Clients) != 2 || len(loaded.Services) != 3 {
		t.Fatalf("round trip lost data: %+v", loaded)
	}

	// saved file should be owner-only (contains public keys)
	info, _ := os.Stat(path)

	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %v, want 0600", info.Mode().Perm())
	}
}

func TestAccessMarshal(t *testing.T) {
	f := &File{
		Server:   ServerConfig{Name: "z", Listen: "127.0.0.1:8443", LocalIP: "127.0.42.4"},
		Services: []ServiceConfig{{Name: "s", Owner: "z", Ports: []ServicePortConfig{{Port: 80, Protocol: "tcp"}}, Access: Access{All: true}}},
	}

	path := filepath.Join(t.TempDir(), "c.yml")

	if err := f.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	if !strings.Contains(string(data), "access: all") {
		t.Fatalf("missing 'access: all' in output:\n%s", data)
	}
}

func TestNewJoinToken(t *testing.T) {
	for i := 0; i < 8; i++ {
		tok, err := NewJoinToken()

		if err != nil {
			t.Fatalf("NewJoinToken: %v", err)
		}

		if len(tok) != 16 {
			t.Fatalf("token length = %d, want 16 (%q)", len(tok), tok)
		}

		if !joinTokenRe.MatchString(tok) {
			t.Fatalf("token %q does not match %s", tok, joinTokenRe.String())
		}
	}

	a, _ := NewJoinToken()
	b, _ := NewJoinToken()

	if a == b {
		t.Fatalf("two generated tokens are identical: %q", a)
	}
}

func TestJoinPathValidation(t *testing.T) {
	cases := []struct {
		token   string
		wantErr bool
	}{
		{"", false},                             // empty = join requests disabled
		{"abcdefgh23456789", false},             // 16 chars
		{"abcdefghjkmnpqrstvwxyz23", false},     // 24 chars
		{"abcdefgh", true},                      // 8 chars (too short)
		{"abc", true},                           // too short
		{"abcdefghjkmnpqrstvwxz23456789", true}, // 29 chars (too long)
		{"ABCDEF23456789", true},                // uppercase not allowed
		{"abcdefg_23456789", true},              // underscore not allowed
		{"iabcdefg2345678", true},               // ambiguous "i" not allowed
		{"labcdefg2345678", true},               // ambiguous "l" not allowed
		{"oabcdefg2345678", true},               // ambiguous "o" not allowed
		{"0abcdefg2345678", true},               // ambiguous "0" not allowed
		{"1abcdefg2345678", true},               // ambiguous "1" not allowed
		{"abcdefg 2345678", true},               // space not allowed
	}
	for _, c := range cases {
		f := NewDefault()

		f.Server.JoinPath = c.token

		err := f.Validate()

		if c.wantErr && err == nil {
			t.Fatalf("Validate() with join-path %q: want error, got nil", c.token)
		}

		if !c.wantErr && err != nil {
			t.Fatalf("Validate() with join-path %q: %v", c.token, err)
		}
	}
}

func TestEffectiveJoinPath(t *testing.T) {
	f := NewDefault()

	if got := f.Server.EffectiveJoinPath(); got != "" {
		t.Fatalf("EffectiveJoinPath() with empty token = %q, want empty (joins disabled)", got)
	}

	f.Server.JoinPath = "abcdefgh23456789"

	if got := f.Server.EffectiveJoinPath(); got != protocol.DefaultPath+"/abcdefgh23456789" {
		t.Fatalf("EffectiveJoinPath() = %q, want %q", got, protocol.DefaultPath+"/abcdefgh23456789")
	}
}

func TestNextFreeLocalIP(t *testing.T) {
	f := NewDefault() // server at 127.0.42.1

	ip, err := f.NextFreeLocalIP()

	if err != nil || ip != "127.0.42.2" {
		t.Fatalf("NextFreeLocalIP = %q, %v; want 127.0.42.2", ip, err)
	}

	f.Clients = []ClientConfig{{Name: "a", LocalIP: "127.0.42.2", PublicKey: validKey}}

	ip, err = f.NextFreeLocalIP()

	if err != nil || ip != "127.0.42.3" {
		t.Fatalf("NextFreeLocalIP = %q, %v; want 127.0.42.3", ip, err)
	}

	// Server IP outside the subnet does not block the sequence. The scan
	// starts at the first usable address of the subnet.
	f.Server.LocalIP = "127.0.42.4"

	f.Clients = nil

	ip, err = f.NextFreeLocalIP()

	if err != nil || ip != "127.0.42.1" {
		t.Fatalf("NextFreeLocalIP = %q, %v; want 127.0.42.1", ip, err)
	}

	// Custom subnet: assignment follows it.
	g := NewDefault()
	g.Server.Subnet = "127.7.0.0/24"
	g.Server.LocalIP = "" // exercise the derived local-ip

	if err := g.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if got := g.Server.EffectiveLocalIP(); got != "127.7.0.1" {
		t.Fatalf("derived local-ip = %q, want 127.7.0.1", got)
	}

	g.Clients = []ClientConfig{{Name: "a", LocalIP: "127.7.0.2", PublicKey: validKey}}

	ip, err = g.NextFreeLocalIP()

	if err != nil || ip != "127.7.0.3" {
		t.Fatalf("NextFreeLocalIP = %q, %v; want 127.7.0.3", ip, err)
	}

	// Subnet full (/30: .1 server, .2 and .3 clients) -> error.
	h := NewDefault()
	h.Server.Subnet = "127.9.0.0/30"
	h.Server.LocalIP = "" // derived: 127.9.0.1

	if err := h.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	h.Clients = []ClientConfig{
		{Name: "a", LocalIP: "127.9.0.2", PublicKey: validKey},
		{Name: "b", LocalIP: "127.9.0.3", PublicKey: validKey},
	}

	if _, err := h.NextFreeLocalIP(); err == nil {
		t.Fatal("NextFreeLocalIP: expected error for full subnet")
	}
}

func TestSubnetValidation(t *testing.T) {
	cases := []struct {
		name    string
		subnet  string
		localIP string
		wantErr bool
	}{
		{"default (unset)", "", "", false},
		{"explicit default", "127.0.42.0/24", "", false},
		{"custom subnet, explicit ip", "127.7.0.0/24", "127.7.0.10", false},
		{"not a cidr", "127.7.0.10", "", true},
		{"cidr with host bits", "127.7.0.5/24", "", true},
		{"outside loopback", "10.0.0.0/24", "", true},
		{"non-ipv4", "2001:db8::/64", "", true},
		{"too small /31", "127.9.0.0/31", "", true},
		{"too small /32", "127.9.0.0/32", "", true},
		{"ip outside subnet", "127.7.0.0/24", "127.0.42.1", true},
		{"ip outside loopback", "127.7.0.0/24", "8.8.8.8", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := NewDefault()
			f.Server.Subnet = c.subnet
			f.Server.LocalIP = c.localIP
			err := f.Validate()
			if c.wantErr && err == nil {
				t.Fatalf("Validate(subnet=%q, local-ip=%q): want error, got nil", c.subnet, c.localIP)
			}
			if !c.wantErr && err != nil {
				t.Fatalf("Validate(subnet=%q, local-ip=%q): %v", c.subnet, c.localIP, err)
			}
		})
	}

	// Client outside the subnet is rejected.
	f := NewDefault()
	f.Clients = []ClientConfig{{Name: "a", LocalIP: "10.0.0.2", PublicKey: validKey}}

	if err := f.Validate(); err == nil {
		t.Fatal("Validate: want error for client outside subnet")
	}

	f = NewDefault()
	f.Clients = []ClientConfig{{Name: "a", LocalIP: "127.9.9.9", PublicKey: validKey}}

	if err := f.Validate(); err == nil {
		t.Fatal("Validate: want error for client outside default subnet")
	}
}

func TestEffectiveSubnetAndDerivedLocalIP(t *testing.T) {
	f := NewDefault()

	if got := f.Server.EffectiveSubnet(); got != "127.0.42.0/24" {
		t.Fatalf("EffectiveSubnet = %q", got)
	}

	g := &ServerConfig{Subnet: "127.0.1.0/24"}

	if got := g.EffectiveSubnet(); got != "127.0.1.0/24" {
		t.Fatalf("EffectiveSubnet = %q, want 127.0.1.0/24", got)
	}

	if got := g.EffectiveLocalIP(); got != "127.0.1.1" {
		t.Fatalf("derived local-ip = %q, want 127.0.1.1", got)
	}

	// Explicit local-ip wins over the derived one.
	g.LocalIP = "127.0.1.42"

	if got := g.EffectiveLocalIP(); got != "127.0.1.42" {
		t.Fatalf("local-ip = %q, want 127.0.1.42", got)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	// A misspelled option must be an error: silently ignoring it could (for
	// example) turn an access restriction into "everyone".
	_, err := Load([]byte("server:\n  name: server\n  key-expiryy: 90d\n"))

	if err == nil {
		t.Fatal("Load accepted an unknown key")
	}

	if !strings.Contains(err.Error(), "key-expiryy") {
		t.Fatalf("error = %v, want it to name the unknown key", err)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "configuration.example.yml"))

	if err != nil {
		t.Fatalf("read example config: %v", err)
	}

	if _, err := Load(data); err != nil {
		t.Fatalf("configuration.example.yml does not validate: %v", err)
	}
}

// pngHeader builds a PNG signature + IHDR chunk (enough for DecodeConfig)
// with the given dimensions.
func pngHeader(w, h uint32) []byte {
	var buf bytes.Buffer

	buf.WriteString("\x89PNG\r\n\x1a\n")

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // colour type: RGBA

	var length [4]byte
	binary.BigEndian.PutUint32(length[:], 13)

	buf.Write(length[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr)

	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))

	buf.Write(sum[:])

	return buf.Bytes()
}

func TestValidateIconRejectsOversizedDimensions(t *testing.T) {
	// A tiny file that declares a huge image is rejected by its header,
	// before any pixel memory is allocated.
	huge := base64.StdEncoding.EncodeToString(pngHeader(5000, 5000))

	if err := ValidateIcon(huge); err == nil {
		t.Fatal("ValidateIcon accepted a 5000x5000 icon")
	}

	// The 1x1 example icon is fine.
	ok := base64.StdEncoding.EncodeToString(pngHeader(1, 1))

	if err := ValidateIcon(ok); err != nil {
		t.Fatalf("ValidateIcon rejected a 1x1 icon: %v", err)
	}

	// Garbage and empty icons are handled explicitly.
	if err := ValidateIcon("not-base64!"); err == nil {
		t.Fatal("ValidateIcon accepted invalid base64")
	}

	if err := ValidateIcon(""); err != nil {
		t.Fatalf("empty icon: %v", err)
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"a", "client-1", "ab12"}

	for _, n := range valid {
		if err := ValidateName(n); err != nil {
			t.Fatalf("ValidateName(%q): %v", n, err)
		}
	}

	invalid := []string{"", "A", "a_b", "a b", "-a", strings.Repeat("a", 64), "a/b"}

	for _, n := range invalid {
		if err := ValidateName(n); err == nil {
			t.Fatalf("ValidateName(%q): want error, got nil", n)
		}
	}
}
