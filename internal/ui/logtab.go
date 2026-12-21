//go:build !nogui

package ui

import (
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/logbook"
)

// The Log tab renders at most this many entries at once. The logbook keeps far
// more (bounded by its capacity and retention), but a view of every retained
// line would be thousands of widgets; the notice above the list says how many
// of how many are shown, and narrowing the time span reaches the older ones.
const maxLogRendered = 500

// logEntrySpacing is the vertical gap between log entries. Without it the
// wrapped messages run together into one unreadable block of text.
const logEntrySpacing = 10

// logRefreshInterval is how often the Log tab polls the logbook while it is
// visible. The logbook's version counter makes an unchanged log free to check.
const logRefreshInterval = time.Second

// logSpans are the selectable time spans of the Log tab, in menu order. age 0
// means "since this app session started" (the default: the live log); a
// negative age means "everything the logbook still retains".
var logSpans = []struct {
	label string
	age   time.Duration
}{
	{"Show: Live", 0},
	{"Show: 15 min", 15 * time.Minute},
	{"Show: 1 hour", time.Hour},
	{"Show: 6 hours", 6 * time.Hour},
	{"Show: 24 hours", 24 * time.Hour},
	{"Show: All kept", -1},
}

// logLevels are the selectable minimum levels (recording and display).
var logLevels = []struct {
	label string
	level logbook.Level
}{
	{"Level: Debug", logbook.LevelDebug},
	{"Level: Info", logbook.LevelInfo},
	{"Level: Warn", logbook.LevelWarn},
	{"Level: Error", logbook.LevelError},
}

// logRetentions are the selectable retention windows.
var logRetentions = []struct {
	label string
	d     time.Duration
}{
	{"Keep: 6 hours", 6 * time.Hour},
	{"Keep: 1 day", 24 * time.Hour},
	{"Keep: 3 days", 72 * time.Hour},
	{"Keep: 7 days", 7 * 24 * time.Hour},
}

// buildLogTab builds the Log tab: a fixed header with the time-span, level and
// retention controls plus the record on/off switch, and a scrolling list of
// the matching entries. The newest entries are at the bottom and the view
// follows them (auto-scroll) until the user scrolls up.
//
// Like every tab, the body scrolls and the text wraps, so the tab's minimum
// size stays small enough for a phone; the entries are laid out with a
// deliberate gap between them instead of one continuous block of text.
func (a *App) buildLogTab() {
	a.logFollow = true

	if a.logbook != nil {
		a.logEnabled = a.logbook.Enabled()
		a.logMinLevel = a.logbook.MinLevel()

		if r := a.logbook.Retention(); r > 0 {
			a.logRetention = r
		}
	}

	if a.logRetention <= 0 {
		a.logRetention = time.Duration(client.DefaultLogRetentionHours) * time.Hour
	}

	title := widget.NewLabelWithStyle("Log", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})

	a.logCopyBtn = widget.NewButtonWithIcon("Copy", laCopyIcon(), a.copyLog)
	a.logClearBtn = widget.NewButtonWithIcon("Clear", laTrashIcon(), a.confirmClearLog)

	a.logTitleRow = container.NewBorder(nil, nil, title,
		container.NewHBox(a.logCopyBtn, a.logClearBtn))

	a.logControlsHolder = container.NewVBox(a.buildLogControls())

	a.logNotice = wrappingLabel("")
	a.logNotice.Importance = widget.WarningImportance
	a.logNoticeBox = container.NewPadded(a.logNotice)
	a.logNoticeBox.Hide()

	a.logBody = container.New(&logBodyLayout{gap: logEntrySpacing})
	a.logScroll = container.NewVScroll(container.New(&hInsetLayout{inset: scrollContentInset}, a.logBody))
	a.logScroll.OnScrolled = a.onLogScrolled

	body := container.NewBorder(a.logNoticeBox, nil, nil, nil, shadowlessScroll(a.logScroll))

	header := container.NewVBox(
		container.NewPadded(a.logTitleRow),
		container.NewPadded(a.logControlsHolder),
		widget.NewSeparator(),
	)

	a.logTab = container.NewBorder(header, nil, nil, nil, body)

	a.refreshLog()
}

// buildLogControls builds the filter row (wide: one line; compact: stacked).
// The selects carry their role in the selected text, so no separate caption
// rows are needed and the header stays short on a phone. UI thread.
func (a *App) buildLogControls() fyne.CanvasObject {
	// The callbacks are attached AFTER the initial value is applied:
	// SetSelected/SetChecked fire OnChanged, so attaching them first would
	// write the settings (and re-render the log) just for building the UI.
	a.logSpanSel = widget.NewSelect(logSpanLabels(), nil)
	// A Select's minimum width follows its PLACEHOLDER, not the selected
	// text, so the default "Choose one…" would clip the selected label to an
	// ellipsis. The longest option is the placeholder, so the control is wide
	// enough for whatever is selected.
	a.logSpanSel.PlaceHolder = longestLabel(logSpanLabels())
	a.logSpanSel.SetSelected(logSpans[a.clampedLogSpan()].label)
	a.logSpanSel.OnChanged = func(string) {
		a.logSpan = a.selectedLogSpan()
		a.logFollow = true
		a.refreshLog()
	}

	a.logLevelSel = widget.NewSelect(logLevelLabels(), nil)
	a.logLevelSel.PlaceHolder = longestLabel(logLevelLabels())
	a.logLevelSel.SetSelected(logLevelLabel(a.logMinLevel))
	a.logLevelSel.OnChanged = func(string) {
		a.logMinLevel = a.selectedLogLevel()

		if a.logbook != nil {
			a.logbook.SetLevel(a.logMinLevel)
		}

		a.saveSettings()
		a.refreshLog()
	}

	a.logRetentionSel = widget.NewSelect(logRetentionLabels(), nil)
	a.logRetentionSel.PlaceHolder = longestLabel(logRetentionLabels())
	a.logRetentionSel.SetSelected(logRetentionLabel(a.logRetention))
	a.logRetentionSel.OnChanged = func(string) {
		a.logRetention = a.selectedLogRetention()

		if a.logbook != nil {
			a.logbook.SetRetention(a.logRetention)
		}

		a.saveSettings()
		a.refreshLog()
	}

	a.logEnableCheck = widget.NewCheck("Record log entries", nil)
	a.logEnableCheck.SetChecked(a.logEnabled)
	a.logEnableCheck.OnChanged = func(b bool) {
		a.logEnabled = b

		if a.logbook != nil {
			a.logbook.SetEnabled(b)
		}

		a.saveSettings()
		a.refreshLog()
	}

	if a.compact {
		return container.NewVBox(a.logSpanSel, a.logLevelSel, a.logRetentionSel, a.logEnableCheck)
	}

	return container.NewHBox(a.logSpanSel, a.logLevelSel, a.logRetentionSel, a.logEnableCheck)
}

// refreshLogControls re-builds the filter row for the current layout (the
// compact layout stacks it) and re-applies the action-button texts. UI thread.
func (a *App) refreshLogControls() {
	if a.logControlsHolder == nil {
		return
	}

	a.logControlsHolder.Objects = []fyne.CanvasObject{a.buildLogControls()}
	a.logControlsHolder.Refresh()

	if a.logCopyBtn != nil {
		a.logCopyBtn.SetText(a.rowButtonText("Copy"))
	}

	if a.logClearBtn != nil {
		a.logClearBtn.SetText(a.rowButtonText("Clear"))
	}

	// The controls' minimum size changed (wide one-row vs. compact stacked) and
	// so did the action buttons' (text vs. icon-only). Fyne only re-lays out a
	// widget when its size changes, so without these nudges the new controls
	// stay unpositioned (overlapping each other and the log) and the buttons
	// keep their stale width.
	nudge(a.logTitleRow)
	a.relayoutLogTab()
}

// nudge forces a container to run its layout again: Fyne's Resize is a no-op
// when the size is unchanged, so it is resized a pixel larger and back.
func nudge(o fyne.CanvasObject) {
	if o == nil {
		return
	}

	sz := o.Size()

	if sz.Width <= 0 || sz.Height <= 0 {
		return
	}

	o.Resize(fyne.NewSize(sz.Width+1, sz.Height))
	o.Resize(sz)
}

// refreshLog re-renders the visible entries from the logbook. UI thread.
func (a *App) refreshLog() {
	if a.logTab == nil || a.logBody == nil {
		return
	}

	entries, total := a.logEntriesForView()

	objs := make([]fyne.CanvasObject, 0, len(entries))

	for _, e := range entries {
		objs = append(objs, logEntryRow(e))
	}

	if len(objs) == 0 {
		objs = append(objs, a.logEmptyState())
	}

	a.logBody.Objects = objs
	a.logBody.Refresh()

	// Lay the entries out at the view's real width BEFORE the scroll reads the
	// content height. A wrapped entry's height depends on the width, and the
	// scroll sizes its content from the minimum height measured before the
	// content is laid out at the new width — without this second pass every
	// entry is clipped to its first line and the log runs together.
	w := a.logBody.Size().Width

	if a.logScroll != nil {
		if avail := a.logScroll.Size().Width - 2*scrollContentInset; avail > 0 {
			w = avail
		}
	}

	if w > 0 {
		a.logBody.Resize(fyne.NewSize(w, a.logBody.MinSize().Height))
	}

	a.logMeasuredWidth = w

	if a.logScroll != nil {
		a.logScroll.Refresh()
	}

	a.logShown, a.logTotal = len(entries), total

	if a.updateLogNotice() {
		// The notice appearing/disappearing changes the space the body gets;
		// Fyne only re-lays out on a size change, so nudge the tab.
		a.relayoutLogTab()
	}

	if a.logFollow && a.logScroll != nil {
		a.logScroll.ScrollToBottom()
	}

	if a.logbook != nil {
		a.logVersion = a.logbook.Version()
	}
}

// logEntriesForView returns the entries matching the selected time span and
// level, capped to the most recent maxLogRendered, plus the uncapped count.
func (a *App) logEntriesForView() (shown []logbook.Entry, total int) {
	if a.logbook == nil {
		return nil, 0
	}

	all := a.logbook.Entries(a.logSince(), a.logMinLevel)
	total = len(all)

	if total > maxLogRendered {
		all = all[total-maxLogRendered:]
	}

	return all, total
}

// logSince is the start of the selected time span (zero = all retained).
func (a *App) logSince() time.Time {
	opt := logSpans[a.clampedLogSpan()]

	switch {
	case opt.age < 0:
		return time.Time{}
	case opt.age == 0:
		if a.sessionStart.IsZero() {
			return time.Time{}
		}

		return a.sessionStart
	default:
		return time.Now().Add(-opt.age)
	}
}

// updateLogNotice shows the one fixed notice above the list: logging off, a
// broken history file, or a truncated view. It reports whether the notice
// visibility changed (the caller then re-lays out the tab). UI thread.
func (a *App) updateLogNotice() bool {
	if a.logNotice == nil || a.logNoticeBox == nil {
		return false
	}

	text := ""

	switch {
	case a.logbook == nil:
		text = ""
	case !a.loggingEnabled():
		text = "Logging is off — new entries are not recorded. Existing entries stay available below."
	case a.logbook.Err() != nil:
		text = "The log file could not be written (" + a.logbook.Err().Error() + "); entries are kept in memory for this session only."
	case a.logTotal > maxLogRendered:
		text = fmt.Sprintf("Showing the most recent %d of %d entries — narrow the time span to see the older ones.",
			a.logShown, a.logTotal)
	}

	if text == "" {
		if !a.logNoticeShown {
			return false
		}

		a.logNoticeBox.Hide()
		a.logNoticeShown = false

		return true
	}

	a.logNotice.SetText(text)

	if !a.logNoticeShown {
		a.logNoticeBox.Show()
		a.logNoticeShown = true

		return true
	}

	return false
}

// relayoutLogTab forces the log tab's border layout to run again. Fyne only
// re-lays out a widget when its size changes, so a notice that appears, or a
// wrapping label that just received its width, needs an explicit nudge. Two
// passes settle a wrapping label whose height depends on the width it gets.
func (a *App) relayoutLogTab() {
	if a.logTab == nil {
		return
	}

	sz := a.logTab.Size()

	if sz.Width <= 0 || sz.Height <= 0 {
		return
	}

	for i := 0; i < 2; i++ {
		nudge(a.logTab)
	}
}

// loggingEnabled is whether new entries are being recorded (the logbook is the
// source of truth when wired; the field covers a bare test app).
func (a *App) loggingEnabled() bool {
	if a.logbook != nil {
		return a.logbook.Enabled()
	}

	return a.logEnabled
}

// logEmptyState is the placeholder shown when no entry matches the view.
func (a *App) logEmptyState() fyne.CanvasObject {
	text := "No log entries in this time span yet."

	switch {
	case a.logbook == nil:
		text = "Logging is not available."
	case !a.loggingEnabled():
		text = "Logging is off. Turn on “Record log entries” to capture what happens next."
	}

	l := wrappingLabel(text)
	l.Importance = widget.LowImportance

	return l
}

// onLogScrolled tracks whether the view is pinned to the newest entry: while it
// is, new entries keep scrolling into view; once the user scrolls up it stays
// put (and scrolling back to the bottom resumes following). UI thread.
func (a *App) onLogScrolled(pos fyne.Position) {
	if a.logScroll == nil {
		return
	}

	max := a.logScroll.Content.MinSize().Height - a.logScroll.Size().Height

	a.logFollow = max <= 1 || pos.Y >= max-4
}

// pollLog refreshes the visible Log tab when the logbook changed and keeps a
// followed view pinned to the newest entry (the scroll's content height is
// only known after the layout pass that follows a refresh, so the follow is
// re-applied on the next poll). UI thread.
func (a *App) pollLog() {
	if a.logbook == nil || !a.logTabVisible() {
		return
	}

	if a.logbook.Version() != a.logVersion || a.logWidthStale() {
		a.refreshLog()
		return
	}

	if a.logFollow && a.logScroll != nil {
		a.logScroll.ScrollToBottom()
	}
}

// logWidthStale reports whether the entries were last measured at a different
// width than the view has now (a window resize within the same layout mode).
// The log is then re-rendered so the wrapped heights match the new width.
func (a *App) logWidthStale() bool {
	if a.logScroll == nil || a.logBody == nil {
		return false
	}

	want := a.logScroll.Size().Width - 2*scrollContentInset
	got := a.logMeasuredWidth

	return want > 1 && (got-want > 1 || want-got > 1)
}

// logTabVisible reports whether the Log tab is the selected one (only then is
// it laid out, so only then does polling/auto-scrolling make sense).
func (a *App) logTabVisible() bool {
	if a.appTabs == nil || a.logTabIndex < 0 || a.logTabIndex >= len(a.tabItems) {
		return false
	}

	return a.appTabs.Selected() == a.tabItems[a.logTabIndex]
}

// logRefreshLoop polls the logbook while the app runs. Started by Run only (a
// bare test app has no logbook to poll).
func (a *App) logRefreshLoop() {
	t := time.NewTicker(logRefreshInterval)
	defer t.Stop()

	for {
		select {
		case <-a.done:
			return
		case <-t.C:
			fyne.Do(a.pollLog)
		}
	}
}

// logEntryRow renders one entry: a level-colored bar, the time, the level and
// the message. Everything is monospace (JetBrains Mono, bundled with the
// theme), wraps at word boundaries, and reports a tiny minimum width, so a
// phone keeps the text inside the screen.
func logEntryRow(e logbook.Entry) fyne.CanvasObject {
	timeSeg := &widget.TextSegment{
		Text: formatLogTime(e.Time) + " ",
		Style: widget.RichTextStyle{
			Inline:    true,
			ColorName: theme.ColorNameDisabled,
			TextStyle: fyne.TextStyle{Monospace: true},
		},
	}

	levelSeg := &widget.TextSegment{
		Text: strings.ToUpper(e.Level.String()) + " ",
		Style: widget.RichTextStyle{
			Inline:    true,
			ColorName: logLevelColor(e.Level),
			TextStyle: fyne.TextStyle{Monospace: true, Bold: true},
		},
	}

	msgSeg := &widget.TextSegment{
		Text: e.Message,
		Style: widget.RichTextStyle{
			Inline:    true,
			ColorName: theme.ColorNameForeground,
			TextStyle: fyne.TextStyle{Monospace: true},
		},
	}

	rt := widget.NewRichText(timeSeg, levelSeg, msgSeg)
	rt.Wrapping = fyne.TextWrapWord

	bar := canvas.NewRectangle(theme.Color(logLevelColor(e.Level)))
	bar.SetMinSize(fyne.NewSize(3, 1))

	return container.NewBorder(nil, nil, bar, nil, rt)
}

// logBodyLayout stacks the log entries at the body's full width, measuring
// each entry AFTER giving it that width. A wrapped entry's height depends on
// the width, and the stock VBox layout asks for a child's height before
// resizing it — so with Fyne's VBox the first line of every entry is clipped
// and the log reads as one broken block. This layout resizes the child to the
// final width first, then uses the resulting minimum height.
type logBodyLayout struct {
	gap float32
}

func (l *logBodyLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	y := float32(0)
	first := true

	for _, o := range objects {
		if !o.Visible() {
			continue
		}

		if !first {
			y += l.gap
		}

		// Measure at the final width first, then place at that height.
		o.Resize(fyne.NewSize(size.Width, o.MinSize().Height))

		h := o.MinSize().Height

		o.Move(fyne.NewPos(0, y))
		o.Resize(fyne.NewSize(size.Width, h))

		y += h
		first = false
	}
}

func (l *logBodyLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	w, h := float32(0), float32(0)
	n := 0

	for _, o := range objects {
		if !o.Visible() {
			continue
		}

		ms := o.MinSize()
		w = fyne.Max(w, ms.Width)
		h += ms.Height
		n++
	}

	if n > 1 {
		h += l.gap * float32(n-1)
	}

	return fyne.NewSize(w, h)
}

// formatLogTime renders an entry's timestamp. Entries from today show only the
// time (the common case in the live log); older ones carry the date so a
// multi-day view is unambiguous.
func formatLogTime(t time.Time) string {
	if t.IsZero() {
		return "--:--:--"
	}

	now := time.Now()

	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04:05")
	}

	return t.Format("Jan _2 15:04:05")
}

// logLevelColor is the theme color a level renders in.
func logLevelColor(l logbook.Level) fyne.ThemeColorName {
	switch l {
	case logbook.LevelDebug:
		return theme.ColorNameDisabled
	case logbook.LevelWarn:
		return theme.ColorNameWarning
	case logbook.LevelError:
		return theme.ColorNameError
	case logbook.LevelInfo:
		return theme.ColorNamePrimary
	default:
		return theme.ColorNameDisabled
	}
}

// copyLog copies the currently shown entries (as plain timestamped lines) to
// the clipboard, so a user can paste a problem report somewhere. UI thread.
func (a *App) copyLog() {
	entries, _ := a.logEntriesForView()

	if len(entries) == 0 {
		a.setBars("Nothing to copy — no log entries in this view")
		return
	}

	var b strings.Builder

	for _, e := range entries {
		fmt.Fprintf(&b, "%s %-5s %s\n",
			e.Time.Format("2006-01-02 15:04:05"),
			strings.ToUpper(e.Level.String()),
			e.Message)
	}

	a.fyneApp.Clipboard().SetContent(b.String())
	a.setBars(fmt.Sprintf("Copied %d log entries to the clipboard", len(entries)))
}

// confirmClearLog deletes the whole log after an explicit confirmation. UI
// thread.
func (a *App) confirmClearLog() {
	if a.logbook == nil {
		return
	}

	dialog.NewConfirm("Clear log",
		"Delete every recorded log entry (in this session and on disk)?\n\nThis cannot be undone.",
		func(ok bool) {
			if !ok {
				return
			}

			if err := a.logbook.Clear(); err != nil {
				a.setBars("Could not clear the log: " + err.Error())
				return
			}

			a.logger.Printf("log cleared by the user")
			a.refreshLog()
			a.setBars("Log cleared")
		}, a.win).Show()
}

// clampedLogSpan keeps the selected span index inside logSpans (a zero value
// or a corrupt preference cannot index out of range).
func (a *App) clampedLogSpan() int {
	if a.logSpan < 0 || a.logSpan >= len(logSpans) {
		return 0
	}

	return a.logSpan
}

// selectedLogSpan maps the current select text back to a span index.
func (a *App) selectedLogSpan() int {
	if a.logSpanSel == nil {
		return 0
	}

	for i, opt := range logSpans {
		if opt.label == a.logSpanSel.Selected {
			return i
		}
	}

	return a.clampedLogSpan()
}

// selectedLogLevel maps the current select text back to a level.
func (a *App) selectedLogLevel() logbook.Level {
	if a.logLevelSel == nil {
		return logbook.LevelInfo
	}

	for _, opt := range logLevels {
		if opt.label == a.logLevelSel.Selected {
			return opt.level
		}
	}

	return logbook.LevelInfo
}

// selectedLogRetention maps the current select text back to a retention
// window.
func (a *App) selectedLogRetention() time.Duration {
	if a.logRetentionSel == nil {
		return 24 * time.Hour
	}

	for _, opt := range logRetentions {
		if opt.label == a.logRetentionSel.Selected {
			return opt.d
		}
	}

	return 24 * time.Hour
}

// longestLabel returns the widest label of a select's options, so the select
// reserves enough room for any selection (Fyne sizes a Select from its
// placeholder, not from the selected text).
func longestLabel(labels []string) string {
	longest := ""

	for _, l := range labels {
		if len([]rune(l)) > len([]rune(longest)) {
			longest = l
		}
	}

	return longest
}

func logSpanLabels() []string {
	out := make([]string, len(logSpans))

	for i, opt := range logSpans {
		out[i] = opt.label
	}

	return out
}

func logLevelLabels() []string {
	out := make([]string, len(logLevels))

	for i, opt := range logLevels {
		out[i] = opt.label
	}

	return out
}

func logRetentionLabels() []string {
	out := make([]string, len(logRetentions))

	for i, opt := range logRetentions {
		out[i] = opt.label
	}

	return out
}

// logLevelLabel is the menu label of a level (the default when it has none).
func logLevelLabel(l logbook.Level) string {
	for _, opt := range logLevels {
		if opt.level == l {
			return opt.label
		}
	}

	return logLevels[1].label
}

// logRetentionLabel is the menu label of a retention window. A value set
// outside the menu (a hand-edited settings.json) snaps to the closest option
// so the select always shows something, instead of staying blank.
func logRetentionLabel(d time.Duration) string {
	for _, opt := range logRetentions {
		if opt.d == d {
			return opt.label
		}
	}

	best := logRetentions[0]
	bestDiff := best.d - d

	if bestDiff < 0 {
		bestDiff = -bestDiff
	}

	for _, opt := range logRetentions[1:] {
		diff := opt.d - d

		if diff < 0 {
			diff = -diff
		}

		if diff < bestDiff {
			best, bestDiff = opt, diff
		}
	}

	return best.label
}
