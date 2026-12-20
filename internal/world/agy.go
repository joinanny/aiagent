// internal/world/agy.go
//
// Antigravity (agy) runs in an agcmd tmux window and writes its conversation
// logs to ~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl,
// indexed per workspace in ~/.gemini/antigravity-cli/history.jsonl.
package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var agyConvIDRE = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// paneScreen reads what an agent's window shows; key is a tmuxKey.
func (c *Collector) paneScreen(ctx context.Context, key string) string {
	session, window, ok := strings.Cut(key, ":")
	if !ok {
		window = "agent"
	}
	screen, _ := c.tmux(ctx, "capture-pane", "-p", "-t", "="+session+":="+window)
	return screen
}

func (c *Collector) agySessions(ctx context.Context, tm tmuxState) []Session {
	var out []Session
	home := c.serviceHome()
	for _, w := range c.Workspaces {
		if w.provider != "gemini" || tm.agentCmd[w.session] != "agy" {
			continue
		}
		s := Session{
			SessionID: "agy-" + w.name, RuntimeType: "agyCli", ProviderID: "google",
			DisplayName: "Antigravity", Cwd: w.dir, RepoID: repoID(w.dir),
			Status: StatusIdle, ActivityType: ActivityIdle, Live: true, LiveEvidence: "process",
			Pid: tm.agentPid[w.session], Kind: "interactive", Usage: Usage{Source: "notCounted"},
		}
		if path, started, last, model := agyTranscript(home, w.dir); path != "" {
			s.sourcePath = path
			s.Model = model
			if !started.IsZero() {
				t := started
				s.StartedAt = &t
			}
			if !last.IsZero() {
				t := last
				s.LastEventAt = &t
			}
		}
		screen := c.paneScreen(ctx, w.session)
		p := parsePrompt(screen)
		switch {
		case strings.Contains(screen, "not signed in"):
			s.Title = "ยังไม่ได้ login"
		case paneOnDialog(screen, true):
			s.Prompt = p
			s.Status, s.Title = StatusNeedsInput, "รอคำตอบในหน้าต่าง tmux"
		case agyBusy(screen):
			s.Status = StatusRunning
		}
		out = append(out, s)
	}
	return out
}

// agyTranscript locates the newest Antigravity transcript for dir using
// history.jsonl and reads its timestamps and latest model name.
func agyTranscript(home, dir string) (path string, started, last time.Time, model string) {
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	histPath := filepath.Join(agyDir, "history.jsonl")
	fi, err := os.Stat(histPath)
	if err != nil || fi.IsDir() {
		return "", time.Time{}, time.Time{}, ""
	}
	dirClean := filepath.Clean(dir)
	dirReal, _ := filepath.EvalSymlinks(dirClean)
	lines := readTail(histPath, fi.Size(), 256<<10)
	for i := len(lines) - 1; i >= 0; i-- {
		var h struct {
			Workspace      string `json:"workspace"`
			ConversationID string `json:"conversationId"`
		}
		if json.Unmarshal(lines[i], &h) != nil || !agyConvIDRE.MatchString(h.ConversationID) || !sameWorkspaceDir(h.Workspace, dirClean, dirReal) {
			continue
		}
		cand := filepath.Join(agyDir, "brain", h.ConversationID, ".system_generated", "logs", "transcript.jsonl")
		tfi, err := os.Stat(cand)
		if err != nil || tfi.IsDir() {
			continue
		}
		started, last, model = agyTranscriptMeta(cand, tfi)
		return cand, started, last, model
	}
	return "", time.Time{}, time.Time{}, ""
}

func sameWorkspaceDir(got, wantClean, wantReal string) bool {
	if got == "" {
		return false
	}
	g := filepath.Clean(got)
	if g == wantClean || (wantReal != "" && g == wantReal) {
		return true
	}
	if gr, err := filepath.EvalSymlinks(g); err == nil {
		return gr == wantClean || (wantReal != "" && gr == wantReal)
	}
	return false
}

func agyTranscriptMeta(path string, fi os.FileInfo) (started, last time.Time, model string) {
	// First line gives the conversation start time.
	if f, err := os.Open(path); err == nil {
		var head [8 << 10]byte
		n, _ := f.Read(head[:])
		_ = f.Close()
		line := head[:n]
		if nl := strings.IndexByte(string(line), '\n'); nl >= 0 {
			line = line[:nl]
		}
		var first struct {
			CreatedAt string `json:"created_at"`
		}
		if json.Unmarshal(line, &first) == nil {
			started = parseTS(first.CreatedAt)
		}
	}
	// Tail gives the latest timestamp and model.
	for _, raw := range readTail(path, fi.Size(), 128<<10) {
		var ln struct {
			CreatedAt string `json:"created_at"`
			Model     string `json:"model"`
		}
		if json.Unmarshal(raw, &ln) != nil {
			continue
		}
		if ts := parseTS(ln.CreatedAt); !ts.IsZero() && ts.After(last) {
			last = ts
		}
		if ln.Model != "" {
			model = ln.Model
		}
	}
	if last.IsZero() {
		last = fi.ModTime().UTC()
	}
	if started.IsZero() {
		started = last
	}
	return started, last, model
}

// agyBusy reports a turn in progress: only the idle prompt shows its hint.
func agyBusy(screen string) bool {
	return strings.TrimSpace(screen) != "" && !strings.Contains(screen, "? for shortcuts")
}
