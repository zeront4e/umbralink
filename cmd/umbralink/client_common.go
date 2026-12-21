package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"crypto/tls"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/protocol"
	"github.com/zeront4e/umbralink/internal/security"
)

// clientFlags holds the parsed client options shared by the GUI and the
// headless console client.
type clientFlags struct {
	// headless selects the console client instead of the Fyne GUI.
	headless bool

	host       string
	port       int
	path       string
	caFile     string
	pin        string
	serverName string
	insecure   bool

	// Identity options.
	identityPath  string
	name          string
	password      string
	passwordStdin bool

	// Headless-only options.
	services    []string
	serviceAddr string
	pingEvery   string
	exitAfter   string

	// requireVerified refuses client-to-client tunnels to peers that the user
	// has not marked verified (strict trust mode).
	requireVerified bool

	// explicit records which flags were actually passed on the command line,
	// so a flag set to its default value can be told apart from a flag that
	// was not given (used by the GUI so CLI flags override the saved server
	// entry only when explicitly set).
	explicit map[string]bool
}

// given reports whether a flag was explicitly passed on the command line.
func (f clientFlags) given(name string) bool { return f.explicit[name] }

func parseClientFlags(args []string) clientFlags {
	fs := flag.NewFlagSet("client", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	headless := fs.Bool("headless", false, "run the console client instead of the Fyne GUI")
	host := fs.String("host", "", "server host (name or IP)")
	port := fs.Int("port", protocol.DefaultPort, fmt.Sprintf("server port (default %d)", protocol.DefaultPort))
	path := fs.String("path", protocol.DefaultPath, fmt.Sprintf("WebTransport path (join endpoint token; default %s)", protocol.DefaultPath))
	caFile := fs.String("ca", "", "PEM file with the CA (or CA bundle) to verify the server against")
	pin := fs.String("pin", "", "base64 SHA-256 hash of the server leaf certificate to pin")
	serverName := fs.String("server-name", "", "TLS server name (SNI) override, e.g. when dialling by IP")
	insecure := fs.Bool("insecure", false, "skip certificate verification entirely (development only)")
	identityPath := fs.String("identity", "", "identity file path (default: platform config dir)")
	name := fs.String("name", "", "override the client name from the identity file")
	password := fs.String("password", "", "passphrase for the identity key (visible in process listings; prefer -password-stdin or UMBRALINK_PASSWORD)")
	passwordStdin := fs.Bool("password-stdin", false, "read the passphrase from stdin")
	services := &stringSliceFlag{}
	fs.Var(services, "service", "headless: expose a service, repeatable, e.g. -service http:80/tcp,443/tcp")
	serviceAddr := fs.String("service-addr", "", "headless: address this client's own services are reached locally at (IP or hostname; default 127.0.0.1)")
	requireVerified := fs.Bool("require-verified", false, "refuse client-to-client tunnels to peers this client has not marked verified")
	pingEvery := fs.String("ping", "", "headless: reserved for future use")
	exitAfter := fs.String("exit-after", "", "headless: exit after a duration, e.g. 30s (0 = run until the session closes)")

	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	explicit := make(map[string]bool)

	fs.Visit(func(fl *flag.Flag) { explicit[fl.Name] = true })

	return clientFlags{
		headless:        *headless,
		host:            *host,
		port:            *port,
		path:            *path,
		caFile:          *caFile,
		pin:             *pin,
		serverName:      *serverName,
		insecure:        *insecure,
		identityPath:    *identityPath,
		name:            *name,
		password:        *password,
		passwordStdin:   *passwordStdin,
		services:        *services,
		serviceAddr:     *serviceAddr,
		pingEvery:       *pingEvery,
		exitAfter:       *exitAfter,
		requireVerified: *requireVerified,
		explicit:        explicit,
	}
}

// stringSliceFlag is a repeatable string flag that accumulates each value.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }

func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, splitAndTrim(v)...)
	return nil
}

func splitAndTrim(s string) []string {
	var out []string

	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)

		if p != "" {
			out = append(out, p)
		}
	}

	return out
}

// clientTLSConfig builds the TLS configuration from flags.
func clientTLSConfig(f clientFlags) (*tls.Config, error) {
	opts := security.ClientTLSOptions{
		CAFile:     f.caFile,
		Pin:        f.pin,
		ServerName: f.serverName,
		Insecure:   f.insecure,
	}

	return security.ClientTLSOptionsToConfig(opts)
}

// loadIdentity loads and unlocks the client identity per the flags.
func loadIdentity(f clientFlags) (*client.Identity, error) {
	store, err := client.NewIdentityStore(f.identityPath)

	if err != nil {
		return nil, err
	}

	if !store.Exists() {
		return nil, fmt.Errorf("no identity found at %s; create one with: umbralink keygen -name <name>", store.Path())
	}

	pw, err := resolvePassword(f.password, f.passwordStdin)

	if err != nil {
		return nil, err
	}

	id, err := store.Unlock(pw)

	if err != nil {
		return nil, fmt.Errorf("unlock identity: %w", err)
	}

	if f.name != "" {
		id.Name = f.name
	}

	return id, nil
}
