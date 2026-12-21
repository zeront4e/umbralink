//go:build nogui

package main

// runClient is the "umbralink client" entry point when built with -tags
// nogui: there is no GUI, so it always runs the console client.
func runClient(args []string) {
	runHeadlessClient(parseClientFlags(args))
}
