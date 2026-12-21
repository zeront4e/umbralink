//go:build !nogui

package ui

import (
	_ "embed"

	"fyne.io/fyne/v2"
)

// iconPNG is the embedded umbralink mark — the same art as
// umbralink-icon.png at the repository root and logo.png in
// internal/server (which the web UI serves at /logo.png).
//
//go:embed icon.png
var iconPNG []byte

// appIcon returns the umbralink mark as a Fyne resource: the window-manager
// icon, the brand header, and the default server-row icon.
func appIcon() fyne.Resource {
	return fyne.NewStaticResource("umbralink-icon", iconPNG)
}
