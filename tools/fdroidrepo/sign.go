package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func fileSizeAndSHA256(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}

	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}

	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// writeFileAtomic writes data to path via a temporary file in the same
// directory and an atomic rename.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}

	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		cleanup()
		return err
	}

	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}

	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}

	return nil
}

// copyFileAtomic copies src to dst (atomically, via a temp file) and returns
// the copied size and SHA-256.
func copyFileAtomic(src, dst string, perm os.FileMode) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", err
	}

	defer in.Close()

	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, "", err
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return 0, "", err
	}

	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), in)
	if err != nil {
		tmp.Close()
		cleanup()
		return 0, "", err
	}

	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		cleanup()
		return 0, "", err
	}

	if err := tmp.Close(); err != nil {
		cleanup()
		return 0, "", err
	}

	if err := os.Rename(tmpName, dst); err != nil {
		cleanup()
		return 0, "", err
	}

	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// jarEntryTime is a fixed timestamp for the data entry so identical inputs
// produce identical JAR entry metadata.
var jarEntryTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// writeUnsignedJar writes a zip archive containing exactly one file entry.
func writeUnsignedJar(jarPath, innerName string, data []byte) error {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{
		Name:     innerName,
		Method:   zip.Deflate,
		Modified: jarEntryTime,
	}

	w, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}

	if _, err := w.Write(data); err != nil {
		return err
	}

	if err := zw.Close(); err != nil {
		return err
	}

	return writeFileAtomic(jarPath, buf.Bytes(), 0o644)
}

// signJar signs jarPath in place with a JAR-only (v1) Android signature,
// mirroring what fdroidserver does: SHA-256 digests, min/max SDK 23/24 so
// apksigner picks current algorithms, and no APK signature schemes (a repo
// index is a plain JAR, not an APK).
func signJar(apksigner, jarPath, keyPath, certPath string) error {
	args := []string{
		"sign",
		"--min-sdk-version", "23",
		"--max-sdk-version", "24",
		"--v1-signing-enabled", "true",
		"--v2-signing-enabled", "false",
		"--v3-signing-enabled", "false",
		"--v4-signing-enabled", "false",
		"--key", keyPath,
		"--cert", certPath,
		jarPath,
	}

	if _, err := runTool(apksignerEnv(), apksigner, args...); err != nil {
		return fmt.Errorf("sign %s: %w", filepath.Base(jarPath), err)
	}

	return nil
}

// verifySignedJar re-opens a signed JAR and checks that it is a valid zip
// containing the expected data file (byte-identical to want) and a JAR
// signature (MANIFEST.MF, an .SF file and a signature block).
func verifySignedJar(jarPath, innerName string, want []byte) error {
	zr, err := zip.OpenReader(jarPath)
	if err != nil {
		return fmt.Errorf("%s: %w", jarPath, err)
	}

	defer zr.Close()

	var (
		gotData      []byte
		sawManifest  bool
		sawSF        bool
		sawBlockFile bool
	)

	for _, f := range zr.File {
		name := f.Name
		upper := strings.ToUpper(name)

		switch {
		case name == innerName:
			rc, err := f.Open()
			if err != nil {
				return err
			}

			gotData, err = io.ReadAll(rc)
			rc.Close()

			if err != nil {
				return err
			}

		case strings.HasPrefix(upper, "META-INF/"):
			switch {
			case upper == "META-INF/MANIFEST.MF":
				sawManifest = true
			case strings.HasSuffix(upper, ".SF"):
				sawSF = true
			case strings.HasSuffix(upper, ".RSA"), strings.HasSuffix(upper, ".EC"), strings.HasSuffix(upper, ".DSA"):
				sawBlockFile = true
			}
		}
	}

	if gotData == nil {
		return fmt.Errorf("%s: signed JAR is missing %s", jarPath, innerName)
	}

	if !bytes.Equal(gotData, want) {
		return fmt.Errorf("%s: %s inside the signed JAR differs from the file on disk", jarPath, innerName)
	}

	if !sawManifest || !sawSF || !sawBlockFile {
		return fmt.Errorf("%s: missing JAR signature entries (manifest=%v sf=%v block=%v)", jarPath, sawManifest, sawSF, sawBlockFile)
	}

	return nil
}
