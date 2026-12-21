//go:build !nogui

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/logbook"
)

// testLogEntry is one entry to seed a test logbook with.
type testLogEntry struct {
	age   time.Duration
	level string
	msg   string
}

// newTestLogbook builds a logbook backed by a temp file pre-filled with the
// given entries (their timestamps are relative to now), so a test can seed
// history from "before this session" without sleeping.
func newTestLogbook(t *testing.T, entries ...testLogEntry) *logbook.Logbook {
	t.Helper()

	path := filepath.Join(t.TempDir(), "umbralink.log")

	var b strings.Builder

	for _, e := range entries {
		fmt.Fprintf(&b, "{\"t\":%d,\"l\":%q,\"m\":%q}\n",
			time.Now().Add(-e.age).UnixMilli(), e.level, e.msg)
	}

	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	return logbook.Open(logbook.Options{
		Path:      path,
		Level:     logbook.LevelDebug,
		Enabled:   true,
		Retention: 24 * time.Hour,
	})
}

// attachLogbook wires a logbook into the test app and re-renders the tab.
func attachLogbook(t *testing.T, a *App, lb *logbook.Logbook) {
	t.Helper()

	a.logbook = lb
	a.logEnabled = lb.Enabled()
	a.logMinLevel = logbook.LevelInfo
	a.refreshLog()
}

// logBodyText collects the rendered text of every entry in the log body.
func logBodyText(a *App) string {
	var b strings.Builder

	var walk func(fyne.CanvasObject)

	walk = func(o fyne.CanvasObject) {
		switch v := o.(type) {
		case *widget.RichText:
			for _, seg := range v.Segments {
				b.WriteString(seg.Textual())
			}

			b.WriteString("\n")
		case *fyne.Container:
			for _, ch := range v.Objects {
				walk(ch)
			}
		}
	}

	for _, o := range a.logBody.Objects {
		walk(o)
	}

	return b.String()
}

// selectLogTab makes the Log tab the visible one and lays it out.
func selectLogTab(a *App) {
	a.appTabs.SelectTabIndex(a.logTabIndex)
	_ = a.win.Canvas().Capture()
}

// TestLogTabDefaultsToThisSession is a regression test for the default view:
// the Log tab shows the live log of the current app session, not a day of
// history the user did not ask for (wider spans are one selection away).
func TestLogTabDefaultsToThisSession(t *testing.T) {
	a := newMinSizeApp(t)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Hour, level: "info", msg: "entry from an earlier session"},
		testLogEntry{age: time.Second, level: "info", msg: "entry from this session"},
	))

	// The app "started" ten minutes ago, so the hour-old entry is history.
	a.sessionStart = time.Now().Add(-10 * time.Minute)

	a.refreshLog()

	text := logBodyText(a)

	if !strings.Contains(text, "entry from this session") {
		t.Fatalf("the live entry is missing from the default view:\n%s", text)
	}

	if strings.Contains(text, "entry from an earlier session") {
		t.Fatalf("the default view shows pre-session history:\n%s", text)
	}

	if a.logSpan != 0 {
		t.Fatalf("default span = %d, want 0 (this session)", a.logSpan)
	}
}

// TestLogTabSpanSelectsHistory proves the wider time spans reach the retained
// history, so a user can look back (e.g. a day) when analyzing a problem.
func TestLogTabSpanSelectsHistory(t *testing.T) {
	a := newMinSizeApp(t)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: 2 * time.Hour, level: "info", msg: "two hours ago"},
		testLogEntry{age: 5 * time.Minute, level: "info", msg: "five minutes ago"},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	if strings.Contains(logBodyText(a), "two hours ago") {
		t.Fatal("the session view shows an entry from before the session")
	}

	// "Show: 6 hours"
	a.logSpanSel.SetSelected(logSpans[3].label)
	a.logSpan = a.selectedLogSpan()
	a.refreshLog()

	text := logBodyText(a)

	if !strings.Contains(text, "two hours ago") || !strings.Contains(text, "five minutes ago") {
		t.Fatalf("the 6-hour view is missing retained history:\n%s", text)
	}
}

// TestLogTabLevelFilterHidesLowerLevels proves the level selection filters the
// view (and is the same threshold the logbook records with).
func TestLogTabLevelFilterHidesLowerLevels(t *testing.T) {
	a := newMinSizeApp(t)

	lb := newTestLogbook(t,
		testLogEntry{age: time.Second, level: "debug", msg: "debug detail"},
		testLogEntry{age: time.Second, level: "info", msg: "info detail"},
		testLogEntry{age: time.Second, level: "warn", msg: "warn detail"},
		testLogEntry{age: time.Second, level: "error", msg: "error detail"},
	)

	attachLogbook(t, a, lb)

	a.sessionStart = time.Now().Add(-time.Minute)
	a.logMinLevel = logbook.LevelInfo
	a.refreshLog()

	text := logBodyText(a)

	if strings.Contains(text, "debug detail") {
		t.Fatal("the Info view shows a debug entry")
	}

	for _, want := range []string{"info detail", "warn detail", "error detail"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the Info view is missing %q:\n%s", want, text)
		}
	}

	// Errors only.
	a.logLevelSel.SetSelected(logLevels[3].label)
	a.logMinLevel = a.selectedLogLevel()
	a.refreshLog()

	text = logBodyText(a)

	if !strings.Contains(text, "error detail") {
		t.Fatalf("the Errors view is missing the error entry:\n%s", text)
	}

	for _, unwanted := range []string{"info detail", "warn detail", "debug detail"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("the Errors view still shows %q:\n%s", unwanted, text)
		}
	}
}

// TestLogTabFitsPhoneAndWraps is a regression test for the Log tab on a phone:
// the entries are long, unbroken-ish log lines, so the view must wrap them and
// the tab's minimum width must stay inside the narrowest common phone (320
// logical px) instead of pinning the whole window wide.
func TestLogTabFitsPhoneAndWraps(t *testing.T) {
	a := newMinSizeApp(t)

	long := strings.Repeat("handshake failed for peer a-very-long-peer-name ", 6)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Second, level: "error", msg: long},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	a.win.Resize(fyne.NewSize(360, 832))

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	selectLogTab(a)

	if w := a.logTab.MinSize().Width; w > 320 {
		t.Errorf("log tab MinSize width = %v, want <= 320 (fits a phone)", w)
	}

	// The wrapped message really is multi-line: its height exceeds one line
	// of text.
	row := a.logBody.Objects[0]
	rt := findRichText(row)

	if rt == nil {
		t.Fatal("no rich text in the rendered log entry")
	}

	if rt.Size().Height <= themeTextHeight() {
		t.Errorf("entry height = %v, want more than one line (the long message must wrap)", rt.Size().Height)
	}
}

// findRichText returns the first RichText under obj (the entry row is a border
// container with a level bar and the text).
func findRichText(obj fyne.CanvasObject) *widget.RichText {
	switch v := obj.(type) {
	case *widget.RichText:
		return v
	case *fyne.Container:
		for _, ch := range v.Objects {
			if rt := findRichText(ch); rt != nil {
				return rt
			}
		}
	}

	return nil
}

// themeTextHeight is one line of body text at the current theme size.
func themeTextHeight() float32 {
	return widget.NewLabel("Ag").MinSize().Height
}

// TestLogEntriesAreSpaced is a regression test for the log body rendering as
// one continuous block of text: consecutive entries must be separated by a
// deliberate gap.
func TestLogEntriesAreSpaced(t *testing.T) {
	a := newMinSizeApp(t)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Second, level: "info", msg: "first line"},
		testLogEntry{age: time.Second, level: "info", msg: "second line"},
		testLogEntry{age: time.Second, level: "info", msg: "third line"},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	selectLogTab(a)

	if len(a.logBody.Objects) != 3 {
		t.Fatalf("rendered entries = %d, want 3", len(a.logBody.Objects))
	}

	for i := 1; i < len(a.logBody.Objects); i++ {
		prev := a.logBody.Objects[i-1]
		cur := a.logBody.Objects[i]

		gap := cur.Position().Y - (prev.Position().Y + prev.Size().Height)

		if gap < logEntrySpacing-0.5 {
			t.Errorf("gap between entry %d and %d = %v, want >= %v (entries must not run together)",
				i-1, i, gap, float32(logEntrySpacing))
		}
	}
}

// TestLogTabDisabledShowsNotice proves turning logging off is visible: the
// notice explains it, the empty state says how to turn it back on, and the
// existing entries are still readable.
func TestLogTabDisabledShowsNotice(t *testing.T) {
	a := newMinSizeApp(t)

	lb := newTestLogbook(t,
		testLogEntry{age: time.Second, level: "info", msg: "recorded before disabling"},
	)

	attachLogbook(t, a, lb)

	a.sessionStart = time.Now().Add(-time.Minute)

	// The checkbox starts unchecked in a bare test app (no logbook was wired
	// when the UI was built), so enable it first to exercise the transition.
	a.logEnableCheck.SetChecked(true)

	if !lb.Enabled() {
		t.Fatal("checking the record box did not enable the logbook")
	}

	a.logEnableCheck.SetChecked(false)

	if lb.Enabled() {
		t.Fatal("unchecking the record box did not disable the logbook")
	}

	a.refreshLog()

	if !a.logNoticeBox.Visible() {
		t.Fatal("no notice is shown while logging is off")
	}

	if !strings.Contains(a.logNotice.Text, "Logging is off") {
		t.Fatalf("notice = %q, want it to say logging is off", a.logNotice.Text)
	}

	if !strings.Contains(logBodyText(a), "recorded before disabling") {
		t.Fatal("existing entries disappeared when logging was turned off")
	}

	if a.logEnabled {
		t.Fatal("a.logEnabled still true after disabling")
	}
}

// TestLogFollowStopsWhenScrolledUp proves the auto-scroll respects the user:
// following is on by default, and scrolling up turns it off so new entries do
// not yank the view away.
func TestLogFollowStopsWhenScrolledUp(t *testing.T) {
	a := newMinSizeApp(t)

	entries := make([]testLogEntry, 0, 40)

	for i := 0; i < 40; i++ {
		entries = append(entries, testLogEntry{age: time.Second, level: "info", msg: fmt.Sprintf("line %d", i)})
	}

	attachLogbook(t, a, newTestLogbook(t, entries...))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	if !a.logFollow {
		t.Fatal("following must be on by default (the live log auto-scrolls)")
	}

	selectLogTab(a)

	// The user scrolls up: the view is no longer at the bottom.
	a.logScroll.OnScrolled(fyne.NewPos(0, 0))

	if a.logFollow {
		t.Fatal("scrolling up did not stop the auto-follow")
	}
}

// TestLogTabCompactControlsStackAboveTheLog is a regression test for the phone
// layout: switching to the compact layout re-creates the filter controls as a
// stacked column. Fyne only re-lays out a widget when its size changes, so
// without an explicit re-layout the new controls stayed at y=0 — drawn on top
// of each other and over the log entries.
func TestLogTabCompactControlsStackAboveTheLog(t *testing.T) {
	a := newMinSizeApp(t)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Second, level: "info", msg: "an entry"},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	selectLogTab(a)

	a.win.Resize(fyne.NewSize(360, 832))

	if !a.compact {
		t.Fatal("window did not switch to the compact layout at phone width")
	}

	selectLogTab(a)

	// The holder must actually be laid out at its (now taller) minimum; the
	// broken layout left it at the wide single-row height.
	if got, want := a.logControlsHolder.Size().Height, a.logControlsHolder.MinSize().Height; got < want-1 {
		t.Errorf("controls holder laid out at height %v, want %v (the controls are not positioned and overlap the log)", got, want)
	}

	// The four controls are stacked: each starts below the previous one.
	controls := []fyne.CanvasObject{a.logSpanSel, a.logLevelSel, a.logRetentionSel, a.logEnableCheck}

	for i := 1; i < len(controls); i++ {
		prev := controls[i-1]
		cur := controls[i]

		if cur.Position().Y < prev.Position().Y+prev.Size().Height-1 {
			t.Errorf("control %d at Y=%v overlaps control %d (bottom Y=%v); the compact controls must stack",
				i, cur.Position().Y, i-1, prev.Position().Y+prev.Size().Height)
		}
	}
}

// TestLogTabRemeasuresAfterResize is a regression test for a window resize
// within the same layout mode: the entries were measured at the old width, so
// their wrapped heights are wrong until the next poll re-renders them. The poll
// must notice the width change and re-measure, and no entry may be shorter than
// the height its wrapped text needs.
func TestLogTabRemeasuresAfterResize(t *testing.T) {
	a := newMinSizeApp(t)

	msg := strings.Repeat("a long log line that wraps differently at different widths ", 4)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Second, level: "info", msg: msg},
		testLogEntry{age: time.Second, level: "error", msg: msg},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	selectLogTab(a)

	a.pollLog() // settle the first real measurement at the wide width

	wideMeasured := a.logMeasuredWidth

	if wideMeasured <= 100 {
		t.Fatalf("measured width = %v, want the laid-out view width", wideMeasured)
	}

	// Shrink within the same (wide) mode: 760px is still above narrowWidth.
	a.win.Resize(fyne.NewSize(760, 800))

	if a.compact {
		t.Fatal("760px must stay in the regular layout")
	}

	selectLogTab(a)

	a.pollLog() // the ticker would do this within a second

	if a.logMeasuredWidth >= wideMeasured {
		t.Errorf("measured width = %v after shrinking from %v, want a narrower re-measure", a.logMeasuredWidth, wideMeasured)
	}

	if want := a.logScroll.Size().Width - 2*scrollContentInset; a.logMeasuredWidth != want {
		t.Errorf("measured width = %v, want the view width %v", a.logMeasuredWidth, want)
	}

	for i, obj := range a.logBody.Objects {
		if obj.Size().Height < obj.MinSize().Height-1 {
			t.Errorf("entry %d laid out at height %v, want its wrapped height %v (clipped text)",
				i, obj.Size().Height, obj.MinSize().Height)
		}
	}
}

// TestLogTabCopiesTheVisibleEntries proves the Copy action hands the shown
// entries (timestamped, one per line) to the clipboard.
func TestLogTabCopiesTheVisibleEntries(t *testing.T) {
	a := newMinSizeApp(t)

	attachLogbook(t, a, newTestLogbook(t,
		testLogEntry{age: time.Second, level: "warn", msg: "slow link detected"},
	))

	a.sessionStart = time.Now().Add(-time.Minute)
	a.refreshLog()

	a.copyLog()

	// The test window's Clipboard() hands out a fresh clipboard per call, so
	// read the app-wide one the copy actually wrote to.
	got := a.fyneApp.Clipboard().Content()

	if !strings.Contains(got, "WARN") || !strings.Contains(got, "slow link detected") {
		t.Fatalf("clipboard = %q, want the timestamped entry", got)
	}
}
