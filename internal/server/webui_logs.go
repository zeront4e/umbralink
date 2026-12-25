package server

import (
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// webuiLogCapacity is how many recent log lines the in-memory ring retains
// for the web UI (GET /api/logs).
const webuiLogCapacity = 1000

// webuiLogMaxLineBytes caps one retained log line. Pre-authentication errors
// can embed attacker-controlled text (for example an oversized HTTP method);
// without a per-line cap a single request could retain a megabyte in the ring.
const webuiLogMaxLineBytes = 2048

// logRing keeps the most recent log lines in a fixed-size ring so the web UI
// can show recent server output regardless of where the process's output
// ends up (journal, file, terminal, ...). It is an io.Writer: lines are
// split on newlines, and a trailing fragment without a newline is carried
// over to the next Write.
type logRing struct {
	mu    sync.Mutex
	lines []string // fixed-size ring
	pos   int      // index the next line overwrites
	total int64    // total lines observed (the ring holds the most recent)
	tail  string   // in-progress line awaiting its newline
}

func newLogRing(n int) *logRing {
	if n <= 0 {
		n = webuiLogCapacity
	}

	return &logRing{lines: make([]string, n)}
}

// Write implements io.Writer.
func (r *logRing) Write(p []byte) (int, error) {
	r.mu.Lock()

	defer r.mu.Unlock()

	data := r.tail + string(p)

	for {
		idx := strings.IndexByte(data, '\n')

		if idx < 0 {
			if len(data) > webuiLogMaxLineBytes {
				data = data[:webuiLogMaxLineBytes]
			}

			r.tail = data

			return len(p), nil
		}

		line := data[:idx]

		if len(line) > webuiLogMaxLineBytes {
			line = line[:webuiLogMaxLineBytes]
		}

		if line != "" {
			r.lines[r.pos] = line
			r.pos = (r.pos + 1) % len(r.lines)
			r.total++
		}

		data = data[idx+1:]
	}
}

// Lines returns up to the last max lines in oldest-first order. max <= 0
// returns every retained line (at most len(r.lines)).
func (r *logRing) Lines(max int) []string {
	r.mu.Lock()

	defer r.mu.Unlock()

	n := len(r.lines)

	if max <= 0 || max > n {
		max = n
	}

	if int64(max) > r.total {
		max = int(r.total)
	}

	out := make([]string, max)

	for i := 0; i < max; i++ {
		idx := (r.pos - max + i) % n

		if idx < 0 {
			idx += n
		}

		out[i] = r.lines[idx]
	}

	return out
}

// Total is the total number of lines observed since the ring was created.
func (r *logRing) Total() int64 {
	r.mu.Lock()

	defer r.mu.Unlock()

	return r.total
}

// handleWebUILogs serves the recent server log lines kept in memory:
//
//	{"lines": ["...", ...], "total": N, "capacity": M}
//
// GET only. The optional ?lines=N query parameter (default 200, non-positive
// values fall back to the default) caps how many of the most recent lines
// are returned (maximum webuiLogCapacity).
func (s *Server) handleWebUILogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.logBuf == nil {
		writeWebuiJSON(w, map[string]any{"lines": []string{}, "total": 0, "capacity": webuiLogCapacity})
		return
	}

	max := 200

	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			max = n
		}
	}

	// A non-positive value is not a request for "the whole ring" - it falls
	// back to the documented default so a typo cannot dump the ring.
	if max <= 0 {
		max = 200
	}

	if max > webuiLogCapacity {
		max = webuiLogCapacity
	}

	writeWebuiJSON(w, map[string]any{
		"lines":    s.logBuf.Lines(max),
		"total":    s.logBuf.Total(),
		"capacity": webuiLogCapacity,
	})
}

// logWriter adapts a *log.Logger to io.Writer (it exposes Print, not
// Write): each write is emitted as one log line. Per the Options.Logger
// contract the destination logger is plain (no prefix, no flags), so the
// already-formatted line passes through unchanged.
type logWriter struct{ lg *log.Logger }

func (w logWriter) Write(p []byte) (int, error) {
	w.lg.Print(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// wrapLogWithRing builds s.log so every line is written to dest (stderr by
// default) AND the in-memory ring, so the web UI can show recent lines
// regardless of where the process output ends up.
func (s *Server) wrapLogWithRing(dest io.Writer, prefix string, flags int) {
	s.logBuf = newLogRing(webuiLogCapacity)
	s.log = log.New(io.MultiWriter(dest, s.logBuf), prefix, flags)
}
