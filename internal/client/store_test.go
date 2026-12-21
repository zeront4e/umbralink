package client

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeront4e/umbralink/internal/security"
)

// useTempBaseDir points the default data directory (BaseDir) at a fresh temp
// dir for the duration of the test (Linux honors XDG_CONFIG_HOME).
func useTempBaseDir(t *testing.T) string {
	t.Helper()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	def, err := BaseDir()

	if err != nil {
		t.Fatalf("BaseDir: %v", err)
	}

	// BaseDir does not create the directory.
	if err := os.MkdirAll(def, 0o700); err != nil {
		t.Fatal(err)
	}

	return def
}

func TestDataDirDefaultsToBaseDir(t *testing.T) {
	def := useTempBaseDir(t)

	dir, err := DataDir()

	if err != nil {
		t.Fatal(err)
	}

	if dir != def {
		t.Fatalf("DataDir = %q, want the default %q", dir, def)
	}
}

func TestDataDirPointerRoundTrip(t *testing.T) {
	def := useTempBaseDir(t)

	custom := t.TempDir()

	if err := SetDataDir(custom); err != nil {
		t.Fatal(err)
	}

	dir, err := DataDir()

	if err != nil {
		t.Fatal(err)
	}

	if dir != custom {
		t.Fatalf("DataDir = %q, want %q", dir, custom)
	}

	// Reset restores the default and removes the pointer file.
	if err := SetDataDir(""); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(def, dataDirPointerName)); !os.IsNotExist(err) {
		t.Fatal("pointer file still present after reset")
	}

	dir, err = DataDir()

	if err != nil {
		t.Fatal(err)
	}

	if dir != def {
		t.Fatalf("DataDir = %q, want the default %q", dir, def)
	}
}

func TestDataDirPointerMalformedFallsBack(t *testing.T) {
	def := useTempBaseDir(t)

	for _, bad := range []string{"relative/path\n", "   \n", ""} {
		if err := os.WriteFile(filepath.Join(def, dataDirPointerName), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}

		dir, err := DataDir()

		if err != nil {
			t.Fatal(err)
		}

		if dir != def {
			t.Fatalf("DataDir = %q for pointer %q, want the default", dir, bad)
		}
	}
}

func TestIdentityStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()

	st, err := NewIdentityStore(filepath.Join(dir, "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	id, err := st.Generate("alpha", "hunter2")

	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	info, err := os.Stat(st.Path())

	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity file perm = %v, want 0600", info.Mode().Perm())
	}

	meta, err := st.Meta()

	if err != nil {
		t.Fatalf("Meta: %v", err)
	}

	if meta.Name != "alpha" || !bytes.Equal(meta.PubKey, id.PubKey) {
		t.Fatalf("Meta = %+v", meta)
	}

	u, err := st.Unlock("hunter2")

	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}

	if u.Name != "alpha" || !bytes.Equal(u.PrivKey, id.PrivKey) || !bytes.Equal(u.PubKey, id.PubKey) {
		t.Fatalf("unlocked identity = %+v", u)
	}

	if _, err := st.Unlock("wrong password"); err == nil {
		t.Fatal("Unlock accepted a wrong password")
	}
}

// TestIdentityStoreUnlockRejectsTamperedPub covers the local integrity check:
// a file whose stored public key no longer matches the decrypted seed fails
// with a clear "corrupt" error at unlock time.
func TestIdentityStoreUnlockRejectsTamperedPub(t *testing.T) {
	dir := t.TempDir()

	st, err := NewIdentityStore(filepath.Join(dir, "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.Generate("alpha", "hunter2"); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	data, err := os.ReadFile(st.Path())

	if err != nil {
		t.Fatal(err)
	}

	var f identityFile

	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}

	// Flip one base64 character in the middle of the stored public-key token
	// so the file decodes fine but no longer matches the seed. (The final
	// character of a raw-base64 payload only carries padding bits, so it is
	// not a reliable tamper point.)
	colon := strings.LastIndex(f.Pub, ":")
	idx := colon + 1 + (len(f.Pub)-colon-1)/2

	pub := []byte(f.Pub)

	if pub[idx] == 'A' {
		pub[idx] = 'B'
	} else {
		pub[idx] = 'A'
	}

	f.Pub = string(pub)

	tampered, err := json.Marshal(f)

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(st.Path(), tampered, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = st.Unlock("hunter2")

	if err == nil {
		t.Fatal("Unlock accepted a tampered identity file")
	}

	if !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("error = %v, want it to name the corrupt identity file", err)
	}
}

// TestIdentityStoreRejectsLegacyEd25519Identity covers the migration path: a
// pre-3.0 identity file (a bare 32-byte Ed25519 seed) cannot authenticate
// against the composite-key protocol and must fail with a re-key hint instead
// of a confusing server-side rejection.
func TestIdentityStoreRejectsLegacyEd25519Identity(t *testing.T) {
	dir := t.TempDir()

	st, err := NewIdentityStore(filepath.Join(dir, "identity.json"))

	if err != nil {
		t.Fatal(err)
	}

	// A legacy file: a 32-byte Ed25519 seed sealed with the same KDF.
	legacySeed := make([]byte, 32)

	if _, err := rand.Read(legacySeed); err != nil {
		t.Fatal(err)
	}

	ek, err := security.EncryptPrivateKey(legacySeed, "hunter2")

	if err != nil {
		t.Fatal(err)
	}

	// A plausible composite public key for the (ignored) pub field.
	kp, err := security.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	f := identityFile{
		V:       ek.Version,
		Name:    "old-timer",
		Created: 1_600_000_000,
		Pub:     security.EncodePublicKey(kp.PublicKey),
		Salt:    base64.StdEncoding.EncodeToString(ek.Salt),
		Nonce:   base64.StdEncoding.EncodeToString(ek.Nonce),
		Cipher:  base64.StdEncoding.EncodeToString(ek.Ciphertext),
	}

	data, err := json.Marshal(f)

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(st.Path(), data, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = st.Unlock("hunter2")

	if err == nil {
		t.Fatal("Unlock accepted a legacy Ed25519-only identity")
	}

	if !strings.Contains(err.Error(), "post-quantum") || !strings.Contains(err.Error(), "keygen") {
		t.Fatalf("error = %v, want a re-key hint", err)
	}
}

// TestStoreSaveReplacesSymlink covers the atomic store write: a pre-existing
// symlink at the store path is replaced rather than followed.
func TestStoreSaveReplacesSymlink(t *testing.T) {
	dir := t.TempDir()

	st, err := NewSettingsStore(dir)

	if err != nil {
		t.Fatal(err)
	}

	victim := filepath.Join(dir, "victim.json")

	if err := os.WriteFile(victim, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(victim, st.Path()); err != nil {
		t.Fatal(err)
	}

	if err := st.Save(Settings{Theme: ThemeDark}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	fi, err := os.Lstat(st.Path())

	if err != nil {
		t.Fatal(err)
	}

	if fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("store path is still a symlink after Save")
	}

	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("store perm = %v, want 0600", fi.Mode().Perm())
	}

	got, err := st.Load()

	if err != nil {
		t.Fatal(err)
	}

	if got.Theme != ThemeDark {
		t.Fatalf("Theme = %q, want %q", got.Theme, ThemeDark)
	}

	victimData, err := os.ReadFile(victim)

	if err != nil {
		t.Fatal(err)
	}

	if string(victimData) != "victim" {
		t.Fatal("the symlink target was followed and overwritten")
	}

	// No temp file may be left behind.
	entries, err := os.ReadDir(dir)

	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 2 { // settings.json + victim.json
		t.Fatalf("dir has %d entries, want 2: %v", len(entries), entries)
	}
}

func TestSettingsStoreRoundTrip(t *testing.T) {
	st, err := NewSettingsStore(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	got, err := st.Load()

	if err != nil {
		t.Fatal(err)
	}

	if got.Theme != "" {
		t.Fatalf("fresh Load = %+v, want zero settings", got)
	}

	if err := st.Save(Settings{Theme: ThemeLight}); err != nil {
		t.Fatal(err)
	}

	got, err = st.Load()

	if err != nil {
		t.Fatal(err)
	}

	if got.Theme != ThemeLight {
		t.Fatalf("Theme = %q, want %q", got.Theme, ThemeLight)
	}
}

// TestSettingsLogDefaultsAndClamping covers the Log tab preferences: a missing
// (old) settings file must resolve to recording on, info level and one day of
// retention, and a hand-edited value is clamped into the documented bounds.
func TestSettingsLogDefaultsAndClamping(t *testing.T) {
	zero := Settings{}

	if !zero.LoggingEnabled() {
		t.Error("LoggingEnabled() = false for a fresh settings file, want the default (on)")
	}

	if got := zero.LogMinLevel(); got != DefaultLogLevel {
		t.Errorf("LogMinLevel() = %q, want %q", got, DefaultLogLevel)
	}

	if got := zero.LogRetention(); got != 24*time.Hour {
		t.Errorf("LogRetention() = %v, want 24h", got)
	}

	off := false
	low := 0
	high := 100000

	if (Settings{LogEnabled: &off}).LoggingEnabled() {
		t.Error("LoggingEnabled() = true for an explicit off")
	}

	if got := (Settings{LogLevel: "verbose"}).LogMinLevel(); got != DefaultLogLevel {
		t.Errorf("LogMinLevel(verbose) = %q, want the default %q", got, DefaultLogLevel)
	}

	if got := (Settings{LogLevel: "debug"}).LogMinLevel(); got != "debug" {
		t.Errorf("LogMinLevel(debug) = %q, want debug", got)
	}

	if got := (Settings{LogRetentionHours: &low}).LogRetention(); got != MinLogRetentionHours*time.Hour {
		t.Errorf("LogRetention(0) = %v, want the minimum %dh", got, MinLogRetentionHours)
	}

	if got := (Settings{LogRetentionHours: &high}).LogRetention(); got != MaxLogRetentionHours*time.Hour {
		t.Errorf("LogRetention(100000) = %v, want the maximum %dh", got, MaxLogRetentionHours)
	}
}
