// internal/world/askrelay.go
//
// A question asked by a background session (Claude Code's daemon job,
// kind=bg). The daemon draws the session's screen in its own pty, which no
// tmux pane shows, so the screen reader in the collector never saw the
// AskUserQuestion dialog: the agent view said "blocked", the web "รอคุณตอบ",
// and nothing could be picked (owner, 2026-11-28).
//
// Reading: the relay pane (`claude attach <id>` in aiagent-<id>, relay.go) is
// read like an agcmd pane when it is up; otherwise the dialog is the pending
// AskUserQuestion tool call in the transcript (askPrompt), shown only while the
// agent view says the job is blocked. A blocked job with neither gets its relay
// opened just to read the screen (relayLook): the CLI writes that tool call
// only once it is answered.
//
// Answering: the relay pane is opened if it is not up, and the keys go to it
// only once its screen shows the dialog; the ask driver then checks every key
// against the screen as for an agcmd pane.
package world

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
)

// relayPrompt fills in the question of a blocked background session, and a
// menu (readMenu) shown on its relay pane whatever the agent view says: a
// slash-command menu opened by someone attached to aiagent-<id> leaves the job
// "working" or "idle". A menu opened in the job's own terminal (`claude
// attach` in a window this service does not own) is drawn on no pane it can
// read, so it is not seen; no relay is started just to look for one.
func (c *Collector) relayPrompt(ctx context.Context, ss *Session, listed map[string]time.Time) {
	if ss.Prompt != nil || ss.MessageVia != "relay" || ss.RuntimeType != "claudeCode" {
		return
	}
	name := relayName(ss.jobShort())
	blocked := ss.AgentState == "blocked"
	if _, up := listed[name]; !blocked && !up {
		return
	}
	var qs []AskQuestion
	if tp := c.sessionTranscript(ss); blocked && tp != "" {
		if fi, err := os.Stat(tp); err == nil {
			qs = pendingAsk(readTail(tp, fi.Size(), askTailBytes))
		}
	}
	if blocked && len(qs) == 0 {
		c.relayLook(ctx, ss, name)
	}
	if _, err := c.tmux(ctx, "has-session", "-t", "="+name); err == nil {
		if dead, _ := c.relayDead(ctx, name); !dead {
			screen, _ := c.tmux(ctx, "capture-pane", "-e", "-p", "-t", "="+name+":")
			if onDialog(sgrRE.ReplaceAllString(screen, "")) {
				if p := readPrompt(screen); p != nil {
					if p.Ask != nil {
						p.Ask.withQuestions(qs)
						if blocked {
							p.Ask.withJobQuestions(c.jobAskQuestions(ss))
						}
					}
					ss.Prompt = p
					if !blocked && !p.ReadOnly {
						ss.Status = StatusNeedsInput
					}
					return
				}
			}
		}
	}
	if blocked {
		ss.Prompt = askPrompt(qs)
	}
}

func (c *Collector) sessionTranscript(ss *Session) string {
	if ss.sourcePath != "" {
		return ss.sourcePath
	}
	return c.claudeTranscript(ss.home, ss.SessionID)
}

// openRelay starts the relay pane: the same attach client relaySend opens, which
// never owns the session.
func (c *Collector) openRelay(ctx context.Context, ss *Session, name, dir string) error {
	pane := "=" + name + ":"
	argv := []string{"new-session", "-d", "-s", name, "-x", strconv.Itoa(relayCols), "-y", strconv.Itoa(relayRows)}
	if dir != "" {
		argv = append(argv, "-c", dir)
		c.trustFolder(dir)
	}
	argv = append(argv, c.ClaudeBin(), "attach", ss.jobShort())
	if _, err := c.tmux(ctx, argv...); err != nil {
		return err
	}
	_, _ = c.tmux(ctx, "set-option", "-w", "-t", pane, "remain-on-exit", "on")
	c.pinRelaySize(ctx, pane)
	return nil
}

// The relay pane's size. `claude attach` does not redraw the job at the size
// of its own terminal: the daemon draws the screen at the size of the terminal
// the job was started from (209x53 on example-aiagent-host-2, 2026-12-03) and the attach
// client shows its top rows. A pane shorter than that screen loses the bottom
// of it, where a dialog's key hints are, and the dialog is never seen
// (relay_tall_test.go). The pane is made taller than any terminal a person
// works in; the rows the daemon does not use stay blank, which every reader
// here skips.
const (
	relayCols = 220
	relayRows = 150
)

// pinRelaySize sets the relay window to relayCols x relayRows and keeps it
// there: with tmux's default window-size a smaller client (or a resize) can
// shrink it. window-size is a window option: the target is the session's
// window ("=name:"); a bare "=name" is rejected and the size reverts.
func (c *Collector) pinRelaySize(ctx context.Context, pane string) {
	_, _ = c.tmux(ctx, "set-option", "-w", "-t", pane, "window-size", "manual")
	_, _ = c.tmux(ctx, "resize-window", "-t", pane, "-x", strconv.Itoa(relayCols), "-y", strconv.Itoa(relayRows))
}

// relayLookBackoff is how long the snapshot leaves a job alone after opening
// its relay to look: the web and the phone poll every few seconds, and each
// look starts a `claude attach`.
const relayLookBackoff = 30 * time.Second

// relayLook opens the relay of a blocked background job whose question nothing
// else shows, so the reader in relayPrompt can read the dialog off its screen.
// Claude Code 2.1.325 writes the AskUserQuestion tool_use to the transcript
// only once it is answered (measured 2026-11-28): while the dialog is open it
// is drawn only on the daemon's pty and on attached clients.
//
// It only reads: no key is sent. The pane is kept, so the next snapshot reads
// it without a new attach and an answer reuses it. It does nothing while a send
// or an answer holds the relay, for a session a terminal or VS Code holds, or
// within relayLookBackoff of its last look.
func (c *Collector) relayLook(ctx context.Context, ss *Session, name string) {
	if _, err := c.tmux(ctx, "has-session", "-t", "="+name); err == nil {
		if dead, _ := c.relayDead(ctx, name); !dead {
			return // up already: relayPrompt reads it
		}
	}
	key := ss.jobShort()
	now := c.now()
	if at, ok := c.relayLooked[key]; ok && now.Sub(at) < relayLookBackoff {
		return
	}
	unlock, ok := c.tryLockSend("relay:" + name)
	if !ok {
		return
	}
	defer unlock()
	if c.relayLooked == nil {
		c.relayLooked = map[string]time.Time{}
	}
	c.relayLooked[key] = now
	if c.heldElsewhere(ctx, ss, name) {
		return
	}
	dir := c.resumeDir(ss)
	if dead, _ := c.relayDead(ctx, name); dead {
		_, _ = c.tmux(ctx, "kill-session", "-t", "="+name)
	}
	if c.openRelay(ctx, ss, name, dir) != nil {
		return
	}
	// a moment for the attach client to draw the screen
	for i := 0; i < 5; i++ {
		if dead, _ := c.relayDead(ctx, name); dead {
			return
		}
		screen, _ := c.tmux(ctx, "capture-pane", "-p", "-t", "="+name+":")
		if onTrustDialog(screen) || onAgentView(screen) {
			// never in the conversation: its dialog is not the job's question
			_, _ = c.tmux(ctx, "kill-session", "-t", "="+name)
			return
		}
		if onDialog(screen) {
			return
		}
		c.sleep(300 * time.Millisecond)
	}
}

// relayForAnswer brings up the relay pane of a background session and waits
// until it shows a question. It returns the pane target; the caller holds the
// relay's send lock.
func (c *Collector) relayForAnswer(ctx context.Context, ss *Session, name string) (string, error) {
	pane := "=" + name + ":"
	if c.heldElsewhere(ctx, ss, name) {
		return "", &APIError{409, "AIAGENT_RELAY_HELD", "session นี้เปิดอยู่ใน Claude Code ที่เทอร์มินัลหรือ VS Code อยู่แล้ว ให้ตอบคำถามจากที่นั่น"}
	}
	dir := c.resumeDir(ss)
	if dead, _ := c.relayDead(ctx, name); dead {
		_, _ = c.tmux(ctx, "kill-session", "-t", "="+name)
	}
	// The trust question itself is kept when it is what the operator was
	// shown: a new attach would only ask it again.
	if !(c.relayAwaitsTrust(ctx, name, dir) && promptIsTrust(ss.Prompt)) && c.relayOnTrust(ctx, name) {
		c.trustFolder(dir)
		_, _ = c.tmux(ctx, "kill-session", "-t", "="+name)
	}
	if _, err := c.tmux(ctx, "has-session", "-t", "="+name); err != nil {
		if err := c.openRelay(ctx, ss, name, dir); err != nil {
			return "", &APIError{statusShown, "AIAGENT_RELAY_FAILED", "ส่งให้ agent ไม่สำเร็จ: " + err.Error()}
		}
	} else {
		// a relay opened by a send, or by an older build, may be shorter
		c.pinRelaySize(ctx, pane)
	}
	cut := false
	for i := 0; i < 40; i++ {
		if dead, why := c.relayDead(ctx, name); dead {
			if why == "" {
				why = "จบการทำงานโดยไม่บอกเหตุผล"
			}
			return "", &APIError{statusShown, "AIAGENT_RELAY_FAILED", "CLI ของ agent ไม่ยอมให้ต่อ: " + why}
		}
		screen, _ := c.tmux(ctx, "capture-pane", "-e", "-p", "-t", pane)
		plain := sgrRE.ReplaceAllString(screen, "")
		switch {
		case onTrustDialog(plain):
			if promptIsTrust(ss.Prompt) {
				// the operator answers the trust question itself
				return pane, nil
			}
			// its own Enter to confirm would pass for the question
			return "", ErrConflict(c.relayTrustReason(ctx, name, dir))
		case onAgentView(plain):
			return "", ErrConflict("หน้าต่างของ agent อยู่ที่หน้ารายการ agent ไม่ใช่ในบทสนทนา ให้ลองตอบใหม่อีกครั้ง")
		case onDialog(plain):
			return pane, nil
		case dialogCutOff(plain):
			cut = true
		}
		c.sleep(400 * time.Millisecond)
	}
	if cut {
		return "", ErrConflict(relayCutReason)
	}
	return "", ErrConflict("agent ไม่ได้แสดงคำถามแล้ว")
}

// relayCutReason: the dialog is on the relay pane but its bottom rows (the
// key hints, "Chat about this") are not, so no key can be checked against it.
const relayCutReason = "คำถามยังเปิดอยู่ แต่ส่วนล่างของคำถามล้นขอบล่างของหน้าต่างของ agent จึงตอบจากเว็บไม่ได้ ให้ตอบในเทอร์มินัลที่เปิด session นี้"

// dialogCutOff reports an AskUserQuestion dialog whose bottom is missing from
// the screen: it reads as one once the key hints are put back under it. Only
// an error message depends on it; no key is pressed on its word.
func dialogCutOff(plain string) bool {
	return parseAsk(strings.TrimRight(plain, "\n")+"\nEnter to select · ↑/↓ to navigate · Esc to cancel") != nil
}
