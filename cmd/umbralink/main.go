// Command umbralink is a small, secure, cross-platform tunnel built on
// WebTransport (HTTP/3 over QUIC/TLS 1.3). It runs either as a headless
// server or as a client. The single default binary includes both the
// console (headless) client and the Fyne GUI client; "client" launches the
// GUI by default and "client -headless" runs the console client. Building
// with -tags nogui drops the GUI and leaves the pure-Go headless binary.
//
// Usage:
//
//	umbralink server [flags]               run the server
//	umbralink server init [flags]          create a starter configuration.yml
//	umbralink server client add|remove|list [flags]
//	umbralink client [flags]               run a client (Fyne GUI; -headless for console)
//	umbralink keygen [flags]               generate a client keypair
//	umbralink peers list|verify|forget     manage verified peer identities
//	umbralink version
package main

import (
	"fmt"
	"os"

	"github.com/zeront4e/umbralink/internal/version"
)

func main() {
	args := os.Args[1:]

	if len(args) == 0 {
		if defaultCommand == "" {
			printUsage(os.Stderr)
			os.Exit(2)
		}

		args = []string{defaultCommand}
	}

	switch args[0] {
	case "server":
		runServer(args[1:])
	case "client":
		runClient(args[1:])
	case "keygen":
		runKeygen(args[1:])
	case "peers":
		runPeers(args[1:])
	case "shortcut-open":
		runShortcutOpen(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("%s %s\n", version.Name, version.Version)
	case "help", "--help", "-h":
		printUsage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

func printUsage(w *os.File) {
	fmt.Fprintln(w, `umbralink - secure WebTransport (QUIC/TLS) peer-to-peer service tunnel

Usage:
  umbralink server [flags]                    Run the headless server (config-driven)
  umbralink server init [flags]               Create a starter configuration.yml
  umbralink server client add [flags]         Add a client to the configuration
  umbralink server client remove [flags]      Remove a client from the configuration
  umbralink server client list [flags]        List configured clients
  umbralink client [flags]                    Run a client (Fyne GUI; -headless for the console client)
  umbralink keygen [flags]                    Generate a client keypair and print its public key
  umbralink peers list [flags]                List known peer identities and their fingerprints
  umbralink peers verify [flags]              Mark a peer's identity key as verified (pinned)
  umbralink peers forget [flags]              Remove a peer's verification decision
  umbralink version                           Print version information

Run "umbralink <command> -h" for command-specific flags.`)
}
