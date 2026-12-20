// internal/world/clierror_track.go
//
// Follows a delivered message to the end of its turn and, when the CLI
// answered with an error on its terminal only (clierror.go), tells the sender:
// the message is failed with the reason, the conversation gets a cli_error
// entry, and the session carries lastError until the agent answers again.
//
// No new loop: it runs on the sent tick (sent.go). A pane is captured only
// for a message that started, while its session is idle and the agent wrote
// no answer, and at most cliErrMaxChecks times for it.
package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	cliErrFile = "clierrors.json"
	// cliErrWindow is how long after it was sent a message may still be checked.
	cliErrWindow = 30 * time.Minute
	// cliErrSettle lets the CLI print its failure before the pane is read.
	cliErrSettle    = 2 * time.Second
	cliErrMaxChecks = 4
	cliErrKeep      = 72 * time.Hour
	cliErrMax       = 200
	cliPaneLines    = 120
)

var cliErrMu sync.Mutex

// cliErrRecord is one failure, kept so the conversation can show it: the
// transcript of agy and codex never holds it.
type cliErrRecord struct {
	Key       string    `json:"key"`
	SessionID string    `json:"sessionId"`
	MessageID string    `json:"messageId,omitempty"`
	Error     CLIError  `json:"error"`
	At        time.Time `json:"at"`
}

func (s *Service) cliErrPath() string { return filepath.Join(s.Store.dir, cliErrFile) }

func (s *Service) loadCLIErrors() []cliErrRecord {
	var out []cliErrRecord
	if b, err := os.ReadFile(s.cliErrPath()); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// recordCLIError keeps a failure once: by its Error ID when the CLI gave one,
// else by its kind and text.
func (s *Service) recordCLIError(sid, messageID string, ce CLIError, now time.Time) bool {
	key := ce.ErrorID
	if key == "" {
		h := sha256.Sum256([]byte(ce.Kind + "|" + ce.Detail))
		key = hex.EncodeToString(h[:8])
	}
	key = sid + "|" + key
	cliErrMu.Lock()
	defer cliErrMu.Unlock()
	list := s.loadCLIErrors()
	for _, r := range list {
		if r.Key == key {
			return false
		}
	}
	at := now
	ce.At = &at
	list = append(list, cliErrRecord{Key: key, SessionID: sid, MessageID: messageID, Error: ce, At: now})
	kept := list[:0]
	for _, r := range list {
		if now.Sub(r.At) <= cliErrKeep {
			kept = append(kept, r)
		}
	}
	if len(kept) > cliErrMax {
		kept = kept[len(kept)-cliErrMax:]
	}
	if err := os.MkdirAll(s.Store.dir, 0o700); err != nil {
		return false
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return false
	}
	tmp := s.cliErrPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) != nil || os.Rename(tmp, s.cliErrPath()) != nil {
		return false
	}
	return true
}

func (s *Service) cliErrorRecords(sid string) []cliErrRecord {
	cliErrMu.Lock()
	all := s.loadCLIErrors()
	cliErrMu.Unlock()
	var out []cliErrRecord
	for _, r := range all {
		if r.SessionID == sid {
			out = append(out, r)
		}
	}
	return out
}

func runtimeCLI(runtime string) string {
	switch runtime {
	case "agyCli":
		return "agy"
	case "codexCli":
		return "codex"
	}
	return "claude"
}

// answeredSince: the transcript has an assistant turn after t.
func answeredSince(path, runtime string, t time.Time) bool {
	for _, m := range transcriptMessages(path, runtime, 12) {
		if m.Role == "assistant" && m.At.After(t) {
			return true
		}
	}
	return false
}

// paneOf is the tmux pane that shows a session, when the service types into one.
func (c *Collector) paneOf(ss *Session) string {
	if ss.managedTmux != "" {
		return tmuxPane(ss.managedTmux)
	}
	if ss.DispatchVia != "" {
		if w, ok := c.lookupWorkspace(ss.DispatchVia); ok {
			return tmuxPane(w.session)
		}
	}
	return ""
}

// defaultCLIPane reads the recent screen of a session's pane, with its
// scrollback and wrapped lines joined.
func (s *Service) defaultCLIPane(ctx context.Context, sid string) (string, bool) {
	d, err := s.Collector.Detail(ctx, sid)
	if err != nil {
		return "", false
	}
	pane := s.Collector.paneOf(&d.Session)
	if pane == "" {
		return "", false
	}
	out, err := s.Collector.tmux(ctx, "capture-pane", "-p", "-J", "-S", "-"+strconv.Itoa(cliPaneLines), "-t", pane)
	return out, err == nil
}

// checkCLIErrors looks at each message that started and got no answer.
func (s *Service) checkCLIErrors(ctx context.Context, now time.Time) {
	sentMu.Lock()
	list := s.loadSent()
	sentMu.Unlock()
	var due []sentRecord
	for _, r := range list {
		if r.Status == SentStarted && r.TypedAt != nil && !r.ErrDone && now.Sub(r.StatusAt) >= cliErrSettle && now.Sub(r.SentAt) < cliErrWindow {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return
	}
	sort.SliceStable(due, func(a, b int) bool { return due[a].SentAt.Before(due[b].SentAt) })
	pane := s.cliPane
	if pane == nil {
		pane = s.defaultCLIPane
	}
	for _, r := range due {
		d, err := s.Collector.Detail(ctx, r.SessionID)
		if err != nil || d.Session.sourcePath == "" {
			continue
		}
		if d.Session.Status != StatusIdle {
			continue // still working, or asking something: not the end of the turn
		}
		path, runtime := d.Session.sourcePath, d.Session.RuntimeType
		if answeredSince(path, runtime, *r.TypedAt) {
			s.updateSent(r.ID, func(x *sentRecord) bool { x.ErrDone = true; return true })
			continue
		}
		var ce *CLIError
		if screen, ok := pane(ctx, r.SessionID); ok {
			ce = classifyCLIErrorAt(runtimeCLI(runtime), paneAfterMessage(screen, r.Text), now)
		}
		s.updateSent(r.ID, func(x *sentRecord) bool {
			x.ErrChecks++
			if ce != nil {
				x.Status, x.StatusAt, x.Error, x.CLIError, x.ErrDone = SentFailed, now, ce.Message, ce, true
			} else if x.ErrChecks >= cliErrMaxChecks {
				x.ErrDone = true
			}
			return true
		})
		if ce != nil {
			s.recordCLIError(r.SessionID, r.ID, *ce, now)
		}
	}
}

// cliErrorEntries are a session's recorded failures as conversation turns.
func (s *Service) withCLIErrors(sid string, msgs []Message, limit int) []Message {
	recs := s.cliErrorRecords(sid)
	if len(recs) == 0 {
		return msgs
	}
	for _, r := range recs {
		if len(msgs) >= limit && len(msgs) > 0 && r.At.Before(msgs[0].At) {
			continue
		}
		e := r.Error
		msgs = append(msgs, Message{Role: "assistant", At: r.At, Text: e.Message, Type: "cli_error", Kind: e.Kind, CLI: e.CLI, ResetsAt: e.ResetsAt, ErrorID: e.ErrorID})
	}
	sort.SliceStable(msgs, func(a, b int) bool { return msgs[a].At.Before(msgs[b].At) })
	if len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	return msgs
}

// applyLastErrors sets lastError on sessions whose latest failure has not
// been followed by an answer, and whose reset time has not passed.
func (s *Service) applyLastErrors(sessions []Session, now time.Time) []Session {
	cliErrMu.Lock()
	all := s.loadCLIErrors()
	cliErrMu.Unlock()
	if len(all) == 0 {
		return sessions
	}
	latest := map[string]cliErrRecord{}
	for _, r := range all {
		if cur, ok := latest[r.SessionID]; !ok || r.At.After(cur.At) {
			latest[r.SessionID] = r
		}
	}
	for i := range sessions {
		r, ok := latest[sessions[i].SessionID]
		if !ok || now.Sub(r.At) > cliErrKeep {
			continue
		}
		if r.Error.ResetsAt != nil && r.Error.ResetsAt.Before(now) {
			continue
		}
		if p := sessions[i].sourcePath; p != "" && answeredSince(p, sessions[i].RuntimeType, r.At) {
			continue
		}
		e := r.Error
		sessions[i].LastError = &e
	}
	return sessions
}
