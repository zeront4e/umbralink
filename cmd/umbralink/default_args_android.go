//go:build android

package main

// defaultCommand is the command assumed when umbralink is launched with no
// arguments. On Android the OS launcher starts the app directly (no CLI
// args), so it defaults to the client.
const defaultCommand = "client"
