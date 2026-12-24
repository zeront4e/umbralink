//go:build nogui

package main

import (
	"fmt"
	"os"
)

// Native service shortcuts belong to the GUI client, which is not part of a
// nogui build. Keep the command recognizable so an entry created by a GUI
// build reports the reason clearly instead of "unknown command".
func runShortcutOpen([]string) {
	fmt.Fprintln(os.Stderr, "service shortcuts require the GUI build of umbralink")
	os.Exit(1)
}
