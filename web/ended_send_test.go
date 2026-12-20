package web

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// Owner, 2026-12-03 (example-aiagent-host-2, "Example Project"): an ended session the admin picked
// showed "is not running in an agcmd tmux window — it cannot take work from
// the web (read only)" and the composer was a dead end. The composer now takes
// work for every session the server can route (a done job is attached, a
// resumable one is woken), offers Resume for one the admin must resume first,
// and otherwise says why in plain words, never naming tmux or agcmd.
const endedSendJS = `
function tr (s) { return s }
function serverText (s) { return s }
var st = { snap: { sessions: [], runs: [], workspaces: [] }, blockReason: '' }
const done = { sessionId: 'done1', displayName: 'Example Project', live: false, kind: 'bg', agentState: 'done', runtimeType: 'claudeCode', messageVia: 'relay' }
const pinned = { sessionId: 'pin1', displayName: 'Pinned', live: false, runtimeType: 'claudeCode', resumeFirst: true }
const codex = { sessionId: 'cx1', displayName: 'Codex', live: false, runtimeType: 'codexCli', messageBlocked: 'session นี้จบแล้ว และเปิดต่อจากเว็บได้เฉพาะ session ของ Claude Code — กด + เปิด session เพื่อเริ่มงานใหม่' }
const bare = { sessionId: 'bare1', displayName: 'Bare', live: false, runtimeType: 'claudeCode' }
st.snap.sessions = [done, pinned, codex, bare]
const reason = s => { targetFor('session', s.sessionId); return st.blockReason }
console.log(JSON.stringify({
  canDone: canMessage(done), canPinned: canMessage(pinned), canBare: canMessage(bare),
  whyDone: reason(done), whyPinned: reason(pinned), whyCodex: reason(codex), whyBare: reason(bare)
}))
`

func TestEndedSessionComposerIsNeverADeadEnd(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	app := readWebFile(t, "app.js")
	var src strings.Builder
	for _, fn := range []string{"allSessions", "resumable", "canMessage", "targetFor"} {
		src.WriteString(jsFunc(t, app, fn))
		src.WriteString("\n}\n")
	}
	src.WriteString(endedSendJS)
	raw, err := exec.Command("node", "-e", src.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, raw)
	}
	var got struct {
		CanDone, CanPinned, CanBare           bool
		WhyDone, WhyPinned, WhyCodex, WhyBare string
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("node output is not JSON: %v\n%s", err, raw)
	}
	if !got.CanDone || got.WhyDone != "" {
		t.Errorf("a done job the server attaches must take work: can=%v why=%q", got.CanDone, got.WhyDone)
	}
	if got.CanPinned || got.WhyPinned != "" {
		t.Errorf("a resume-first session is not sent to directly and has no block reason (it offers Resume): can=%v why=%q", got.CanPinned, got.WhyPinned)
	}
	if !strings.Contains(got.WhyCodex, "Claude Code") {
		t.Errorf("the server's reason must be shown: %q", got.WhyCodex)
	}
	if got.CanBare || got.WhyBare == "" {
		t.Errorf("an ended session with no route must say why: can=%v why=%q", got.CanBare, got.WhyBare)
	}
	for _, w := range []string{got.WhyCodex, got.WhyBare} {
		if strings.Contains(w, "tmux") || strings.Contains(w, "agcmd") {
			t.Errorf("a block reason names the plumbing: %q", w)
		}
		if !strings.Contains(w, "+ เปิด session") {
			t.Errorf("a block reason must say what to do instead: %q", w)
		}
	}
}

// A session the admin must resume first gets one prominent Resume button in
// the composer, and it calls the resume endpoint, never the message one.
func TestResumeFirstSessionOffersResumeInTheComposer(t *testing.T) {
	app := readWebFile(t, "app.js")
	if strings.Contains(app, "ไม่ได้รันใน tmux ของ agcmd") {
		t.Error("the old agcmd/tmux block reason is still in app.js")
	}
	hint := jsFunc(t, app, "updateComposerHint")
	if !strings.Contains(hint, "resumeToSend(") || !strings.Contains(hint, "เปิดต่อเพื่อส่งงาน") {
		t.Error("updateComposerHint must offer the เปิดต่อเพื่อส่งงาน button for a resume-first session")
	}
	if !strings.Contains(jsFunc(t, app, "drawSheetComposer"), "resumeToSend(") {
		t.Error("the phone composer must offer Resume too")
	}
	r := jsFunc(t, app, "resumeToSend")
	if !strings.Contains(r, "'/resume'") || strings.Contains(r, "/message") {
		t.Error("resumeToSend must POST /sessions/:id/resume and send no message")
	}
	if !strings.Contains(r, "act(") {
		t.Error("resumeToSend must go through act(), which shows the server's error")
	}
	i18n := readWebFile(t, "i18n.js")
	for _, k := range []string{"'เปิดต่อเพื่อส่งงาน'", "'ส่งแล้วจะเปิด session นี้ต่อ (Resume) ก่อน แล้วส่งงานให้'"} {
		if !strings.Contains(i18n, k) {
			t.Errorf("i18n.js has no English for %s", k)
		}
	}
}
