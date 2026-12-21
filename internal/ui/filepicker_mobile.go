//go:build !nogui && (android || ios)

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
)

// sizeFilePicker is a no-op on mobile: Show hands the file picker off to the
// OS (native picker) and Fyne never creates the dialog window (f.dialog), so
// calling Resize/MinSize would nil-deref inside Fyne (a hard crash). The
// native picker sizes itself.
func sizeFilePicker(*dialog.FileDialog, fyne.Window) {}
