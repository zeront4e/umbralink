//go:build !android

package main

// defaultCommand is the command assumed when umbralink is launched with no
// arguments. Empty on desktop/server builds, where a bare launch prints the
// usage and exits.
const defaultCommand = ""
