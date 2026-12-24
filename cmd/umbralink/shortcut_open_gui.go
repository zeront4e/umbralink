//go:build !nogui

package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/zeront4e/umbralink/internal/shortcut"
	"github.com/zeront4e/umbralink/internal/ui"
)

// runShortcutOpen is the internal target of native service shortcuts. Native
// entries carry only an opaque id and the profile directory, never the
// configured URI.
func runShortcutOpen(args []string) {
	fs := flag.NewFlagSet("shortcut-open", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	profile := fs.String("profile", "", "client profile directory")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}

	if fs.NArg() != 1 || *profile == "" || !shortcut.ValidID(fs.Arg(0)) {
		fmt.Fprintln(os.Stderr, "usage: umbralink shortcut-open --profile <directory> <id>")
		os.Exit(2)
	}

	if err := ui.Run(ui.Options{Profile: *profile, ShortcutID: fs.Arg(0)}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
