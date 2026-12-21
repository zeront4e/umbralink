// Package logbook keeps a bounded, time-limited record of what the client did
// and is currently doing: an in-memory ring plus an on-disk history (one JSON
// object per line) that is pruned after a retention window, with a minimum
// level filter.
//
// It is deliberately Fyne-free (and dependency-free) so the GUI's Log tab, the
// transport core's *log.Logger output, and the headless builds all compile it.
// The disk file is plain text so a user can hand it to support or grep it when
// analyzing a problem.
package logbook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Level is the severity of a log entry. The zero value is LevelDebug, so an
// unset preference means "record everything".
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// LevelAuto asks Sink to derive each line's level from its text (see
// Classify) instead of stamping one fixed level. It is never stored.
const LevelAuto Level = -1

// String renders the level as the lowercase word written to the log file.
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// ParseLevel converts a stored/preference level name to a Level. An empty or
// unknown value resolves to LevelInfo (the default).
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning", "warnings":
		return LevelWarn
	case "error", "errors":
		return LevelError
	default:
		return LevelInfo
	}
}

// Valid reports whether l is a real (storable) level.
func (l Level) Valid() bool { return l >= LevelDebug && l <= LevelError }

// Defaults for a Logbook that was not configured explicitly.
const (
	DefaultCapacity  = 5000
	DefaultRetention = 24 * time.Hour
	// maxMessageRunes bounds one entry, so a pathological line (a dumped
	// payload, a certificate chain) cannot bloat the ring or the file.
	maxMessageRunes = 8000
)

// Entry is one recorded log line.
type Entry struct {
	Time    time.Time
	Level   Level
	Message string
}

// Options configures Open.
type Options struct {
	// Path is the history file ("" = keep everything in memory only).
	Path string
	// Capacity is how many of the most recent entries are retained in memory.
	Capacity int
	// Retention is how long entries are kept on disk and in memory.
	Retention time.Duration
	// Level is the minimum level recorded (LevelDebug records everything).
	Level Level
	// Enabled is whether new entries are recorded at all.
	Enabled bool
}

// Logbook is a concurrency-safe, bounded log with an optional on-disk
// history. All methods are safe for concurrent use.
type Logbook struct {
	mu        sync.Mutex
	path      string
	entries   []Entry
	capacity  int
	retention time.Duration
	level     Level
	enabled   bool
	version   uint64
	diskLines int
	nextPrune time.Time
	lastErr   error
	closed    bool
	now       func() time.Time
}

// Open creates a logbook, loading (and pruning) any existing history at
// opts.Path. A missing or unreadable history file is not an error: the logbook
// still works in memory.
func Open(opts Options) *Logbook {
	l := &Logbook{
		path:      opts.Path,
		capacity:  opts.Capacity,
		retention: opts.Retention,
		level:     opts.Level,
		enabled:   opts.Enabled,
		now:       time.Now,
	}

	if l.capacity <= 0 {
		l.capacity = DefaultCapacity
	}

	if l.retention <= 0 {
		l.retention = DefaultRetention
	}

	if !l.level.Valid() {
		l.level = LevelInfo
	}

	l.load()
	l.pruneLocked(l.now())

	return l
}

// Path is the history file path ("" for a memory-only logbook).
func (l *Logbook) Path() string { return l.path }

// Enabled reports whether new entries are recorded.
func (l *Logbook) Enabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.enabled
}

// SetEnabled turns recording on or off. Turning it off never deletes what was
// already recorded.
func (l *Logbook) SetEnabled(v bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.enabled == v {
		return
	}

	l.enabled = v
	l.version++
}

// MinLevel is the minimum recorded level.
func (l *Logbook) MinLevel() Level {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.level
}

// SetLevel changes the minimum recorded level. Entries below it are dropped
// from then on (nothing already recorded is removed).
func (l *Logbook) SetLevel(level Level) {
	if !level.Valid() {
		level = LevelInfo
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.level == level {
		return
	}

	l.level = level
	l.version++
}

// Retention is how long entries are kept.
func (l *Logbook) Retention() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.retention
}

// SetRetention changes the retention window and immediately prunes entries
// that are now outside it.
func (l *Logbook) SetRetention(d time.Duration) {
	if d <= 0 {
		d = DefaultRetention
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.retention == d {
		return
	}

	l.retention = d
	l.version++
	l.pruneLocked(l.now())
}

// Version changes whenever the retained entries or the settings change, so a
// view can cheaply detect that it needs to re-render.
func (l *Logbook) Version() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.version
}

// Err is the last file-write error (nil when the history file is fine). The
// in-memory log keeps working regardless.
func (l *Logbook) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.lastErr
}

// Logf records one formatted entry at the given level.
func (l *Logbook) Logf(level Level, format string, args ...any) {
	l.append(level, fmt.Sprintf(format, args...))
}

// append records one line, enforcing the enabled flag, the level threshold,
// the message cap, the ring capacity and the retention window.
func (l *Logbook) append(level Level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed || !l.enabled || !level.Valid() || level < l.level {
		return
	}

	now := l.now()

	l.appendLocked(Entry{Time: now, Level: level, Message: capMessage(msg)})

	if !l.nextPrune.IsZero() && !now.Before(l.nextPrune) {
		l.pruneLocked(now)
	}
}

func (l *Logbook) appendLocked(e Entry) {
	l.entries = append(l.entries, e)

	if len(l.entries) > l.capacity {
		l.entries = append(l.entries[:0], l.entries[len(l.entries)-l.capacity:]...)
	}

	l.version++

	if l.path == "" {
		return
	}

	if err := l.appendFile(e); err != nil {
		l.lastErr = err

		return
	}

	l.diskLines++

	// Bound the file: once it holds more lines than the in-memory ring, the
	// oldest lines can no longer be part of a filtered view anyway, so
	// rewrite it from the ring.
	if l.diskLines > l.capacity {
		l.rewriteLocked()
	}
}

// Entries returns a copy of the retained entries at or after since and at or
// above min, oldest first. A zero since means "all retained".
func (l *Logbook) Entries(since time.Time, min Level) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	if !l.nextPrune.IsZero() && !now.Before(l.nextPrune) {
		l.pruneLocked(now)
	}

	out := make([]Entry, 0, len(l.entries))

	for _, e := range l.entries {
		if e.Level < min || (!since.IsZero() && e.Time.Before(since)) {
			continue
		}

		out = append(out, e)
	}

	return out
}

// Count is the number of retained entries (all levels).
func (l *Logbook) Count() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.entries)
}

// Clear deletes every retained entry, on disk and in memory.
func (l *Logbook) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.entries = nil
	l.diskLines = 0
	l.version++

	if l.path == "" {
		return nil
	}

	if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		l.lastErr = err

		return err
	}

	return nil
}

// Close stops recording and releases the history file. It is safe to call more
// than once.
func (l *Logbook) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.closed = true
}

// Sink returns an io.Writer that records every line it receives and, when echo
// is non-nil, also writes a timestamped "2006-01-02 15:04:05 LEVEL message"
// line there (the console destination). level may be LevelAuto to classify
// each line (see Classify); a fixed level stamps every line with it.
//
// It is meant for a *log.Logger built with no prefix and no flags, so the line
// arrives without a duplicated timestamp.
func (l *Logbook) Sink(level Level, echo io.Writer) io.Writer {
	return &sink{lb: l, level: level, echo: echo}
}

// Classify guesses a level from a plain log line. The transport core logs
// everything through one Printf-style logger, so the severity is derived from
// the text; the GUI's own Log tab can then filter on it.
func Classify(msg string) Level {
	m := strings.ToLower(msg)

	switch {
	case strings.Contains(m, "panic"), strings.Contains(m, "fatal"),
		strings.Contains(m, "error"), strings.Contains(m, "failed"),
		strings.Contains(m, "failure"), strings.Contains(m, "refused"),
		strings.Contains(m, "rejected"), strings.Contains(m, "denied"):
		return LevelError
	case strings.Contains(m, "warning"), strings.Contains(m, "warn"),
		strings.Contains(m, "retry"), strings.Contains(m, "retrying"):
		return LevelWarn
	case strings.Contains(m, "debug"):
		return LevelDebug
	}

	return LevelInfo
}

// sink is the io.Writer returned by Sink: it splits the byte stream into lines
// (a trailing fragment without a newline is carried over) and records each
// one. The partial-line buffer is bounded so a writer that never emits a
// newline cannot grow memory without bound.
type sink struct {
	mu           sync.Mutex
	lb           *Logbook
	level        Level
	echo         io.Writer
	tail         []byte
	tailOverflow bool
}

// maxSinkLineBytes bounds a line's raw UTF-8 bytes before capping: enough for
// maxMessageRunes 4-byte runes plus a little slack.
const maxSinkLineBytes = maxMessageRunes*4 + 16

func (s *sink) emit(line []byte) {
	line = bytes.TrimRight(line, "\r")

	if len(bytes.TrimSpace(line)) == 0 {
		return
	}

	msg := capMessage(string(line))
	level := s.level

	if level == LevelAuto {
		level = Classify(msg)
	}

	s.lb.append(level, msg)

	if s.echo != nil {
		_, _ = fmt.Fprintf(s.echo, "%s %-5s %s\n",
			s.lb.now().Format("2006-01-02 15:04:05"), strings.ToUpper(level.String()), msg)
	}
}

func (s *sink) Write(p []byte) (int, error) {
	written := len(p)

	s.mu.Lock()
	defer s.mu.Unlock()

	for len(p) > 0 {
		nl := bytes.IndexByte(p, '\n')

		var chunk []byte

		if nl < 0 {
			chunk = p
			p = nil
		} else {
			chunk = p[:nl]
			p = p[nl+1:]
		}

		if !s.tailOverflow {
			if len(s.tail)+len(chunk) > maxSinkLineBytes {
				room := maxSinkLineBytes - len(s.tail)

				if room > 0 {
					s.tail = append(s.tail, chunk[:room]...)
				}

				s.tailOverflow = true
			} else {
				s.tail = append(s.tail, chunk...)
			}
		}

		if nl >= 0 {
			line := append([]byte(nil), s.tail...)
			overflow := s.tailOverflow
			s.tail = s.tail[:0]
			s.tailOverflow = false

			if overflow && len(line) == maxSinkLineBytes {
				// Line was truncated; emit it (the cap marker is applied by
				// capMessage based on rune count, so mark it explicitly).
				line = append(line, []byte(" …")...)
			}

			s.emit(line)
		}
	}

	return written, nil
}

// diskEntry is one line of the history file. The level is a word (not a
// number) and the time is Unix milliseconds, so the file stays readable and
// compact.
type diskEntry struct {
	T int64  `json:"t"`
	L string `json:"l"`
	M string `json:"m"`
}

// maxHistoryBytes bounds how much of the history file is read at startup. The
// file is normally tiny (bounded by the ring capacity and rewritten as entries
// expire), but a foreign or corrupted file must not stall the app's start: only
// the newest tail is loaded in that case.
const maxHistoryBytes = 16 << 20

// load reads the history file into the ring. Malformed lines are skipped (a
// crash mid-write must not lose the rest of the history).
func (l *Logbook) load() {
	if l.path == "" {
		return
	}

	f, err := os.Open(l.path)

	if errors.Is(err, os.ErrNotExist) {
		return
	}

	if err != nil {
		l.lastErr = err

		return
	}

	defer f.Close()

	skipFirst := false

	if info, err := f.Stat(); err == nil && info.Size() > maxHistoryBytes {
		if _, err := f.Seek(info.Size()-maxHistoryBytes, io.SeekStart); err != nil {
			l.lastErr = err

			return
		}

		// The seek lands mid-line: the first partial line is not valid JSON
		// and is skipped by the decoder below anyway, but skipping it here
		// keeps the intent explicit.
		skipFirst = true
	}

	var loaded []Entry

	r := bufio.NewReaderSize(f, 64*1024)

	for {
		line, err := readBoundedLine(r, 1<<20)

		if line != nil || err == nil {
			if skipFirst {
				skipFirst = false
			} else if line != nil {
				var d diskEntry

				if json.Unmarshal(line, &d) == nil {
					msg := capMessage(d.M)

					if strings.TrimSpace(msg) != "" {
						loaded = append(loaded, Entry{
							Time:    time.UnixMilli(d.T),
							Level:   ParseLevel(d.L),
							Message: msg,
						})
					}
				}
			}
		}

		if err != nil {
			if !errors.Is(err, io.EOF) {
				l.lastErr = err
			}

			break
		}
	}

	if len(loaded) > l.capacity {
		loaded = loaded[len(loaded)-l.capacity:]
	}

	l.entries = loaded
	l.diskLines = len(loaded)
}

// appendFile appends one entry to the history file. The file is opened per
// write (log volume is low), so a prune rewrite never leaves a stale handle.
func (l *Logbook) appendFile(e Entry) error {
	data, err := json.Marshal(diskEntry{
		T: e.Time.UnixMilli(),
		L: e.Level.String(),
		M: e.Message,
	})

	if err != nil {
		return err
	}

	if dir := filepath.Dir(l.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	if st, err := os.Lstat(l.path); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return errors.New("log history path is a symlink")
	}

	f, err := openAppendNoFollow(l.path)

	if err != nil {
		return err
	}

	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()

		return err
	}

	return f.Close()
}

// pruneLocked drops entries older than the retention window and rewrites the
// history file when anything was dropped. It also schedules the next check.
func (l *Logbook) pruneLocked(now time.Time) {
	l.nextPrune = now.Add(l.retention)

	if len(l.entries) == 0 {
		return
	}

	cutoff := now.Add(-l.retention)
	keep := l.entries[:0]

	for _, e := range l.entries {
		if e.Time.Before(cutoff) {
			continue
		}

		keep = append(keep, e)
	}

	if len(keep) == len(l.entries) {
		// Nothing expired yet: the next check is when the oldest entry will
		// cross the window.
		oldest := l.entries[0].Time

		if due := oldest.Add(l.retention); due.After(now) {
			l.nextPrune = due
		}

		return
	}

	l.entries = keep
	l.version++
	l.rewriteLocked()
}

// rewriteLocked replaces the history file with the retained entries.
func (l *Logbook) rewriteLocked() {
	if l.path == "" {
		l.diskLines = 0

		return
	}

	dir := filepath.Dir(l.path)

	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			l.lastErr = err

			return
		}
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(l.path)+".tmp-*")

	if err != nil {
		l.lastErr = err

		return
	}

	tmpName := tmp.Name()

	defer os.Remove(tmpName) // no-op after a successful rename

	w := bufio.NewWriter(tmp)

	for _, e := range l.entries {
		data, err := json.Marshal(diskEntry{
			T: e.Time.UnixMilli(),
			L: e.Level.String(),
			M: e.Message,
		})

		if err != nil {
			continue
		}

		if _, err := w.Write(append(data, '\n')); err != nil {
			_ = tmp.Close()

			l.lastErr = err

			return
		}
	}

	if err := w.Flush(); err != nil {
		_ = tmp.Close()

		l.lastErr = err

		return
	}

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()

		l.lastErr = err

		return
	}

	if err := tmp.Close(); err != nil {
		l.lastErr = err

		return
	}

	if err := os.Rename(tmpName, l.path); err != nil {
		l.lastErr = err

		return
	}

	l.lastErr = nil
	l.diskLines = len(l.entries)
}

// capMessage truncates a message to maxMessageRunes (keeping the text valid
// UTF-8).
func capMessage(msg string) string {
	// Fast path: a valid UTF-8 string's byte length is an upper bound on its
	// rune count.
	if len(msg) <= maxMessageRunes {
		return msg
	}

	count := 0
	cut := len(msg)

	for i := range msg {
		if count == maxMessageRunes {
			cut = i
			break
		}

		count++
	}

	if count <= maxMessageRunes && cut == len(msg) {
		return msg
	}

	return msg[:cut] + " …"
}

// readBoundedLine reads one line from r, discarding any bytes past limit so a
// single pathological line cannot exhaust memory or stop the scan. It returns
// nil with a nil error for an empty line, and the terminating io.EOF (or
// other error) when done.
func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	overflow := false

	for {
		frag, err := r.ReadSlice('\n')

		if len(frag) > 0 {
			trimmed := frag

			if trimmed[len(trimmed)-1] == '\n' {
				trimmed = trimmed[:len(trimmed)-1]
			}

			trimmed = bytes.TrimRight(trimmed, "\r")

			if !overflow {
				if len(out)+len(trimmed) > limit {
					overflow = true
					out = nil
				} else {
					out = append(out, trimmed...)
				}
			}
		}

		if err == nil {
			if overflow {
				return nil, nil
			}

			if out == nil {
				out = []byte{}
			}

			return out, nil
		}

		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}

		if errors.Is(err, io.EOF) {
			if overflow || len(out) == 0 {
				return nil, io.EOF
			}

			return out, nil
		}

		return nil, err
	}
}
