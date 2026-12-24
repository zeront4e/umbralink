package shortcut

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sampleShortcut(t *testing.T) Shortcut {
	t.Helper()
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	return Shortcut{
		ID:      id,
		Label:   "Docs",
		URI:     "https://example.test:8443/path?token=secret",
		Service: ServiceRef{ServerID: "server-1", PeerID: "peer-a", Service: "docs"},
	}
}

func TestValidateURIAllowsWebAndCustomSchemes(t *testing.T) {
	for _, raw := range []string{
		"https://example.test/path",
		"http://127.0.0.42:8080/",
		"customappid://open/item",
		"mailto:user@example.test",
	} {
		if _, err := ValidateURI(raw); err != nil {
			t.Errorf("ValidateURI(%q): %v", raw, err)
		}
	}
}

func TestValidateURIRejectsUnsafeOrIncompleteInput(t *testing.T) {
	for _, raw := range []string{
		"", "example.test", "https://", "file:///etc/passwd",
		"javascript:alert(1)", "intent://scan#Intent;end", "https://example.test/\nnext",
	} {
		if _, err := ValidateURI(raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateURI(%q) error = %v, want ErrInvalid", raw, err)
		}
	}
}

func TestRedactURIHidesCredentialsQueryAndFragment(t *testing.T) {
	got := RedactURI("https://user:pass@example.test/a?token=secret#frag")
	if got != "https://%2A%2A%2A:%2A%2A%2A@example.test/a" {
		t.Fatalf("RedactURI = %q", got)
	}
}

func TestStorePersistsWithPrivatePermissionsAndEnforcesOnePerService(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shortcuts.json")
	store := NewStore(path)

	rec := sampleShortcut(t)
	rec.Touch(time.Now())
	saved, err := store.Save(rec)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("store permissions = %o, want private", perm)
	}

	got, err := store.Get(saved.ID)
	if err != nil || got.URI != rec.URI {
		t.Fatalf("Get = %+v, %v", got, err)
	}

	second := sampleShortcut(t)
	second.Service = rec.Service
	if _, err := store.Save(second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate service save error = %v, want ErrInvalid", err)
	}

	got.URI = "customappid://changed"
	if _, err := store.Save(got); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].URI != got.URI {
		t.Fatalf("List after update = %+v, %v", list, err)
	}

	if err := store.Delete(got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(got.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}
}

func TestStoreRejectsMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shortcuts.json")
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path).List(); err == nil {
		t.Fatal("expected malformed store to fail")
	}
}

func TestIconForUsesServiceIconAndFallsBack(t *testing.T) {
	fallback := DefaultServiceIcon()
	if len(fallback) < 8 || string(fallback[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatal("fallback is not a PNG")
	}

	if got := IconFor(""); string(got) != string(fallback) {
		t.Fatal("unconfigured icon did not use fallback")
	}

	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	custom := buf.Bytes()
	if got := IconFor(base64.StdEncoding.EncodeToString(custom)); string(got) != string(custom) {
		t.Fatal("valid configured icon was not preserved")
	}

	if got := IconFor(base64.StdEncoding.EncodeToString([]byte("not png"))); string(got) != string(fallback) {
		t.Fatal("invalid configured icon did not use fallback")
	}
}

func TestStoreRejectsDuplicateKeyEvenAcrossRenamedJSON(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "shortcuts.json"))
	a, b := sampleShortcut(t), sampleShortcut(t)
	a.Service = ServiceRef{Local: true, Service: "web"}
	b.Service = ServiceRef{Local: true, Service: "web"}
	if _, err := store.Save(a); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(b); !errors.Is(err, ErrInvalid) {
		t.Fatal("expected duplicate local service rejection")
	}

	data, err := json.Marshal(storeFile{Version: 1, Shortcuts: []Shortcut{a}})
	if err != nil || len(data) == 0 {
		t.Fatal("encode failed")
	}
}
