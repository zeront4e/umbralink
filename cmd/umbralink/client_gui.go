//go:build !nogui

package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zeront4e/umbralink/internal/ui"
)

// runClient is the "umbralink client" entry point. By default it launches the
// Fyne GUI; -headless runs the console client instead.
func runClient(args []string) {
	f := parseClientFlags(args)

	if f.headless {
		runHeadlessClient(f)
		return
	}

	if err := runGUIClient(f); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// runGUIClient builds and runs the Fyne GUI client. It blocks until the window
// is closed. The GUI owns the identity, server list, and service stores; the
// command-line options seed the optional auto-connect target and unlock the
// identity non-interactively (-password / UMBRALINK_PASSWORD).
func runGUIClient(f clientFlags) error {
	// Flags override the saved server entry on auto-connect only when they
	// were actually passed: a flag at its default value must not clobber a
	// saved custom value (e.g. a saved join path).
	path := ""

	if f.given("path") {
		path = f.path
	}

	port := 0

	if f.given("port") {
		port = f.port
	}

	pin := ""

	if f.given("pin") {
		pin = f.pin
	}

	password := f.password

	if password == "" && f.passwordStdin {
		data, err := io.ReadAll(os.Stdin)

		if err != nil {
			return fmt.Errorf("read passphrase from stdin: %w", err)
		}

		password = strings.TrimRight(string(data), "\r\n")
	}

	if password == "" {
		password = os.Getenv("UMBRALINK_PASSWORD")
	}

	var requireVerified *bool

	if f.given("require-verified") {
		v := f.requireVerified
		requireVerified = &v
	}

	return ui.Run(ui.Options{
		IdentityPath:    f.identityPath,
		Name:            f.name,
		Password:        password,
		Host:            f.host,
		Port:            port,
		Path:            path,
		Pin:             pin,
		CAFile:          f.caFile,
		ServerName:      f.serverName,
		Insecure:        f.insecure,
		RequireVerified: requireVerified,
	})
}
