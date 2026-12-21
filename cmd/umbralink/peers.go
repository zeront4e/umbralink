package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/security"
)

// runPeers implements the "peers" command group: it inspects and edits the
// local peer-identity trust store without connecting to a server.
//
// The trust store records one manual verification decision per
// (server, peer) pair. "Verify" is deliberately manual: the user compares the
// peer's fingerprint out of band (e.g. in person or over another channel) and
// pastes the peer's public-key token, which pins exactly that key.
func runPeers(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: umbralink peers <list|verify|forget> [flags]")
		os.Exit(2)
	}

	switch args[0] {
	case "list":
		runPeersList(args[1:])
	case "verify":
		runPeersVerify(args[1:])
	case "forget":
		runPeersForget(args[1:])
	case "help", "-h", "--help":
		fmt.Print(peersUsage)
	default:
		fmt.Fprintf(os.Stderr, "unknown peers subcommand %q\n\n", args[0])
		fmt.Fprint(os.Stderr, peersUsage)
		os.Exit(2)
	}
}

const peersUsage = `umbralink peers - inspect and manage verified peer identities

Usage:
  umbralink peers list   [-server <host:port>]
  umbralink peers verify -server <host:port> -peer <name> -key <public-key-token>
  umbralink peers forget -server <host:port> -peer <name>

The client-to-client tunnel is end-to-end encrypted with a key that is
authenticated against each peer's identity key. By default that key comes from
the server (the server directory model), which protects against a passive
server but not against an actively malicious one. Marking a peer verified pins
its key locally: from then on a substituted key is detected and reported, and
in strict mode refused.

"verify" requires the peer's full public-key token (shown in their client
under Identity), compared out of band. "list" shows the fingerprint you should
compare.

Flag defaults:
  -identity <path>   identity file (its directory holds the trust store)
`

// peersStore opens the trust store that lives next to the identity file.
func peersStore(identityPath string) (*client.TrustStore, error) {
	if identityPath == "" {
		return client.NewTrustStore("")
	}

	// Reuse the identity-file directory so a portable/relocated data
	// directory keeps its trust decisions with the identity. filepath.Dir
	// handles a bare filename ("identity.json" -> ".").
	return client.NewTrustStore(filepath.Join(filepath.Dir(identityPath), "trust.json"))
}

func runPeersList(args []string) {
	fs := flag.NewFlagSet("peers list", flag.ExitOnError)

	server := fs.String("server", "", "only list peers of this server scope (host:port)")
	identityPath := fs.String("identity", "", "identity file path (default: platform config dir)")

	fs.Parse(args)

	store, err := peersStore(*identityPath)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}

	scope := ""

	if strings.TrimSpace(*server) != "" {
		scope = normalizeServerScope(*server)

		if scope == "" {
			fmt.Fprintln(os.Stderr, "error: invalid -server scope")

			os.Exit(2)
		}
	}

	entries := store.Entries(scope)

	if len(entries) == 0 {
		fmt.Println("No peer identities recorded yet.")

		return
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)

	fmt.Fprintln(tw, "SERVER\tPEER\tSTATE\tFINGERPRINT")

	for _, e := range entries {
		state := string(client.TrustUnverified)

		if e.Verified() {
			state = string(client.TrustVerified)
		}

		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Server, e.Peer, state, e.Fingerprint)
	}

	tw.Flush()
}

func runPeersVerify(args []string) {
	fs := flag.NewFlagSet("peers verify", flag.ExitOnError)

	server := fs.String("server", "", "server scope, host:port (required)")
	peer := fs.String("peer", "", "peer client name (required)")
	key := fs.String("key", "", "peer public-key token, compared out of band (required)")
	identityPath := fs.String("identity", "", "identity file path (default: platform config dir)")

	fs.Parse(args)

	scope := normalizeServerScope(*server)

	if scope == "" || *peer == "" || *key == "" {
		fmt.Fprintln(os.Stderr, "error: -server, -peer and -key are required")

		os.Exit(2)
	}

	pub, err := security.ParsePublicKey(strings.TrimSpace(*key))

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid public key: %v\n", err)

		os.Exit(1)
	}

	store, err := peersStore(*identityPath)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}

	if err := store.Verify(scope, *peer, security.EncodePublicKey(pub)); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}

	fmt.Printf("Marked %s on %s as verified.\n", *peer, scope)
	fmt.Printf("Fingerprint: %s\n", security.PublicKeyFingerprint(pub))
	fmt.Println()
	fmt.Println("Compare this fingerprint with the one shown in the peer's client (Identity tab).")
}

func runPeersForget(args []string) {
	fs := flag.NewFlagSet("peers forget", flag.ExitOnError)

	server := fs.String("server", "", "server scope, host:port (required)")
	peer := fs.String("peer", "", "peer client name (required)")
	identityPath := fs.String("identity", "", "identity file path (default: platform config dir)")

	fs.Parse(args)

	scope := normalizeServerScope(*server)

	if scope == "" || *peer == "" {
		fmt.Fprintln(os.Stderr, "error: -server and -peer are required")

		os.Exit(2)
	}

	store, err := peersStore(*identityPath)

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}

	if err := store.Forget(scope, *peer); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)

		os.Exit(1)
	}

	fmt.Printf("Removed the verification for %s on %s.\n", *peer, scope)
}

// normalizeServerScope accepts "host", "host:port", or "https://host/path"
// and returns the canonical scope used by the client (must match
// client.ServerScope exactly, or a pin would silently not apply).
func normalizeServerScope(s string) string {
	s = strings.TrimSpace(s)

	if s == "" {
		return ""
	}

	if host, port, path, err := client.ParseServerURL(s); err == nil {
		_ = path

		return client.ServerScope(host, port)
	}

	// Not a URL: split an optional :port and canonicalize the host.
	if host, portStr, err := net.SplitHostPort(s); err == nil {
		port, perr := strconv.Atoi(portStr)

		if perr != nil || port < 1 || port > 65535 {
			return ""
		}

		return client.ServerScope(host, port)
	}

	if strings.Contains(s, ":") && !strings.HasPrefix(s, "[") {
		return ""
	}

	return client.ServerScope(s, 0)
}
