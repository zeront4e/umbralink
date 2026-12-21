package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateWebuiSecret(t *testing.T) {
	s, err := generateWebuiSecret(webuiSecretLength)

	if err != nil {
		t.Fatal(err)
	}

	if len(s) != webuiSecretLength {
		t.Fatalf("length = %d, want %d", len(s), webuiSecretLength)
	}

	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune(webuiSecretAlphabet, rune(s[i])) {
			t.Fatalf("unexpected rune %q at %d", s[i], i)
		}
	}

	other, err := generateWebuiSecret(webuiSecretLength)

	if err != nil {
		t.Fatal(err)
	}

	if s == other {
		t.Fatal("two generated secrets are identical")
	}
}

func TestWriteWebuiSecretFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")

	if err := writeWebuiSecretFile(path, "my-secret"); err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256([]byte("my-secret"))
	want := hex.EncodeToString(sum[:]) + "\n"
	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if string(data) != want {
		t.Fatalf("file content = %q, want %q", data, want)
	}

	fi, err := os.Stat(path)

	if err != nil {
		t.Fatal(err)
	}

	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", fi.Mode().Perm())
	}
}

// runWebuiSecretQuietly runs the command with stdout/stderr discarded and the
// given reply fed to the overwrite prompt ("" = immediate EOF).
func runWebuiSecretQuietly(t *testing.T, reply, file string) {
	t.Helper()

	oldIn, oldOut, oldErr := stdin, os.Stdout, os.Stderr

	t.Cleanup(func() { stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr })

	stdin = strings.NewReader(reply)

	discard, err := os.CreateTemp("", "webui-secret-out-*")

	if err != nil {
		t.Fatal(err)
	}

	defer discard.Close()

	os.Stdout, os.Stderr = discard, discard

	runWebuiSecret([]string{"-file", file})
}

func TestRunWebuiSecretCreatesFile(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "secret.txt")

	runWebuiSecretQuietly(t, "", path)

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if h, err := hex.DecodeString(strings.TrimSpace(string(data))); err != nil || len(h) != sha256.Size {
		t.Fatalf("file content = %q, want a 64-char hex hash", data)
	}
}

func TestRunWebuiSecretOverwritePrompt(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "secret.txt")

	original := "original\n"

	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	// Answering "n" (and an EOF) keeps the existing file untouched.
	for _, reply := range []string{"n\n", ""} {
		runWebuiSecretQuietly(t, reply, path)

		data, _ := os.ReadFile(path)

		if string(data) != original {
			t.Fatalf("reply %q: file modified despite not overwriting", reply)
		}
	}

	// Answering "y" replaces the file with a fresh hash.
	runWebuiSecretQuietly(t, "y\n", path)

	data, _ := os.ReadFile(path)

	if string(data) == original || len(strings.TrimSpace(string(data))) != 64 {
		t.Fatalf("file not rewritten with a hash: %q", data)
	}
}
