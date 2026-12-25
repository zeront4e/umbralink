package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// accessLogCapacity is the in-memory number of most-recent entries.
	accessLogCapacity = 2000
	// accessLogMaxBytes bounds each JSON-lines file. One rotated generation
	// is kept beside it, so disk use is at most roughly twice this value.
	accessLogMaxBytes = 2 << 20
	// DefaultAccessLogLimit is the default number returned to the UI.
	DefaultAccessLogLimit = 100
	// MaxAccessLogLimit is the largest page the UI can request.
	MaxAccessLogLimit = 500
)

// AccessEntry is one logged HTTP request. It never contains request bodies,
// response bodies or authorization credentials.
type AccessEntry struct {
	Time       time.Time `json:"time"`
	Endpoint   string    `json:"endpoint"`
	Status     int       `json:"status"`
	DurationMS int64     `json:"durationMs"`
	Remote     string    `json:"remote,omitempty"`
	TokenID    string    `json:"tokenId,omitempty"`
}

// AccessLog is a bounded, rotated JSON-lines log with an in-memory tail.
type AccessLog struct {
	mu      sync.Mutex
	path    string
	entries []AccessEntry // oldest first
	file    *os.File
	size    int64
	err     error
	closed  bool
}

// OpenAccessLog opens path (empty means memory only), loading its recent
// entries. A missing file is fine. An unreadable file is reported but does
// not prevent the API from operating.
func OpenAccessLog(path string) *AccessLog {
	l := &AccessLog{path: path}

	l.load()

	return l
}

func (l *AccessLog) load() {
	if l.path == "" {
		return
	}

	entries := make([]AccessEntry, 0, accessLogCapacity)

	for _, p := range []string{l.path + ".1", l.path} {
		f, err := os.Open(p)

		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			l.err = err

			continue
		}

		sc := bufio.NewScanner(f)

		sc.Buffer(make([]byte, 0, 64*1024), 256*1024)

		for sc.Scan() {
			var e AccessEntry

			if json.Unmarshal(sc.Bytes(), &e) == nil && !e.Time.IsZero() {
				entries = append(entries, e)
			}
		}

		if err := sc.Err(); err != nil && l.err == nil {
			l.err = err
		}

		_ = f.Close()
	}

	if len(entries) > accessLogCapacity {
		entries = entries[len(entries)-accessLogCapacity:]
	}

	l.entries = entries

	if st, err := os.Stat(l.path); err == nil {
		l.size = st.Size()
	}
}

// Append records one request in memory and, best effort, on disk.
func (l *AccessLog) Append(e AccessEntry) {
	e.Time = e.Time.UTC()

	line, err := json.Marshal(e)

	if err != nil {
		return
	}

	line = append(line, '\n')

	l.mu.Lock()

	defer l.mu.Unlock()

	l.entries = append(l.entries, e)

	if len(l.entries) > accessLogCapacity {
		l.entries = append([]AccessEntry(nil), l.entries[len(l.entries)-accessLogCapacity:]...)
	}

	if l.path == "" || l.closed {
		return
	}

	if l.file == nil {
		if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
			l.err = err

			return
		}

		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)

		if err != nil {
			l.err = err

			return
		}

		_ = f.Chmod(0o600)

		l.file = f

		if st, err := f.Stat(); err == nil {
			l.size = st.Size()
		}
	}

	if l.size+int64(len(line)) > accessLogMaxBytes {
		if err := l.rotateLocked(); err != nil {
			l.err = err

			return
		}
	}

	if _, err := l.file.Write(line); err != nil {
		l.err = err

		return
	}

	l.size += int64(len(line))

	l.err = nil
}

func (l *AccessLog) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Sync()

		_ = l.file.Close()

		l.file = nil
	}

	_ = os.Remove(l.path + ".1")

	if err := os.Rename(l.path, l.path+".1"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	_ = f.Chmod(0o600)

	l.file = f

	l.size = 0

	return nil
}

// Query returns matching entries newest first. An empty tokenID returns all
// entries.
func (l *AccessLog) Query(tokenID string, limit int) []AccessEntry {
	if limit <= 0 {
		limit = DefaultAccessLogLimit
	}

	if limit > MaxAccessLogLimit {
		limit = MaxAccessLogLimit
	}

	l.mu.Lock()

	defer l.mu.Unlock()

	out := make([]AccessEntry, 0, limit)

	for i := len(l.entries) - 1; i >= 0 && len(out) < limit; i-- {
		if tokenID != "" && l.entries[i].TokenID != tokenID {
			continue
		}

		out = append(out, l.entries[i])
	}

	return out
}

// LastUsed returns the most recent attributed request time per token id.
func (l *AccessLog) LastUsed() map[string]time.Time {
	l.mu.Lock()

	defer l.mu.Unlock()

	out := make(map[string]time.Time)

	for i := len(l.entries) - 1; i >= 0; i-- {
		e := l.entries[i]

		if e.TokenID != "" {
			if _, ok := out[e.TokenID]; !ok {
				out[e.TokenID] = e.Time
			}
		}
	}

	return out
}

// Err returns the last file error, if any.
func (l *AccessLog) Err() error {
	l.mu.Lock()

	defer l.mu.Unlock()

	return l.err
}

// Close flushes and closes the underlying file.
func (l *AccessLog) Close() {
	l.mu.Lock()

	defer l.mu.Unlock()

	l.closed = true

	if l.file != nil {
		_ = l.file.Sync()

		_ = l.file.Close()

		l.file = nil
	}
}

// sanitizeLogValue caps attacker-influenced text and replaces control
// characters so it cannot forge line-based log entries.
func sanitizeLogValue(s string, maxBytes int) string {
	if maxBytes > 0 && len(s) > maxBytes {
		s = s[:maxBytes]
	}

	needs := false

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			needs = true

			break
		}
	}

	if !needs {
		return s
	}

	out := make([]byte, len(s))

	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			out[i] = '?'
		} else {
			out[i] = s[i]
		}
	}

	return string(out)
}

func remoteHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)

	if err == nil {
		return host
	}

	return remoteAddr
}
