//go:build !nogui

package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/protocol"
)

// TestAuditDataDirPointerOwnership covers the data-directory chain check in
// trustedDataDir: an all-owned chain is trusted as-is, a not-yet-created
// target is accepted (the stores create it at first save), and a foreign
// link (planted by another local user on a shared host) is refused - the
// default directory for a foreign pointer or target, and an error for a
// foreign default directory, which has no safe fallback.
func TestAuditDataDirPointerOwnership(t *testing.T) {
	logger := log.New(io.Discard, "", 0)

	base := t.TempDir()
	target := t.TempDir()

	pointer := filepath.Join(base, pointerFileName)

	if err := os.WriteFile(pointer, []byte(target+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	orig := fileOwnedByUser

	t.Cleanup(func() { fileOwnedByUser = orig })

	// Everything owned by the current user: the pointer is followed.
	got, err := trustedDataDir(logger, base, target)

	if err != nil || got != target {
		t.Fatalf("trustedDataDir = %q, %v; want %q, nil", got, err, target)
	}

	// A target that does not exist yet is fine (the stores create it).
	missing := filepath.Join(t.TempDir(), "created-on-first-save")

	got, err = trustedDataDir(logger, base, missing)

	if err != nil || got != missing {
		t.Fatalf("trustedDataDir(missing target) = %q, %v; want %q, nil", got, err, missing)
	}

	// A default directory owned by another user has no safe fallback: refuse
	// to start.
	fileOwnedByUser = func(p string) (bool, error) {
		if p == base {
			return false, nil
		}

		return orig(p)
	}

	if _, err := trustedDataDir(logger, base, target); err == nil {
		t.Fatal("a default directory owned by another user was accepted")
	}

	// A foreign pointer is planted: ignore it and use the default location.
	fileOwnedByUser = func(p string) (bool, error) {
		if p == pointer {
			return false, nil
		}

		return orig(p)
	}

	got, err = trustedDataDir(logger, base, target)

	if err != nil || got != base {
		t.Fatalf("foreign pointer: trustedDataDir = %q, %v; want %q, nil", got, err, base)
	}

	// A foreign target is planted: ignore the pointer and use the default
	// location.
	fileOwnedByUser = func(p string) (bool, error) {
		if p == target {
			return false, nil
		}

		return orig(p)
	}

	got, err = trustedDataDir(logger, base, target)

	if err != nil || got != base {
		t.Fatalf("foreign target: trustedDataDir = %q, %v; want %q, nil", got, err, base)
	}
}

// TestAuditDataDirSummaryNamesAdoptedFiles covers the changeDataDir success
// summary: the user picking a directory from an untrusted place sees exactly
// what was adopted, with verification-off server entries called out.
func TestAuditDataDirSummaryNamesAdoptedFiles(t *testing.T) {
	got := dataDirSummary(
		[]client.ServerEntry{{Name: "s1", Insecure: true}, {Name: "s2"}, {Name: "s3", Insecure: true}},
		[]protocol.Service{{Name: "a"}, {Name: "b"}}, true)

	if want := "3 servers (2 with verification off), 2 services, identity present."; got != want {
		t.Fatalf("dataDirSummary = %q, want %q", got, want)
	}

	got = dataDirSummary(nil, nil, false)

	if want := "0 servers (0 with verification off), 0 services, no identity."; got != want {
		t.Fatalf("dataDirSummary(empty) = %q, want %q", got, want)
	}
}

// TestAuditQRImportValidatesHostAndPin covers the UI-side QR checks: the pin
// and host of a QR payload get the same format validation the manual form
// applies before the entry is saved (a malformed pin would otherwise be
// stored and only fail at connect time), the dialog tells the user that the
// QR's pin becomes the trust anchor, and a well-formed pin imports cleanly.
func TestAuditQRImportValidatesHostAndPin(t *testing.T) {
	a := newTestApp(t)

	a.showQRImportDialog()

	win := a.win

	textEntry := findDialogEntry(win)
	useText := findDialogButton(win, "Use pasted text")

	if textEntry == nil || useText == nil {
		t.Fatal("QR import dialog not found in the overlay")
	}

	// The dialog says what importing actually does.
	if !strings.Contains(auditDialogText(t, win), "trust anchor") {
		t.Error("import dialog does not warn that the QR's pin becomes the trust anchor")
	}

	// A malformed pin is rejected inline. Nothing is saved.
	test.Type(textEntry, `{"app":"umbralink","host":"vpn.example.org","pin":"not-a-hash"}`)

	test.Tap(useText)

	errLabel := findDialogErrorLabel(win)

	if errLabel == nil || !strings.Contains(errLabel.Text, "QR certificate pin") {
		t.Fatalf("error label = %v, want the pin format error", errLabel)
	}

	if n := auditEntryCount(a); n != 0 {
		t.Fatalf("%d entries saved for an invalid pin, want 0", n)
	}

	// A malformed host is rejected inline as well (ParseQRServer validates
	// the host now. The UI re-checks it as defense in depth). The property
	// under test is that nothing is imported.
	textEntry.SetText(`{"app":"umbralink","host":"bad host!"}`)

	test.Tap(useText)

	errLabel = findDialogErrorLabel(win)

	if errLabel == nil || errLabel.Text == "" {
		t.Fatalf("no error shown for an invalid host")
	}

	if n := auditEntryCount(a); n != 0 {
		t.Fatalf("%d entries saved for an invalid host, want 0", n)
	}

	// A well-formed pin (a base64 32-byte hash) imports cleanly.
	pin := base64.StdEncoding.EncodeToString(make([]byte, 32))

	textEntry.SetText(fmt.Sprintf(`{"app":"umbralink","host":"vpn.example.org","port":8443,"pin":%q}`, pin))

	test.Tap(useText)

	if errLabel != nil && !errLabel.Hidden {
		t.Fatalf("error label %q still visible after a valid payload", errLabel.Text)
	}

	a.mu.Lock()

	entries := a.entries

	a.mu.Unlock()

	if len(entries) != 1 || entries[0].Host != "vpn.example.org" || entries[0].Pin != pin {
		t.Fatalf("entries = %+v, want the imported (trimmed) server", entries)
	}
}

// TestAuditIconFileReadIsCapped covers the icon picker's read bound: a file
// at the icon limit is read in full, and a larger one is refused (the read
// stops at the limit, so a multi-gigabyte image cannot exhaust memory or pin
// an oversized base64 blob into the saved server list).
func TestAuditIconFileReadIsCapped(t *testing.T) {
	dir := t.TempDir()

	// Exactly at the limit: accepted.
	okPath := filepath.Join(dir, "ok.bin")

	if err := os.WriteFile(okPath, bytes.Repeat([]byte{1}, config.MaxIconBytes), 0o644); err != nil {
		t.Fatal(err)
	}

	data, err := readIconFile(okPath)

	if err != nil || len(data) != config.MaxIconBytes {
		t.Fatalf("readIconFile(at limit) = %d bytes, %v; want %d, nil", len(data), err, config.MaxIconBytes)
	}

	// One byte over the limit: refused.
	bigPath := filepath.Join(dir, "big.bin")

	f, err := os.Create(bigPath)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.Write(make([]byte, config.MaxIconBytes)); err != nil {
		t.Fatal(err)
	}

	if _, err := f.WriteString("x"); err != nil {
		t.Fatal(err)
	}

	f.Close()

	if data, err := readIconFile(bigPath); err == nil {
		t.Fatalf("readIconFile(over limit) = %d bytes, want an error", len(data))
	} else if !strings.Contains(err.Error(), "icon limit") {
		t.Fatalf("readIconFile error = %v, want the icon limit message", err)
	}
}

// TestAuditPeerServiceURLLoopbackOnly covers the browser-URL guard: only a
// 127.0.0.0/8 peer address builds a URL - a rogue server advertising any
// other address must not get it opened in the user's OS browser.
func TestAuditPeerServiceURLLoopbackOnly(t *testing.T) {
	svc := protocol.Service{Name: "web", HTTP: true,
		Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}}}

	// A loopback peer builds the URL at its advertised address.
	url, ok := peerServiceURL(protocol.Peer{ID: "a", LocalIP: "127.0.42.5"}, svc, "self")

	if !ok || url != "http://127.0.42.5:8080/" {
		t.Fatalf("peerServiceURL(loopback) = %q, %v; want the URL at the peer IP", url, ok)
	}

	// Own services are reached on 127.0.0.1.
	url, ok = peerServiceURL(protocol.Peer{ID: "self", LocalIP: "127.0.42.9"}, svc, "self")

	if !ok || url != "http://127.0.0.1:8080/" {
		t.Fatalf("peerServiceURL(own) = %q, %v; want the URL at 127.0.0.1", url, ok)
	}

	// Anything that is not a loopback IPv4 address never builds a URL.
	for _, ip := range []string{
		"0.0.0.0", "1.1.1.1", "10.0.0.5", "128.0.0.1", "256.1.1.1",
		"example.com", "::1", "not-an-ip", "127.0.0.1", "127.0.0.2", "127.0.1.1",
	} {
		if _, ok := peerServiceURL(protocol.Peer{ID: "a", LocalIP: ip}, svc, "self"); ok {
			t.Errorf("LocalIP %q built a browser URL", ip)
		}
	}
}

// TestAuditServiceRowOmitsBrowserButtonForNonLoopback covers the rendering
// side of the guard: an HTTP service whose peer address is not loopback
// still shows its address text, but no browser button.
func TestAuditServiceRowOmitsBrowserButtonForNonLoopback(t *testing.T) {
	a := newTestApp(t)

	svc := protocol.Service{Name: "web", HTTP: true,
		Ports: []protocol.ServicePort{{Port: 8080, Protocol: "tcp"}}}

	// Every row has the per-service Notifications button. The loopback HTTP
	// row additionally gets the browser button, while the non-loopback row
	// must not get one.
	row := a.serviceRow(protocol.Peer{ID: "a", LocalIP: "127.0.42.5"}, svc, map[string]bool{}, "self")

	if n := auditCountButtons(row); n != 2 {
		t.Fatalf("loopback row has %d buttons, want 2 (browser + notifications)", n)
	}

	row = a.serviceRow(protocol.Peer{ID: "a", LocalIP: "10.0.0.5"}, svc, map[string]bool{}, "self")

	if n := auditCountButtons(row); n != 1 {
		t.Fatalf("non-loopback row has %d buttons, want 1 (notifications only. No browser button)", n)
	}
}

// TestAuditPassphraseClearedAfterUnlock covers the CLI-provided passphrase:
// once it has unlocked the identity, it is cleared from the app so no later
// code path (or a process-memory dump) sees it - a later reconnect unlocks
// from the interactive prompt instead.
func TestAuditPassphraseClearedAfterUnlock(t *testing.T) {
	a := newConnectTestApp(t, nil) // opts.Password set, identity present

	a.promptIdentity(func(id *client.Identity, err error) {
		if err != nil || id == nil {
			t.Fatalf("promptIdentity = %v, %v; want the unlocked identity", id, err)
			return
		}

		a.mu.Lock()

		pw := a.opts.Password

		a.mu.Unlock()

		if pw != "" {
			t.Errorf("opts.Password = %q after a successful unlock, want cleared", pw)
		}
	})
}

// auditEntryCount returns the number of saved server entries (test helper).
func auditEntryCount(a *App) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return len(a.entries)
}

// auditDialogText returns the combined text of every label in win's topmost
// dialog overlay (test helper).
func auditDialogText(t *testing.T, win fyne.Window) string {
	t.Helper()

	var b strings.Builder

	walkDialogObjects(win, func(obj fyne.CanvasObject) {
		if l, ok := obj.(*widget.Label); ok {
			b.WriteString(l.Text)
			b.WriteByte('\n')
		}
	})

	return b.String()
}

// auditCountButtons counts the buttons rendered in a canvas tree (test
// helper).
func auditCountButtons(obj fyne.CanvasObject) int {
	n := 0

	switch o := obj.(type) {
	case *widget.Button:
		n = 1
	case *fyne.Container:
		for _, c := range o.Objects {
			n += auditCountButtons(c)
		}
	case *scrollInput:
		n += auditCountButtons(o.entry)
	}

	return n
}
