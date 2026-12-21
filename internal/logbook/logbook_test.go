package logbook

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixedClock returns a clock the test can advance.
func fixedClock(t *testing.T, start time.Time) *time.Time {
	t.Helper()

	now := start

	return &now
}

// openTest opens a logbook whose clock is the returned pointer, so retention
// can be exercised without sleeping. The initial prune is re-run with the test
// clock, so Open's real-clock scheduling cannot leak into the assertions.
func openTest(t *testing.T, opts Options, now *time.Time) *Logbook {
	t.Helper()

	l := Open(opts)
	l.now = func() time.Time { return *now }
	l.pruneLocked(*now)

	return l
}

func TestLevelsParseAndFilter(t *testing.T) {
	l := openTest(t, Options{Level: LevelInfo, Enabled: true}, fixedClock(t, time.Now()))

	l.Logf(LevelDebug, "debug detail")
	l.Logf(LevelInfo, "connected")
	l.Logf(LevelWarn, "slow link")
	l.Logf(LevelError, "handshake failed")

	got := l.Entries(time.Time{}, LevelInfo)

	if len(got) != 3 {
		t.Fatalf("Entries(LevelInfo) = %d entries, want 3 (debug must be dropped)", len(got))
	}

	if got[0].Message != "connected" || got[1].Level != LevelWarn || got[2].Level != LevelError {
		t.Fatalf("unexpected entries: %+v", got)
	}

	if n := len(l.Entries(time.Time{}, LevelDebug)); n != 3 {
		t.Fatalf("debug entries were not recorded at all: got %d", n)
	}

	// Lowering the level records debug lines from then on.
	l.SetLevel(LevelDebug)
	l.Logf(LevelDebug, "detail after lowering")
	if n := len(l.Entries(time.Time{}, LevelDebug)); n != 4 {
		t.Fatalf("debug entries after SetLevel = %d, want 4", n)
	}
}

func TestDisabledDropsEntriesButKeepsHistory(t *testing.T) {
	l := openTest(t, Options{Level: LevelInfo, Enabled: true}, fixedClock(t, time.Now()))

	l.Logf(LevelInfo, "before")

	l.SetEnabled(false)
	l.Logf(LevelInfo, "while disabled")

	if n := len(l.Entries(time.Time{}, LevelDebug)); n != 1 {
		t.Fatalf("entries = %d, want 1 (disabled recording must not append)", n)
	}

	if got := l.Entries(time.Time{}, LevelDebug)[0].Message; got != "before" {
		t.Fatalf("retained entry = %q, want %q (history must survive disabling)", got, "before")
	}

	l.SetEnabled(true)
	l.Logf(LevelInfo, "after")

	if n := len(l.Entries(time.Time{}, LevelDebug)); n != 2 {
		t.Fatalf("entries after re-enabling = %d, want 2", n)
	}
}

func TestRetentionPrunesAndRewritesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "umbralink.log")

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	clock := fixedClock(t, now)

	l := openTest(t, Options{
		Path:      path,
		Retention: time.Hour,
		Level:     LevelDebug,
		Enabled:   true,
	}, clock)

	l.Logf(LevelInfo, "old entry")

	*clock = now.Add(30 * time.Minute)
	l.Logf(LevelInfo, "recent entry")

	if n := len(l.Entries(time.Time{}, LevelDebug)); n != 2 {
		t.Fatalf("entries before expiry = %d, want 2", n)
	}

	// Past the window: the first entry expires. The next append (or read)
	// prunes it from memory and from the file.
	*clock = now.Add(61 * time.Minute)
	l.Logf(LevelInfo, "new entry")

	got := l.Entries(time.Time{}, LevelDebug)

	if len(got) != 2 || got[0].Message != "recent entry" || got[1].Message != "new entry" {
		t.Fatalf("entries after expiry = %+v, want [recent entry, new entry]", got)
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), "old entry") {
		t.Fatal("the expired entry is still in the history file after pruning")
	}

	if !strings.Contains(string(data), "recent entry") || !strings.Contains(string(data), "new entry") {
		t.Fatalf("the retained entries are missing from the rewritten file: %q", data)
	}
}

func TestPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "umbralink.log")
	// Relative to the real clock: the initial Open inside openTest prunes
	// with the real now (before the test clock is installed) and rewrites the
	// file, so a fixed past date would expire (24h retention) and vanish
	// before the second instance loads it. Truncated to milliseconds: the
	// history file persists unix ms, so the reloaded timestamp is compared
	// at that precision.
	now := time.Now().Add(-time.Hour).Truncate(time.Millisecond)

	l := openTest(t, Options{Path: path, Level: LevelDebug, Enabled: true}, fixedClock(t, now))

	l.Logf(LevelDebug, "one")
	l.Logf(LevelError, "two")

	// A second instance (the next app start) loads the history back.
	l2 := openTest(t, Options{Path: path, Level: LevelDebug, Enabled: true}, fixedClock(t, now))

	got := l2.Entries(time.Time{}, LevelDebug)

	if len(got) != 2 {
		t.Fatalf("reloaded entries = %d, want 2", len(got))
	}

	if got[0].Message != "one" || got[0].Level != LevelDebug {
		t.Fatalf("first reloaded entry = %+v, want one/debug", got[0])
	}

	if got[1].Message != "two" || got[1].Level != LevelError {
		t.Fatalf("second reloaded entry = %+v, want two/error", got[1])
	}

	if !got[0].Time.Equal(now) {
		t.Fatalf("reloaded timestamp = %v, want %v", got[0].Time, now)
	}
}

func TestCorruptHistoryLineIsSkipped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "umbralink.log")

	recent := time.Now().Add(-time.Minute).UnixMilli()
	older := time.Now().Add(-2 * time.Minute).UnixMilli()

	content := fmt.Sprintf("{\"t\":%d,\"l\":\"info\",\"m\":\"good\"}\nnot json at all\n{\"t\":%d,\"l\":\"warn\",\"m\":\"also good\"}\n", older, recent)

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	l := openTest(t, Options{Path: path, Level: LevelDebug, Enabled: true}, fixedClock(t, time.Now()))

	got := l.Entries(time.Time{}, LevelDebug)

	if len(got) != 2 || got[0].Message != "good" || got[1].Message != "also good" {
		t.Fatalf("entries from a partially corrupt file = %+v, want the two good lines", got)
	}
}

func TestCapacityKeepsTheNewest(t *testing.T) {
	l := openTest(t, Options{Capacity: 3, Level: LevelDebug, Enabled: true}, fixedClock(t, time.Now()))

	for i := 0; i < 10; i++ {
		l.Logf(LevelInfo, "entry %d", i)
	}

	got := l.Entries(time.Time{}, LevelDebug)

	if len(got) != 3 {
		t.Fatalf("entries = %d, want the 3-entry capacity", len(got))
	}

	if got[0].Message != "entry 7" || got[2].Message != "entry 9" {
		t.Fatalf("retained entries = %+v, want the newest three", got)
	}
}

func TestEntriesSinceFiltersByTime(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	clock := fixedClock(t, now)

	l := openTest(t, Options{Level: LevelDebug, Enabled: true}, clock)

	l.Logf(LevelInfo, "early")
	*clock = now.Add(2 * time.Hour)
	l.Logf(LevelInfo, "late")

	got := l.Entries(now.Add(time.Hour), LevelDebug)

	if len(got) != 1 || got[0].Message != "late" {
		t.Fatalf("Entries(since) = %+v, want only the late entry", got)
	}
}

func TestSinkSplitsLinesClassifiesAndEchoes(t *testing.T) {
	l := openTest(t, Options{Level: LevelDebug, Enabled: true}, fixedClock(t, time.Now()))

	var echo bytes.Buffer

	sink := l.Sink(LevelAuto, &echo)

	// A split line: the first Write ends mid-line, the rest arrives next.
	if _, err := sink.Write([]byte("connected to relay\nTLS handshake ")); err != nil {
		t.Fatal(err)
	}

	if _, err := sink.Write([]byte("failed\n")); err != nil {
		t.Fatal(err)
	}

	got := l.Entries(time.Time{}, LevelDebug)

	if len(got) != 2 {
		t.Fatalf("entries = %d, want 2 (a partial line must not be recorded early)", len(got))
	}

	if got[0].Level != LevelInfo || got[0].Message != "connected to relay" {
		t.Fatalf("first entry = %+v, want info/connected to relay", got[0])
	}

	if got[1].Level != LevelError || got[1].Message != "TLS handshake failed" {
		t.Fatalf("second entry = %+v, want error/TLS handshake failed", got[1])
	}

	out := echo.String()

	if !strings.Contains(out, "INFO") || !strings.Contains(out, "ERROR") {
		t.Fatalf("echo = %q, want timestamped level lines", out)
	}

	if !strings.Contains(out, "TLS handshake failed") {
		t.Fatalf("echo = %q, want the line text", out)
	}
}

func TestClearEmptiesMemoryAndFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "umbralink.log")

	l := openTest(t, Options{Path: path, Level: LevelDebug, Enabled: true}, fixedClock(t, time.Now()))

	l.Logf(LevelInfo, "gone")

	if err := l.Clear(); err != nil {
		t.Fatal(err)
	}

	if n := l.Count(); n != 0 {
		t.Fatalf("Count after Clear = %d, want 0", n)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the history file still exists after Clear (err=%v)", err)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]Level{
		"connected to relay":                      LevelInfo,
		"WARNING: no config file path set":        LevelWarn,
		"reconnect attempt 2 failed":              LevelError,
		"server rejected the client":              LevelError,
		"debug: probe cycle":                      LevelDebug,
		"topology updated: 3 peers":               LevelInfo,
		"incoming tcp from a: connection refused": LevelError,
	}

	for msg, want := range cases {
		if got := Classify(msg); got != want {
			t.Errorf("Classify(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestCapMessageBoundsOneEntry(t *testing.T) {
	l := openTest(t, Options{Level: LevelDebug, Enabled: true}, fixedClock(t, time.Now()))

	l.Logf(LevelInfo, "%s", strings.Repeat("x", maxMessageRunes+500))

	got := l.Entries(time.Time{}, LevelDebug)

	if len(got) != 1 {
		t.Fatalf("entries = %d, want 1", len(got))
	}

	if n := len([]rune(got[0].Message)); n > maxMessageRunes+3 {
		t.Fatalf("message length = %d runes, want it capped near %d", n, maxMessageRunes)
	}
}
