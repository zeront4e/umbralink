package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/security"
	"github.com/zeront4e/umbralink/internal/server"
)

func runServer(args []string) {
	if len(args) > 0 {
		switch args[0] {
		case "init":
			runServerInit(args[1:])
			return
		case "client":
			runServerClient(args[1:])
			return
		case "webui-secret":
			if err := runWebuiSecret(args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}

	runServerMain(args)
}

func runServerMain(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)

	configPath := fs.String("config", config.DefaultConfigPath, "path to the configuration file")
	webui := fs.String("webui", server.DefaultWebUIListen, "management web UI listen address (default 127.0.0.1:7243, \"off\" to disable)")
	webuiAllowExposed := fs.Bool("webui-allow-exposed", false, "allow a non-loopback web UI bind (plain HTTP. Only behind a host-loopback port publish or firewall)")

	fs.Parse(args)

	cfg, err := config.LoadFile(*configPath)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		fmt.Fprintf(os.Stderr, "Run %q to create a starter configuration.\n", "umbralink server init")
		os.Exit(1)
	}

	srv, err := server.New(server.Options{
		Cfg:               cfg,
		ConfigPath:        *configPath,
		WebUIListen:       *webui,
		WebUIAllowExposed: *webuiAllowExposed,
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	fmt.Printf("umbralink server starting on %s (WebTransport over QUIC/TLS 1.3)\n", srv.URL())

	if d := srv.ACMEDomain(); d != "" {
		// The Let's Encrypt certificate is issued during Start (its
		// fingerprint is unknown until then), so show the domain instead.
		fmt.Printf("Server name %q, %d configured client(s). Let's Encrypt certificate for %s (issued at startup)\n",
			cfg.Server.EffectiveName(), len(cfg.Clients), d)
	} else {
		fmt.Printf("Server name %q, %d configured client(s). Certificate fingerprint: %s\n",
			cfg.Server.EffectiveName(), len(cfg.Clients), srv.Fingerprint())
	}

	if je := srv.JoinEndpoint(); je != "" {
		if term.IsTerminal(int(os.Stdout.Fd())) {
			fmt.Printf("Join endpoint for unregistered clients: %s (approve them in the web UI)\n", je)
		} else {
			// The join endpoint is a bearer secret: do not write it to
			// persistent service/container logs. It is available in the
			// authenticated web UI and in the configuration file.
			fmt.Println("Join endpoint configured (not printed to non-interactive logs. View it in the authenticated web UI)")
		}
	}

	if !strings.EqualFold(*webui, "off") {
		fmt.Printf("Web UI: http://%s (a password is required. Create one with \"umbralink server webui-secret\" if it is not configured)\n",
			webuiDisplayAddr(*webui))
	}

	if err := srv.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func runServerInit(args []string) {
	fs := flag.NewFlagSet("server init", flag.ExitOnError)

	configPath := fs.String("config", config.DefaultConfigPath, "path to the configuration file")
	listen := fs.String("listen", "0.0.0.0:8443", "listen address for the starter config")

	fs.Parse(args)

	if _, err := os.Stat(*configPath); err == nil {
		fmt.Fprintf(os.Stderr, "error: %s already exists\n", *configPath)
		os.Exit(1)
	}

	cfg := config.NewDefault()
	cfg.Server.Listen = *listen

	token, err := config.NewJoinToken()

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: generating join token: %v\n", err)
		os.Exit(1)
	}

	cfg.Server.JoinPath = token

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid configuration: %v\n", err)
		os.Exit(1)
	}

	if err := cfg.Save(*configPath); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Wrote starter configuration to %s\n", *configPath)

	// The management web UI only runs when a password file exists. Create one
	// for a fresh install next to the config file so the server finds it
	// regardless of its working directory (and print the password once. Only
	// its hash is stored).
	secretPath := filepath.Join(filepath.Dir(*configPath), server.WebuiSecretFileName)

	if _, statErr := os.Stat(secretPath); statErr == nil {
		fmt.Printf("\nWeb UI password file %s already exists. Keeping it.\n", secretPath)
	} else if secret, secErr := generateWebuiSecret(webuiSecretLength); secErr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not generate a web UI password: %v\n", secErr)
	} else if secErr := writeWebuiSecretFile(secretPath, secret); secErr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not write %s: %v\n", secretPath, secErr)
	} else {
		fmt.Printf("\nWeb UI password (shown once - store it safely):\n\n  %s\n\n", secret)
		fmt.Printf("The SHA-256 hash was written to %s (0600). Any username works.\n", secretPath)
	}

	jeHost, jePort, jeErr := net.SplitHostPort(*listen)

	if jeErr != nil {
		jeHost, jePort = "0.0.0.0", ""
	}

	if jeHost == "0.0.0.0" {
		jeHost = "<server-host-or-ip>"
	}

	jeAddr := jeHost

	if jePort != "" {
		jeAddr = net.JoinHostPort(jeHost, jePort)
	}

	fmt.Printf("Join endpoint for unregistered clients: https://%s%s\n", jeAddr, cfg.Server.EffectiveJoinPath())
	fmt.Println("Add clients with: umbralink keygen && umbralink server client add -name a -ip 127.0.42.2 -key <pubkey>")
	fmt.Println("Or let a client request a join via the join endpoint and approve it in the web UI.")
}

func runServerClient(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: umbralink server client <add|remove|list> [flags]")
		os.Exit(2)
	}

	cmd := args[0]

	rest := args[1:]

	configPath := configFlag(rest)

	// config is resolved via configFlag above. Strip the token so the
	// subcommand flag parsers don't reject an undefined -config flag.
	rest = stripConfigFlag(rest)

	cfg, err := config.LoadFile(configPath)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	switch cmd {
	case "list":
		runServerClientList(cfg)
	case "add":
		runServerClientAdd(cfg, rest, configPath)
	case "remove":
		runServerClientRemove(cfg, rest, configPath)
	default:
		fmt.Fprintf(os.Stderr, "unknown client command %q (want add, remove, list)\n", cmd)
		os.Exit(2)
	}
}

func runServerClientList(cfg *config.File) {
	if len(cfg.Clients) == 0 {
		fmt.Println("no clients configured")
		return
	}

	sort.Slice(cfg.Clients, func(i, j int) bool { return cfg.Clients[i].Name < cfg.Clients[j].Name })

	fmt.Printf("%-16s %-12s %-46s %s\n", "NAME", "LOCAL IP", "PUBLIC KEY (fingerprint)", "DESCRIPTION")

	for _, c := range cfg.Clients {
		fpr := keyFingerprint(c.PublicKey)
		fmt.Printf("%-16s %-12s %-46s %s\n", c.Name, c.LocalIP, fpr, c.Description)
	}
}

func runServerClientAdd(cfg *config.File, args []string, configPath string) {
	fs := flag.NewFlagSet("server client add", flag.ExitOnError)

	name := fs.String("name", "", "client name (required)")
	ip := fs.String("ip", "", "local IP, e.g. 127.0.42.2 (required)")
	key := fs.String("key", "", "composite Ed25519+ML-DSA-65 public key token, as printed by keygen (required)")
	desc := fs.String("desc", "", "optional description")
	createdAt := fs.String("created", "", "optional RFC3339 key creation time (default now)")

	fs.Parse(args)

	if *name == "" || *ip == "" || *key == "" {
		fmt.Fprintln(os.Stderr, "error: -name, -ip and -key are required")
		os.Exit(2)
	}

	if cfg.ClientByName(*name) != nil {
		fmt.Fprintf(os.Stderr, "error: client %q already exists\n", *name)
		os.Exit(1)
	}

	var createdAtTime time.Time

	if *createdAt != "" {
		t, err := time.Parse(time.RFC3339, *createdAt)

		if err != nil {
			fmt.Fprintf(os.Stderr, "error: invalid -created: %v\n", err)
			os.Exit(1)
		}

		createdAtTime = t
	} else {
		createdAtTime = time.Now()
	}

	cfg.Clients = append(cfg.Clients, config.ClientConfig{
		Name:        *name,
		Description: *desc,
		LocalIP:     *ip,
		PublicKey:   *key,
		CreatedAt:   createdAtTime,
	})

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: configuration invalid: %v\n", err)
		os.Exit(1)
	}

	if err := cfg.Save(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Added client %q (ip=%s, created=%s)\n", *name, *ip, createdAtTime.Format(time.RFC3339))
}

func runServerClientRemove(cfg *config.File, args []string, configPath string) {
	fs := flag.NewFlagSet("server client remove", flag.ExitOnError)

	name := fs.String("name", "", "client name (required)")

	fs.Parse(args)

	if *name == "" {
		fmt.Fprintln(os.Stderr, "error: -name is required")
		os.Exit(2)
	}

	removed := false

	next := cfg.Clients[:0]

	for _, c := range cfg.Clients {
		if c.Name == *name {
			removed = true
			continue
		}

		next = append(next, c)
	}

	cfg.Clients = next

	// drop services owned by the removed client
	svcNext := cfg.Services[:0]

	for _, s := range cfg.Services {
		if s.Owner == *name {
			continue
		}
		svcNext = append(svcNext, s)
	}

	cfg.Services = svcNext

	if !removed {
		fmt.Fprintf(os.Stderr, "error: client %q not found\n", *name)
		os.Exit(1)
	}

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: configuration invalid: %v\n", err)
		os.Exit(1)
	}

	if err := cfg.Save(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Removed client %q\n", *name)
}

// webuiDisplayAddr renders a listen address as a dialable host:port for the
// startup banner.
func webuiDisplayAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)

	if err != nil {
		return addr
	}

	if host == "" {
		host = "127.0.0.1"
	}

	return net.JoinHostPort(host, port)
}

func configFlag(args []string) string {
	for i, a := range args {
		if (a == "-config" || a == "--config") && i+1 < len(args) {
			return args[i+1]
		}

		if strings.HasPrefix(a, "-config=") {
			return strings.TrimPrefix(a, "-config=")
		}

		if strings.HasPrefix(a, "--config=") {
			return strings.TrimPrefix(a, "--config=")
		}
	}

	return config.DefaultConfigPath
}

// stripConfigFlag removes the -config/--config token (and its value, if
// space-separated) from args so it does not reach a FlagSet that does not
// define the flag.
func stripConfigFlag(args []string) []string {
	out := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		switch {
		case (args[i] == "-config" || args[i] == "--config") && i+1 < len(args):
			i++ // skip the value
		case strings.HasPrefix(args[i], "-config="), strings.HasPrefix(args[i], "--config="):
			// equals form: skip this token only
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// keyFingerprint returns the fingerprint of a configured client key token, or
// a marker when the stored token is unparseable (a hand-edited config).
func keyFingerprint(token string) string {
	pub, err := security.ParsePublicKey(token)

	if err != nil {
		return "(invalid key)"
	}

	return security.PublicKeyFingerprint(pub)
}
