// internal/world/dispatch_log.go
//
// The dispatch log: one JSON line per dispatch that agcmd typed into a
// workspace, {"t": unix nanoseconds, "w": workspace name}. agcmd dispatch runs in
// a tmux pane and never calls this service, so the log is how the service
// learns that the PM relayed a task to a worker (origin_counts.go counts it).
//
// It never holds message text. agcmd appends to it; the service reads it
// incrementally from a byte offset that is saved with the counts.
package world

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	dispatchLogFile = "dispatch-log.jsonl"
	// dispatchMinNanos separates the nanosecond format from the old seconds
	// format: a line with t below it (seconds) is ignored.
	dispatchMinNanos = int64(1_000_000_000_000)
	// dispatchLogMax is the size past which AppendDispatchLog keeps only the
	// last dispatchLogKeep lines.
	dispatchLogMax  = 1 << 20
	dispatchLogKeep = 500
)

// dispatchLine is one line of the log.
type dispatchLine struct {
	T int64  `json:"t"`
	W string `json:"w"`
}

// DispatchLogPath is the dispatch log in a state dir. agcmd and the service
// both use it.
func DispatchLogPath(stateDir string) string {
	return filepath.Join(stateDir, dispatchLogFile)
}

// AppendDispatchLog records one successful dispatch to workspace. It is one
// write to a file opened for append, so concurrent agcmd runs do not interleave
// lines. Past dispatchLogMax the log first keeps only its last lines.
func AppendDispatchLog(path, workspace string, now time.Time) error {
	if workspace == "" {
		return fmt.Errorf("dispatch log: empty workspace name")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("dispatch log dir: %w", err)
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > dispatchLogMax {
		if err := keepLastDispatchLines(path, dispatchLogKeep); err != nil {
			return err
		}
	}
	line, err := json.Marshal(dispatchLine{T: now.UnixNano(), W: workspace})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open dispatch log: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write dispatch log: %w", err)
	}
	return f.Close()
}

// keepLastDispatchLines rewrites the log with only its last n lines.
func keepLastDispatchLines(path string, n int) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read dispatch log: %w", err)
	}
	lines := bytes.Split(bytes.TrimRight(b, "\n"), []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := append(bytes.Join(lines, []byte("\n")), '\n')
	return writeAtomicFile(path, out)
}

// readDispatchLog returns the complete lines after offset and the offset just
// past the last complete line it read. An unterminated last line is left for a
// later read. A corrupt line is skipped. If the file is shorter than offset it
// was truncated, so reading starts again from 0.
func readDispatchLog(path string, offset int64) ([]dispatchLine, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, offset
	}
	if fi.Size() < offset {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, offset
	}
	end := bytes.LastIndexByte(b, '\n')
	if end < 0 {
		return nil, offset
	}
	var out []dispatchLine
	sc := bufio.NewScanner(bytes.NewReader(b[:end+1]))
	sc.Buffer(make([]byte, 0, 4096), dispatchLogMax)
	for sc.Scan() {
		var l dispatchLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.W == "" {
			continue
		}
		out = append(out, l)
	}
	return out, offset + int64(end+1)
}

// StartDispatchCount reads the dispatch log every few seconds while the service
// is up, the same way the usage ledger runs (http.go Mount). It stops with ctx.
func (s *Service) StartDispatchCount(ctx context.Context) {
	if s.Collector == nil {
		return
	}
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.Collector.countDispatchLog(ctx)
			}
		}
	}()
}

// countDispatchLog counts the new dispatch lines as pm for the live session of
// each workspace. A line is counted only when its time is after the mark (the
// newest counted time), and the mark then moves to the newest time seen, so a
// truncated or re-read log cannot count a line twice. A line whose workspace
// has no live session is skipped, but it still moves the mark, so it is never
// retried. Seconds-format lines are ignored. It runs outside the Collector
// lock: it reads a file, then takes one snapshot.
func (c *Collector) countDispatchLog(ctx context.Context) {
	oc := c.originCounter()
	if oc == nil {
		return
	}
	offset, mark := oc.dispatchMark()
	lines, next := readDispatchLog(DispatchLogPath(c.StateDir), offset)
	if len(lines) == 0 {
		oc.setDispatchMark(next, mark)
		return
	}
	var fresh []dispatchLine
	for _, l := range lines {
		if l.T < dispatchMinNanos || l.T <= mark {
			continue
		}
		fresh = append(fresh, l)
		mark = l.T
	}
	oc.setDispatchMark(next, mark)
	if len(fresh) == 0 {
		return
	}
	bySession := map[string]string{}
	for _, ss := range c.Snapshot(ctx).Sessions {
		if ss.Live && ss.DispatchVia != "" {
			if _, ok := bySession[ss.DispatchVia]; !ok {
				bySession[ss.DispatchVia] = ss.SessionID
			}
		}
	}
	counted := false
	for _, l := range fresh {
		if sid, ok := bySession[l.W]; ok {
			oc.Add(sid, originPM)
			counted = true
		}
	}
	if counted {
		c.invalidate()
	}
}
