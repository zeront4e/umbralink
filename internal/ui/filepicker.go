//go:build !nogui && !android && !ios

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
)

// sizeFilePicker enlarges the Fyne-rendered file picker (see filePickerSize)
// so it reads less cramped when it stacks over another modal.
//
// It must be called AFTER the dialog has been shown. Fyne's FileDialog.Resize
// and MinSize both dereference the dialog's window (f.dialog.win), which does
// not exist until Show has created it — calling either before Show nil-derefs
// (a hard crash). On desktop Show creates the window synchronously, so a
// resize after Show is safe.
func sizeFilePicker(d *dialog.FileDialog, win fyne.Window) {
	d.Resize(filePickerSize(win))
}
