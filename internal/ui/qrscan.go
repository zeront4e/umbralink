//go:build !nogui

package ui

import (
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"time"

	_ "golang.org/x/image/bmp" // register bmp
	_ "image/gif"              // register gif
	_ "image/jpeg"             // register jpeg
	_ "image/png"              // register png

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"github.com/zeront4e/umbralink/internal/platform"
)

// decodeQRImage decodes a QR code from a decoded image and returns its text.
func decodeQRImage(img image.Image) (string, error) {
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)

	if err != nil {
		return "", fmt.Errorf("prepare image: %w", err)
	}

	res, err := qrcode.NewQRCodeReader().Decode(bmp, nil)

	if err != nil {
		return "", fmt.Errorf("no readable QR code found: %w", err)
	}

	return res.GetText(), nil
}

// decodeQRImageFile opens an image file (png/jpeg/gif/bmp) and decodes the
// QR code inside it.
func decodeQRImageFile(path string) (string, error) {
	f, err := os.Open(path)

	if err != nil {
		return "", err
	}

	defer f.Close()

	if st, err := f.Stat(); err != nil {
		return "", err
	} else if st.Size() <= 0 || st.Size() > 32<<20 {
		return "", fmt.Errorf("image file is too large")
	}

	// Check the header dimensions before decoding the pixels: a small file
	// can describe a huge image and exhaust memory.
	cfg, _, err := image.DecodeConfig(f)

	if err != nil {
		return "", fmt.Errorf("could not read image: %w", err)
	}

	const maxQRImageDimension = 8192
	const maxQRImagePixels = 4096 * 4096

	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxQRImageDimension || cfg.Height > maxQRImageDimension ||
		cfg.Width*cfg.Height > maxQRImagePixels {
		return "", fmt.Errorf("image is too large (%dx%d)", cfg.Width, cfg.Height)
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("could not read image: %w", err)
	}

	img, _, err := image.Decode(f)

	if err != nil {
		return "", fmt.Errorf("could not read image: %w", err)
	}

	return decodeQRImage(img)
}

// cameraCaptureTemp launches the system camera (when supported) and returns
// the path of the captured image file. The file is written to
// platform.TempDir, because os.TempDir is not writable by the app on
// Android (it is /tmp, owned by shell).
func cameraCaptureTemp() (string, error) {
	dir := platform.TempDir()

	// 0700, not the umask default: the scratch directory holds the transient
	// captured image until it is decoded, and it must not be readable by
	// other local users of a shared host (or of the device).
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	path := filepath.Join(dir, fmt.Sprintf("umbralink-cam-%d.jpg", time.Now().UnixNano()))

	// Generous: the user may first have to grant the camera permission and
	// then compose the shot.
	if err := platform.CameraCapture(path, 120*time.Second); err != nil {
		return "", err
	}

	return path, nil
}

// pickImageFile opens a native file picker restricted to images and calls cb
// with the chosen path (or empty path on cancel). UI thread.
func pickImageFile(win fyne.Window, cb func(path string, err error)) {
	d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil {
			cb("", err)
			return
		}

		if rc == nil {
			cb("", nil) // user cancelled
			return
		}

		path := rc.URI().Path()

		_ = rc.Close()

		cb(path, nil)
	}, win)

	d.SetFilter(storage.NewExtensionFileFilter([]string{".png", ".jpg", ".jpeg", ".gif", ".bmp"}))
	d.SetTitleText("Choose an image containing a QR code")
	// Show first, then size. Fyne's Resize/MinSize dereference the dialog
	// window that only exists once Show has created it — calling Resize
	// before Show nil-derefs (a hard crash).
	d.Show()
	sizeFilePicker(d, win)
}
