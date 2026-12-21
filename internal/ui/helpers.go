//go:build !nogui

package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/png" // service icons are PNGs
	"io"
	"os"
	"path/filepath"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
)

// wrappingLabel renders a label that wraps its text at word boundaries, so
// its minimum size is only a couple of theme paddings — a full sentence (or
// a long path) never pins the container's minimum width. Only a single word
// longer than the line is broken mid-word (with TextWrapBreak every line
// could break anywhere, which read as "encr / ypted" on the phone). Use it
// for the descriptive and data labels inside the scrollable tab bodies.
func wrappingLabel(text string) *widget.Label {
	l := widget.NewLabel(text)

	l.Wrapping = fyne.TextWrapWord

	return l
}

// wrappingLabelWithStyle is wrappingLabel with an explicit alignment and text
// style. Use it for the bold / left-aligned data labels in the list rows and
// peer headers: a long name or path must wrap within the available width
// instead of pinning the container's minimum width.
func wrappingLabelWithStyle(text string, align fyne.TextAlign, style fyne.TextStyle) *widget.Label {
	l := widget.NewLabelWithStyle(text, align, style)

	l.Wrapping = fyne.TextWrapWord

	return l
}

// dialogShowInfo shows a simple informational dialog. UI thread.
func dialogShowInfo(win fyne.Window, title, msg string) {
	dialog.NewInformation(title, msg, win).Show()
}

// safeIconData reports whether data is an image small enough to render: the
// PNG header's dimensions are checked before the pixels are decoded, so a
// tiny compressed image cannot expand into gigabytes of memory.
func safeIconData(data []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))

	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return false
	}

	return cfg.Width <= config.MaxIconDimension &&
		cfg.Height <= config.MaxIconDimension &&
		cfg.Width*cfg.Height <= config.MaxIconPixels
}

// serverIcon returns the icon resource for a server entry. Entries without a
// custom icon show the umbralink mark; malformed or oversized icons are
// ignored.
func serverIcon(e client.ServerEntry) fyne.Resource {
	if e.Icon != "" {
		if data, err := base64.StdEncoding.DecodeString(e.Icon); err == nil && len(data) > 0 && safeIconData(data) {
			return fyne.NewStaticResource("icon", data)
		}
	}

	return appIcon()
}

// iconDesc renders a short description of an icon field for a form label.
func iconDesc(icon string) string {
	if icon == "" {
		return "(none)"
	}

	return "set"
}

// readIconFile reads an image file for the server form's icon picker,
// bounded at the server's icon payload limit. The bytes are base64-encoded
// straight into the saved server list (and every topology-carrying save), so
// an unbounded read of a multi-gigabyte image would exhaust memory and pin
// the oversized blob in the file; anything larger than the limit is refused
// instead.
func readIconFile(path string) ([]byte, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, config.MaxIconBytes+1))

	if err != nil {
		return nil, err
	}

	if len(data) > config.MaxIconBytes {
		return nil, fmt.Errorf("image is larger than the %d-byte icon limit", config.MaxIconBytes)
	}

	return data, nil
}

// baseName returns the final path element.
func baseName(p string) string {
	return filepath.Base(p)
}
