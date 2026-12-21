package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelperProcess is not a real test: it makes the test binary behave like
// aapt2 / apksigner so the tests can run without the Android SDK toolchain.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER") != "1" {
		return
	}

	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}

	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "helper: missing arguments")
		os.Exit(2)
	}

	switch args[0] {
	case "aapt2":
		// dump badging <apk>
		apk := args[len(args)-1]

		data, err := os.ReadFile(apk + ".badging")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		os.Stdout.Write(data)
		os.Exit(0)

	case "apksigner":
		switch args[1] {
		case "verify":
			apk := args[len(args)-1]

			data, err := os.ReadFile(apk + ".signer")
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}

			fmt.Printf("Signer #1 certificate DN: CN=test\n")
			fmt.Printf("Signer #1 certificate SHA-256 digest: %s\n", strings.TrimSpace(string(data)))
			fmt.Printf("Signer #1 certificate SHA-1 digest: 0000000000000000000000000000000000000000\n")
			os.Exit(0)

		case "sign":
			jar := args[len(args)-1]
			if err := fakeSignJar(jar); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}

			os.Exit(0)
		}
	}

	fmt.Fprintf(os.Stderr, "helper: unexpected command %v\n", args)
	os.Exit(2)
}

// fakeSignJar adds dummy JAR signature entries to the zip at path.
func fakeSignJar(path string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}

	type entry struct {
		name string
		data []byte
	}

	var entries []entry
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			zr.Close()
			return err
		}

		data, err := io.ReadAll(rc)
		rc.Close()

		if err != nil {
			zr.Close()
			return err
		}

		entries = append(entries, entry{name: f.Name, data: data})
	}

	zr.Close()

	entries = append(entries,
		entry{"META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\n")},
		entry{"META-INF/CERT.SF", []byte("Signature-Version: 1.0\n")},
		entry{"META-INF/CERT.RSA", []byte("fake signature block")},
	)

	out, err := os.Create(path)
	if err != nil {
		return err
	}

	zw := zip.NewWriter(out)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Deflate})
		if err != nil {
			out.Close()
			return err
		}

		if _, err := w.Write(e.data); err != nil {
			out.Close()
			return err
		}
	}

	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}

	return out.Close()
}

// fakeTools writes executable shell wrappers for aapt2 and apksigner that
// call back into TestHelperProcess.
func fakeTools(t *testing.T) (aapt2, apksigner string) {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("TEST_BIN", os.Args[0])

	script := func(name string) string {
		path := filepath.Join(dir, name)
		body := "#!/bin/sh\nGO_WANT_HELPER=1 exec \"$TEST_BIN\" -test.run='^TestHelperProcess$' -- " + name + " \"$@\"\n"
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}

		return path
	}

	return script("aapt2"), script("apksigner")
}

// fixtureAPK writes an APK stand-in plus its badging output and signer digest
// sidecars used by the fake tools.
func fixtureAPK(t *testing.T, dir, name string, versionCode int, versionName, content, signer string) string {
	t.Helper()

	apk := filepath.Join(dir, name)
	if err := os.WriteFile(apk, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture apk: %v", err)
	}

	badging := fmt.Sprintf(`package: name='io.example.app' versionCode='%d' versionName='%s' platformBuildVersionName='14'
sdkVersion:'23'
targetSdkVersion:'35'
application-label:'Example'
uses-permission: name='android.permission.INTERNET'
uses-permission: name='android.permission.WRITE_EXTERNAL_STORAGE' maxSdkVersion='28'
uses-permission-sdk-23: name='android.permission.ACCESS_FINE_LOCATION'
  uses-feature: name='android.hardware.camera'
  uses-implied-feature: name='android.hardware.camera' reason='default feature for all apps'
native-code: 'arm64-v8a' 'armeabi-v7a'
`, versionCode, versionName)

	if err := os.WriteFile(apk+".badging", []byte(badging), 0o644); err != nil {
		t.Fatalf("write fixture badging: %v", err)
	}

	if err := os.WriteFile(apk+".signer", []byte(signer), 0o644); err != nil {
		t.Fatalf("write fixture signer: %v", err)
	}

	return apk
}

const testSigner = "7406e14b77b33749bdd9a52204f99c25ba1e88563a75ebf9c9f4c853e6973846"

func writeFile(t *testing.T, path, content string) string {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	return path
}

func readJSONFile(t *testing.T, path string, v any) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	return data
}

func writeTestMetadata(t *testing.T, dir, content string) string {
	t.Helper()

	return writeFile(t, filepath.Join(dir, "metadata.json"), content)
}

func writeTestIcon(t *testing.T, dir string) string {
	t.Helper()

	png := "\x89PNG\r\n\x1a\n" + "fake icon bytes"
	return writeFile(t, filepath.Join(dir, "icon.png"), png)
}

func addOptions(t *testing.T, repoDir, apk, metadata, icon, aapt2, apksigner string) AddOptions {
	t.Helper()

	return AddOptions{
		RepoDir:   repoDir,
		Address:   "https://example.github.io/app/fdroid/repo",
		APKPath:   apk,
		Metadata:  metadata,
		IconPath:  icon,
		KeyPath:   writeFile(t, filepath.Join(t.TempDir(), "repo-key.pk8"), "key"),
		CertPath:  writeFile(t, filepath.Join(t.TempDir(), "repo-cert.pem"), "cert"),
		APKSigner: apksigner,
		AAPT2:     aapt2,
	}
}
