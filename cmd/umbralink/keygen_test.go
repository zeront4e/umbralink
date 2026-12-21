package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditKeygenOverwriteBackup covers the keygen overwrite guard: an
// existing identity file (the only copy of the client's private key) is never
// clobbered silently — a non-interactive run without -force is refused,
// -force (or an explicit yes on a terminal) backs the old file up first
// (0600, in the same directory) and proceeds, and a declined prompt touches
// nothing.
func TestAuditKeygenOverwriteBackup(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "identity.json")

	old := []byte(`{"old":"identity"}`)

	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("non-interactive without -force is refused", func(t *testing.T) {
		ok, err := guardKeygenOverwrite(path, false, false, strings.NewReader(""), &strings.Builder{})

		if err == nil || ok {
			t.Fatalf("guard = %v, %v; want a refusal error", ok, err)
		}

		data, err := os.ReadFile(path)

		if err != nil || !bytes.Equal(data, old) {
			t.Fatalf("existing identity disturbed: %q, %v", data, err)
		}
	})

	t.Run("declined prompt does not back up or overwrite", func(t *testing.T) {
		ok, err := guardKeygenOverwrite(path, false, true, strings.NewReader("n\n"), &strings.Builder{})

		if err != nil || ok {
			t.Fatalf("guard = %v, %v; want a clean decline", ok, err)
		}

		auditNoBackup(t, dir, path)

		data, _ := os.ReadFile(path)

		if !bytes.Equal(data, old) {
			t.Fatal("existing identity changed for a declined overwrite")
		}
	})

	t.Run("-force backs up and proceeds", func(t *testing.T) {
		var out strings.Builder

		ok, err := guardKeygenOverwrite(path, true, false, strings.NewReader(""), &out)

		if err != nil || !ok {
			t.Fatalf("guard = %v, %v; want proceed", ok, err)
		}

		backup := auditFindBackup(t, dir, path)

		data, err := os.ReadFile(backup)

		if err != nil || !bytes.Equal(data, old) {
			t.Fatalf("backup content = %q, %v; want the old identity", data, err)
		}

		st, err := os.Stat(backup)

		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("backup mode = %v, %v; want 0600", st.Mode(), err)
		}

		if !strings.Contains(out.String(), "backed up") {
			t.Errorf("output %q does not name the backup", out.String())
		}
	})

	t.Run("explicit yes backs up and proceeds", func(t *testing.T) {
		ok, err := guardKeygenOverwrite(path, false, true, strings.NewReader("yes\n"), &strings.Builder{})

		if err != nil || !ok {
			t.Fatalf("guard = %v, %v; want proceed", ok, err)
		}

		auditFindBackup(t, dir, path)
	})
}

// auditNoBackup asserts that no backup file was created (test helper).
func auditNoBackup(t *testing.T, dir, path string) {
	t.Helper()

	for name := range auditBackupNames(t, dir) {
		if strings.HasPrefix(name, filepath.Base(path)+".bak-") {
			t.Fatalf("backup %q created for a declined overwrite", name)
		}
	}
}

// auditFindBackup returns the backup path created for path (test helper).
func auditFindBackup(t *testing.T, dir, path string) string {
	t.Helper()

	for name := range auditBackupNames(t, dir) {
		if strings.HasPrefix(name, filepath.Base(path)+".bak-") {
			return filepath.Join(dir, name)
		}
	}

	t.Fatalf("no backup found for %s in %s", path, dir)

	return ""
}

// auditBackupNames lists the backup files in dir (test helper).
func auditBackupNames(t *testing.T, dir string) map[string]struct{} {
	t.Helper()

	entries, err := os.ReadDir(dir)

	if err != nil {
		t.Fatal(err)
	}

	names := map[string]struct{}{}

	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak-") {
			names[e.Name()] = struct{}{}
		}
	}

	return names
}
