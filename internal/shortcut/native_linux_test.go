//go:build linux && !android

package shortcut

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func iconBase64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func stubMenuRefresh(t *testing.T) {
	t.Helper()
	old := refreshApplicationsMenu
	refreshApplicationsMenu = func(string) error { return nil }
	t.Cleanup(func() { refreshApplicationsMenu = old })
}

func fallbackIconForTest(t *testing.T) []byte {
	t.Helper()
	icon := DefaultServiceIcon()
	if len(icon) == 0 {
		t.Fatal("missing fallback icon")
	}
	return icon
}

func TestLinuxNativeEntryContainsOnlyIdAndLaunchArgs(t *testing.T) {
	stubMenuRefresh(t)
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)

	work := t.TempDir()
	launch := Launch{Executable: "/opt/umbra link/umbralink", Profile: "/home/person/My Data", WorkDir: work}
	backend := NewNative(launch)
	if !backend.Supported() {
		t.Fatal("linux backend not supported")
	}

	id := "0123456789abcdef0123456789abcdef"
	rec := Shortcut{
		ID:      id,
		Label:   "My service",
		URI:     "customappid://very-secret-value",
		Service: ServiceRef{Local: true, Service: "svc"},
	}

	if err := backend.Install(rec); err != nil {
		t.Fatal(err)
	}
	if !backend.Exists(id) {
		t.Fatal("installed entry not reported")
	}

	path := filepath.Join(data, "applications", "umbralink-shortcut-"+id+".desktop")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)

	if strings.Contains(content, "very-secret-value") || strings.Contains(content, "customappid") {
		t.Fatal("configured URI leaked into native entry")
	}
	if !strings.Contains(content, "shortcut-open") || !strings.Contains(content, "--profile") || !strings.Contains(content, id) {
		t.Fatalf("launch arguments missing:\n%s", content)
	}
	if !strings.Contains(content, `Exec="/opt/umbra link/umbralink"`) {
		t.Fatalf("executable with space not quoted:\n%s", content)
	}
	if !strings.Contains(content, "Icon="+filepath.Join(work, "shortcuts", "icons", id+".png")) {
		t.Fatalf("icon path missing:\n%s", content)
	}
	if _, err := os.Stat(filepath.Join(work, "shortcuts", "icons", id+".png")); err != nil {
		t.Fatal("cached icon missing")
	}

	if err := backend.Remove(id); err != nil {
		t.Fatal(err)
	}
	if backend.Exists(id) {
		t.Fatal("removed entry still exists")
	}
}

func TestLinuxRemoveRefreshesMenuEvenWhenFileIsAlreadyGone(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	calls := 0
	old := refreshApplicationsMenu
	refreshApplicationsMenu = func(string) error { calls++; return nil }
	t.Cleanup(func() { refreshApplicationsMenu = old })

	backend := NewNative(Launch{Executable: "/bin/umbralink", Profile: "/tmp/p", WorkDir: t.TempDir()})
	if err := backend.Remove(strings.Repeat("c", 32)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("menu refresh calls = %d, want 1", calls)
	}
}

func TestLinuxEntryUsesServiceIconAndFallback(t *testing.T) {
	stubMenuRefresh(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	work := t.TempDir()
	backend := NewNative(Launch{Executable: "/bin/umbralink", Profile: "/tmp/p", WorkDir: work})

	for name, icon := range map[string][]byte{
		"service":  []byte("custom"),
		"fallback": fallbackIconForTest(t),
	} {
		id := strings.Repeat("a", 32)
		if name == "fallback" {
			id = strings.Repeat("b", 32)
		}
		rec := Shortcut{ID: id, Label: "x", Icon: iconBase64(icon), Service: ServiceRef{Local: true, Service: "x"}}
		if err := backend.Install(rec); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(work, "shortcuts", "icons", id+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(icon) {
			t.Fatalf("%s: cached icon differs", name)
		}
	}
}
