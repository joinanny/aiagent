// internal/world/agy_auto.go
//
// Starts a new agy session in Auto mode. agy's `--mode auto` flag is refused
// for this account, but its interactive screen cycles accept-edits -> auto ->
// plan with Shift+Tab, so once the screen is up one BTab reaches auto. Only
// sessions aiagent spawns while autoApproveStart is on are touched.
package world

import (
	"context"
	"log"
	"strings"
	"time"
)

type agyPaneRead func(ctx context.Context) (string, error)
type agyKeySend func(ctx context.Context, key string) error

const (
	// agyAutoKey is tmux's name for Shift+Tab.
	agyAutoKey = "BTab"
	// agyAutoWait is how long the footer may take to show, and how long the
	// footer may take to change after a key; agyAutoPoll is the step.
	agyAutoWait = 20 * time.Second
	agyAutoPoll = 500 * time.Millisecond
	// agyAutoBudget caps the whole check: the footer wait, then the wait for
	// the footer to change after Shift+Tab.
	agyAutoBudget = 2 * agyAutoWait
	// agyAutoBackPresses bounds the presses that return a plan landing to accept-edits.
	agyAutoBackPresses = 2
)

// agyModes are the footer's mode words in the order agy cycles them.
var agyModes = []string{"accept-edits", "auto", "plan"}

// agyFooterMode returns the mode word that starts agy's footer line
// ("accept-edits · <model> · <effort>", "auto · ...", "plan · ..."), or ""
// when no footer is on the screen.
func agyFooterMode(screen string) string {
	for _, line := range strings.Split(screen, "\n") {
		l := strings.TrimSpace(line)
		for _, m := range agyModes {
			if strings.HasPrefix(l, m+" ·") {
				return m
			}
		}
	}
	return ""
}

// agyFooterWait polls the pane until its footer shows a mode other than skip,
// and returns that mode, or "" when the wait runs out.
func agyFooterWait(ctx context.Context, read agyPaneRead, sleep func(time.Duration), skip string) string {
	for i := 0; i < int(agyAutoWait/agyAutoPoll); i++ {
		if ctx.Err() != nil {
			return ""
		}
		if screen, err := read(ctx); err == nil {
			if m := agyFooterMode(screen); m != "" && m != skip {
				return m
			}
		}
		sleep(agyAutoPoll)
	}
	return ""
}

// enableAgyAutoMode waits for agy's footer, presses Shift+Tab once and checks
// that the footer now says auto. If it lands on plan it presses back to
// accept-edits. It reports whether the session is in auto mode.
func enableAgyAutoMode(ctx context.Context, read agyPaneRead, send agyKeySend, sleep func(time.Duration), logf func(string)) bool {
	mode := agyFooterWait(ctx, read, sleep, "")
	switch mode {
	case "auto":
		return true
	case "":
		logf("agy: footer not shown; session stays in accept-edits")
		return false
	case "plan":
		leavePlan(ctx, read, send, sleep, logf)
		return false
	}
	if err := send(ctx, agyAutoKey); err != nil {
		logf("agy: could not send Shift+Tab; session stays in accept-edits")
		return false
	}
	switch next := agyFooterWait(ctx, read, sleep, mode); next {
	case "auto":
		return true
	case "plan":
		leavePlan(ctx, read, send, sleep, logf)
		return false
	case "":
		logf("agy: footer did not change after Shift+Tab; session stays in accept-edits")
	default:
		logf("agy: auto mode not reached; session stays in accept-edits")
	}
	return false
}

// leavePlan presses Shift+Tab until the footer leaves plan (or the press
// budget runs out), so a session is never left in plan mode.
func leavePlan(ctx context.Context, read agyPaneRead, send agyKeySend, sleep func(time.Duration), logf func(string)) {
	mode := "plan"
	for i := 0; i < agyAutoBackPresses && mode == "plan"; i++ {
		if err := send(ctx, agyAutoKey); err != nil {
			break
		}
		mode = agyFooterWait(ctx, read, sleep, "plan")
	}
	if mode == "accept-edits" {
		logf("agy: landed on plan mode; set back to accept-edits")
		return
	}
	logf("agy: could not leave plan mode; check the session")
}

// enableAgyAutoAfterSpawn starts the Auto-mode check for an agy session just
// created by CreateSession, when autoApproveStart is on. The check runs off the
// request and takes no lock, so the wait never holds managedMu or the response.
// Its budget is agyAutoBudget; a panic or error is logged and contained.
func (c *Collector) enableAgyAutoAfterSpawn(tmuxName string) {
	if !c.autoApproveOn() {
		return
	}
	target := "=" + tmuxName + ":=agent"
	run := func() {
		defer func() {
			if r := recover(); r != nil {
				log.Print("agy: auto mode check stopped by an error; session stays as started")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), agyAutoBudget)
		defer cancel()
		read := func(ctx context.Context) (string, error) {
			out, err := c.tmux(ctx, "capture-pane", "-p", "-t", target)
			return out, err
		}
		send := func(ctx context.Context, key string) error {
			_, err := c.tmux(ctx, "send-keys", "-t", target, key)
			return err
		}
		enableAgyAutoMode(ctx, read, send, c.sleep, func(msg string) { log.Print(msg) })
	}
	if c.agyAutoRunner != nil {
		c.agyAutoRunner(run)
		return
	}
	go run()
}
