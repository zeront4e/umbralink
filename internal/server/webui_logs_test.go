package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// TestLogRing checks the ring's wrap-around order, the total counter, and
// handling of a line split across two Writes (no trailing newline yet).
func TestLogRing(t *testing.T) {
	r := newLogRing(3)

	for i := 0; i < 5; i++ {
		if _, err := r.Write([]byte("line" + strconv.Itoa(i) + "\n")); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	if got := r.Total(); got != 5 {
		t.Fatalf("total = %d, want 5", got)
	}

	lines := r.Lines(0)

	want := []string{"line2", "line3", "line4"}

	if len(lines) != len(want) {
		t.Fatalf("retained %d lines, want %d: %q", len(lines), len(want), lines)
	}

	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("lines = %q, want %q", lines, want)
		}
	}

	// A fragment without a trailing newline is not a line until completed.
	if _, err := r.Write([]byte("part")); err != nil {
		t.Fatalf("write partial: %v", err)
	}

	if got := r.Lines(0); len(got) != 3 || got[len(got)-1] != "line4" {
		t.Fatalf("partial line leaked into ring: %q", got)
	}

	if _, err := r.Write([]byte("ial\n")); err != nil {
		t.Fatalf("write rest: %v", err)
	}

	if got := r.Lines(2); len(got) != 2 || got[1] != "partial" {
		t.Fatalf("after completion: %q, want last line \"partial\"", got)
	}

	if got := r.Total(); got != 6 {
		t.Fatalf("total = %d, want 6", got)
	}
}

// TestWebUILogs checks the /api/logs endpoint: logged lines appear, the
// ?lines cap is honored, and the totals are reported.
func TestWebUILogs(t *testing.T) {
	dir := t.TempDir()

	s := newWebUITestServer(t, dir, Options{})

	marker := "webui-log-marker-12345"

	s.log.Print(marker)

	code, body := webuiGet(t, s, "/api/logs?lines=500", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/logs: status %d: %s", code, body)
	}

	var d struct {
		Lines    []string `json:"lines"`
		Total    int64    `json:"total"`
		Capacity int      `json:"capacity"`
	}

	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}

	found := false

	for _, l := range d.Lines {
		if strings.Contains(l, marker) {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("marker line missing from %d lines: %s", len(d.Lines), body)
	}

	if d.Total < 1 {
		t.Fatalf("total = %d, want >= 1", d.Total)
	}

	if d.Capacity != webuiLogCapacity {
		t.Fatalf("capacity = %d, want %d", d.Capacity, webuiLogCapacity)
	}

	// The cap is honored: asking for 2 lines returns at most 2.
	code, body = webuiGet(t, s, "/api/logs?lines=2", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/logs?lines=2: status %d", code)
	}

	var d2 struct {
		Lines []string `json:"lines"`
	}

	if err := json.Unmarshal([]byte(body), &d2); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}

	if len(d2.Lines) > 2 {
		t.Fatalf("returned %d lines, want at most 2", len(d2.Lines))
	}
}

// TestAuditWebUILinesClamp checks that a non-positive ?lines= value falls
// back to the documented default (200) instead of returning the whole ring,
// while a positive value still caps at the ring contents / capacity.
func TestAuditWebUILinesClamp(t *testing.T) {
	dir := t.TempDir()

	s := newWebUITestServer(t, dir, Options{})

	// More than the default, so the clamp is observable.
	for i := 0; i < 250; i++ {
		s.log.Print("audit-lines-clamp-" + strconv.Itoa(i))
	}

	var d struct {
		Lines []string `json:"lines"`
		Total int64    `json:"total"`
	}

	for _, q := range []string{"?lines=0", "?lines=-5"} {
		code, body := webuiGet(t, s, "/api/logs"+q, "", "")

		if code != http.StatusOK {
			t.Fatalf("GET /api/logs%s: status %d: %s", q, code, body)
		}

		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatalf("decode %s: %v: %s", q, err, body)
		}

		if len(d.Lines) != 200 {
			t.Fatalf("%s: returned %d lines, want the default 200", q, len(d.Lines))
		}
	}

	// A positive value above the retained count returns everything retained
	// (the cap, not the request).
	code, body := webuiGet(t, s, "/api/logs?lines=500", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/logs?lines=500: status %d", code)
	}

	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}

	if len(d.Lines) != int(d.Total) || len(d.Lines) < 250 {
		t.Fatalf("lines=500: returned %d lines, want all %d retained", len(d.Lines), d.Total)
	}

	// The default (no parameter) matches the clamped non-positive values.
	code, body = webuiGet(t, s, "/api/logs", "", "")

	if code != http.StatusOK {
		t.Fatalf("GET /api/logs: status %d", code)
	}

	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}

	if len(d.Lines) != 200 {
		t.Fatalf("no parameter: returned %d lines, want the default 200", len(d.Lines))
	}
}

// TestAuditLogRingCapsLongLines proves the in-memory ring cannot retain a
// multi-megabyte line (e.g. an unauthenticated HTTP/3 error embedding an
// oversized method token).
func TestAuditLogRingCapsLongLines(t *testing.T) {
	ring := newLogRing(4)

	if _, err := ring.Write([]byte(strings.Repeat("x", 100000) + "\n")); err != nil {
		t.Fatal(err)
	}

	lines := ring.Lines(0)
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}

	if len(lines[0]) != webuiLogMaxLineBytes {
		t.Fatalf("line length = %d, want cap %d", len(lines[0]), webuiLogMaxLineBytes)
	}
}
