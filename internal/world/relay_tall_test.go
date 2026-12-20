package world

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The owner's case (2026-12-03, example-aiagent-host-2): a background Claude Code session
// asked one AskUserQuestion; the web showed it, and every Send answered
// "agent ไม่ได้แสดงคำถามแล้ว" while the dialog was still open. The daemon drew
// the job's screen at the size of the owner's terminal, 209x53, and the relay
// pane (`claude attach` in aiagent-<id>) was 220x50: the attach client showed
// the top 50 rows, the last rows written over the bottom one, so the dialog's
// "Chat about this" row and its key hints were never on the pane. onDialog
// reads only those hints, and the answer waited 16 s and gave up
// (recorded with tmux capture-pane on the live relay; text redacted,
// testdata/ask/relay_tall.txt is the daemon's whole screen).

const tallAskInput = `{"questions":[{"question":"ปุ่มดาวน์โหลด Windows ตอนนี้กดไม่ได้ เพราะรุ่นล่าสุดมีแค่ Linux จะให้แก้แบบไหน?","header":"Windows DL","multiSelect":false,"options":[{"label":"ถอยหารุ่นล่าสุดที่มี (Recommended)","description":"x"},{"label":"build MSI ทุกรุ่น","description":"y"},{"label":"ทั้งสองอย่าง","description":"z"}]}]}`

// tallRunner is a relay pane whose daemon screen (screen) can be taller than
// the pane. The pane shows the top rows; what the daemon draws below them
// lands on the pane's last row, so that row shows the screen's last row, as
// the recording did.
type tallRunner struct {
	*fakeRunner
	screen []string
	rows   int
}

func (r *tallRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "tmux" && len(args) > 0 {
		switch args[0] {
		case "new-session", "resize-window":
			if i := slices.Index(args, "-y"); i >= 0 && i+1 < len(args) {
				r.rows, _ = strconv.Atoi(args[i+1])
			}
		case "capture-pane":
			r.mu.Lock()
			r.calls = append(r.calls, append([]string{name}, args...))
			r.mu.Unlock()
			if r.rows <= 0 || len(r.screen) <= r.rows {
				return []byte(strings.Join(r.screen, "\n")), nil
			}
			shown := append(slices.Clone(r.screen[:r.rows-1]), r.screen[len(r.screen)-1])
			return []byte(strings.Join(shown, "\n")), nil
		case "send-keys":
			if !slices.Contains(args, "-l") {
				r.mu.Lock()
				r.calls = append(r.calls, append([]string{name}, args...))
				r.mu.Unlock()
				r.press(args[len(args)-1])
				return nil, nil
			}
		}
	}
	return r.fakeRunner.Run(ctx, name, args...)
}

func (r *tallRunner) RunIn(ctx context.Context, dir, in, name string, args ...string) ([]byte, error) {
	return r.Run(ctx, name, args...)
}

// press moves the ❯ the way the CLI does; Enter on a single question answers
// it and the dialog goes away.
func (r *tallRunner) press(k string) {
	cur := -1
	for i, l := range r.screen {
		if strings.HasPrefix(l, "❯ ") && askOptRE.MatchString(l) {
			cur = i
		}
	}
	switch k {
	case "Down", "Up":
		if cur < 0 {
			return
		}
		step := 1
		if k == "Up" {
			step = -1
		}
		for j := cur + step; j >= 0 && j < len(r.screen); j += step {
			if strings.HasPrefix(r.screen[j], "  ") && askOptRE.MatchString(r.screen[j]) && !strings.HasPrefix(r.screen[j], "     ") {
				r.screen[cur] = "  " + strings.TrimPrefix(r.screen[cur], "❯ ")
				r.screen[j] = "❯ " + strings.TrimPrefix(r.screen[j], "  ")
				return
			}
		}
	case "Enter":
		r.screen = []string{"● User answered.", "", "─────", "❯ ", "─────"}
	}
}

func tallEnv(t *testing.T, screen []string) (*env, *tallRunner, string) {
	t.Helper()
	e := bgEnv(t, "blocked", askUse("toolu_1", tallAskInput))
	r := &tallRunner{fakeRunner: e.runner, screen: screen}
	e.col.Runner = r
	tok, _ := e.store.Enable("test")
	return e, r, tok
}

const tallAnswer = `{"ask":{"tabs":["Windows DL"],"answers":[{"tab":0,"question":"ปุ่มดาวน์โหลด Windows ตอนนี้กดไม่ได้ เพราะรุ่นล่าสุดมีแค่ Linux จะให้แก้แบบไหน?","options":["build MSI ทุกรุ่น"]}],"submit":true}}`

func keysPressed(r *tallRunner) []string {
	var got []string
	for _, c := range r.callsTo("tmux") {
		if c[0] == "send-keys" {
			got = append(got, c[len(c)-1])
		}
	}
	return got
}

func TestRelayAnswersADialogTallerThanTheOldPane(t *testing.T) {
	full := strings.Split(strings.TrimSuffix(fixture(t, "relay_tall"), "\n"), "\n")
	for _, relayOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("relay already open=%v", relayOpen), func(t *testing.T) {
			e, r, tok := tallEnv(t, slices.Clone(full))
			if relayOpen {
				// opened by an older build, or by a send, at the old 220x50
				r.relayUp = true
				r.paneStart = "new-session -d -s aiagent-aaaa1111 -x 220 -y 50 claude attach aaaa1111"
				r.rows = 50
			}
			nextWrite(e)
			code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+bgID+"/answer", tok, tallAnswer)
			if code != 200 {
				t.Fatalf("answer = %d %v", code, m)
			}
			if got := keysPressed(r); !slices.Equal(got, []string{"Down", "Enter"}) {
				t.Fatalf("keys = %q, want Down Enter", got)
			}
		})
	}
}

// A daemon screen taller even than the relay pane still cannot be answered
// from the web, but the error says what is wrong instead of claiming the
// question is gone, and no key is pressed.
func TestRelayDialogCutOffSaysSo(t *testing.T) {
	full := strings.Split(strings.TrimSuffix(fixture(t, "relay_tall"), "\n"), "\n")
	pad := make([]string, relayRows-50)
	for i := range pad {
		pad[i] = "  earlier output"
	}
	e, r, tok := tallEnv(t, append(pad, full...))
	nextWrite(e)
	code, m, _ := e.do(t, "POST", apiPrefix+"/sessions/"+bgID+"/answer", tok, tallAnswer)
	if code != 409 || !strings.Contains(fmt.Sprint(m), "ขอบล่าง") {
		t.Fatalf("answer = %d %v, want 409 naming the cut-off dialog", code, m)
	}
	if got := keysPressed(r); len(got) != 0 {
		t.Fatalf("pressed %q", got)
	}
}
