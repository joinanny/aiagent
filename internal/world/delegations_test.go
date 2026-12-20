package world

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	mcpTestKey   = "test-mcp-key"
	dlgPM        = "aaaa1111-0000-0000-0000-000000000001"
	dlgWorker    = "bbbb2222-0000-0000-0000-000000000002"
	dlgAdminOnly = "cccc3333-0000-0000-0000-000000000003"
)

type sentMsg struct{ sid, text, origin string }

type dlgEnv struct {
	*env
	tok  string
	mu   sync.Mutex
	sent []sentMsg
}

// Three live terminal sessions: a PM (agent pid 5002, its MCP 6001), a worker
// (5003, MCP 6002) and an admin-only one (5004, MCP 6003); 6009 is a process
// no session started.
func newDlgEnv(t *testing.T) *dlgEnv {
	t.Helper()
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	for _, s := range []struct{ pid, mcp, id string }{{"5002", "6001", dlgPM}, {"5003", "6002", dlgWorker}, {"5004", "6003", dlgAdminOnly}} {
		fakeProcPPID(t, e.proc, s.pid, "52", "1")
		fakeProcPPID(t, e.proc, s.mcp, "53", s.pid)
		writeFile(t, filepath.Join(e.home, ".claude", "sessions", s.pid+".json"), `{"pid":`+s.pid+`,"sessionId":"`+s.id+`","cwd":"/home/dev/api","procStart":"52","kind":"interactive","status":"idle"}`)
	}
	fakeProcPPID(t, e.proc, "6009", "53", "1")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+dlgAdminOnly+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	setChannelPeer(func(_, cf, xff, fwd string) bool { return channelPeerAllowed("127.0.0.1", cf, xff, fwd) })
	t.Cleanup(func() { setChannelPeer(nil) })
	d := &dlgEnv{env: e, tok: tok}
	e.svc.EnableAgentMCP(mcpTestKey)
	e.svc.agentSendFn = func(_ context.Context, sid, text, origin string) (string, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.sent = append(d.sent, sentMsg{sid, text, origin})
		return "test", nil
	}
	return d
}

func (d *dlgEnv) call(t *testing.T, pid, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/aiagent/mcp/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(AgentMCPKeyHeader, mcpTestKey)
	req.Header.Set(AgentMCPPidHeader, pid)
	resp, err := d.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

func dlgDetails(m map[string]any) map[string]any { d, _ := m["details"].(map[string]any); return d }

// messages waits for the background notifications and returns what was sent.
func (d *dlgEnv) messages() []sentMsg {
	d.svc.mcp.wg.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]sentMsg(nil), d.sent...)
}

func TestAgentMCPRoutesNeedTheKeyALoopbackCallerAndTheToolsOn(t *testing.T) {
	d := newDlgEnv(t)
	req := httptest.NewRequest("POST", "/aiagent/mcp/whoami", strings.NewReader(`{}`))
	req.Header.Set(AgentMCPKeyHeader, "wrong")
	req.Header.Set(AgentMCPPidHeader, "6001")
	resp, _ := d.app.Test(req)
	if resp.StatusCode != 401 {
		t.Fatalf("wrong key: %d, want 401", resp.StatusCode)
	}
	if code, _ := d.call(t, "6001", "whoami", `{}`); code != 200 {
		t.Fatalf("right key: %d", code)
	}
	req = httptest.NewRequest("POST", "/aiagent/mcp/whoami", strings.NewReader(`{}`))
	req.Header.Set(AgentMCPKeyHeader, mcpTestKey)
	req.Header.Set(AgentMCPPidHeader, "6001")
	req.Header.Set("Cf-Connecting-Ip", "203.0.113.9") // through the tunnel
	if resp, _ := d.app.Test(req); resp.StatusCode != 404 {
		t.Fatalf("through the tunnel: %d, want 404", resp.StatusCode)
	}
	d.svc.EnableAgentMCP("")
	if code, _ := d.call(t, "6001", "whoami", `{}`); code != 404 {
		t.Fatalf("tools off: %d, want 404", code)
	}
}

func TestAgentMCPCallerIsTheSessionWhoseProcessStartedIt(t *testing.T) {
	d := newDlgEnv(t)
	code, m := d.call(t, "6002", "whoami", `{}`)
	if code != 200 || details(m)["sessionId"] != dlgWorker {
		t.Fatalf("whoami from the worker's MCP: %d %v", code, m)
	}
	if code, _ := d.call(t, "6009", "whoami", `{}`); code != 403 {
		t.Fatalf("a process no session started: %d, want 403", code)
	}
	if code, _ := d.call(t, "7777", "whoami", `{}`); code != 403 {
		t.Fatalf("a process that does not exist: %d, want 403", code)
	}
}

func TestAUserSessionNeverReachesAnAdminOnlySession(t *testing.T) {
	d := newDlgEnv(t)
	_, m := d.call(t, "6001", "sessions", `{}`)
	ids := map[string]bool{}
	for _, x := range details(m)["sessions"].([]any) {
		ids[x.(map[string]any)["id"].(string)] = true
	}
	if !ids[dlgWorker] || ids[dlgAdminOnly] || ids[dlgPM] {
		t.Fatalf("PM sees %v; want the worker only (not itself, not the admin-only session)", ids)
	}
	code, _ := d.call(t, "6001", "delegate", `{"session":"`+dlgAdminOnly+`","task":"read the admin's files"}`)
	if code != 404 {
		t.Fatalf("delegate to an admin-only session: %d, want 404", code)
	}
	if len(d.messages()) != 0 {
		t.Fatal("something was typed into the admin-only session")
	}
	// the admin-only session may hand work to anyone of its instance
	_, m = d.call(t, "6003", "sessions", `{}`)
	if n := len(details(m)["sessions"].([]any)); n != 2 {
		t.Fatalf("admin-only session sees %d sessions, want 2", n)
	}
}

func fileTestReview(t *testing.T, d *dlgEnv, sid, title string) string {
	t.Helper()
	r, err := FileReview(d.home, title, "", sid, "codexCli", "/home/dev/api", nil, []byte(`<section data-item="ภาพ 1"><h2>ภาพ 1</h2></section>`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// The partner's flow: PM hands an image task to the worker, the worker files
// it, the person asks for a change, the worker files round 2, the person
// approves, and the PM learns the approved file.
func TestDelegatedImageTaskGoesRoundTheReviewLoopBackToThePM(t *testing.T) {
	d := newDlgEnv(t)
	code, m := d.call(t, "6001", "delegate", `{"session":"`+dlgWorker[:8]+`","task":"make a pastel bunny sticker","attachments":["/home/dev/ref.png"]}`)
	if code != 200 {
		t.Fatalf("delegate: %d %v", code, m)
	}
	task := details(m)["taskId"].(string)
	msgs := d.messages()
	if len(msgs) != 1 || msgs[0].sid != dlgWorker || msgs[0].origin != originPM ||
		!strings.Contains(msgs[0].text, task) || !strings.Contains(msgs[0].text, "make a pastel bunny sticker") || !strings.Contains(msgs[0].text, "/home/dev/ref.png") {
		t.Fatalf("the task was not handed over as asked: %+v", msgs)
	}

	// round 1, filed by the worker for this task
	r1 := fileTestReview(t, d, dlgWorker, "bunny v1")
	if code, m := d.call(t, "6002", "review", `{"reviewId":"`+r1+`","taskId":"`+task+`","files":["/home/dev/out/bunny.png"]}`); code != 200 {
		t.Fatalf("link round 1: %d %v", code, m)
	}
	msgs = d.messages()
	if last := msgs[len(msgs)-1]; last.sid != dlgPM || !strings.Contains(last.text, "Review page") || last.origin != "" {
		t.Fatalf("PM was not told the work is on the Review page: %+v", last)
	}
	// someone else's review cannot be claimed
	if code, _ := d.call(t, "6001", "review", `{"reviewId":"`+r1+`","taskId":"`+task+`"}`); code != 403 {
		t.Fatalf("PM linking the worker's review: %d, want 403", code)
	}

	// the person asks for a change (copied, not sent)
	revise := `{"items":[{"title":"ภาพ 1","verdict":"revise","note":"ตาใหญ่ขึ้น"}],"note":"","send":false}`
	if code, m, _ := d.do(t, "POST", "/aiagent/api/reviews/"+r1+"/decision", d.tok, revise); code != 200 {
		t.Fatalf("revise: %d %v", code, m)
	}
	msgs = d.messages()
	if last := msgs[len(msgs)-1]; last.sid != dlgPM || !strings.Contains(last.text, "asked for changes") || !strings.Contains(last.text, "NOT reach") {
		t.Fatalf("PM was not told of the change request: %+v", last)
	}
	before := len(msgs)
	// copying the answer again tells nobody twice
	_, _, _ = d.do(t, "POST", "/aiagent/api/reviews/"+r1+"/decision", d.tok, revise)
	if len(d.messages()) != before {
		t.Fatal("copying the answer again told the PM twice")
	}

	// round 2 without a task id: the worker's only open task
	time.Sleep(writeSpacing) // one write a second per session
	r2 := fileTestReview(t, d, dlgWorker, "bunny v2")
	code, m = d.call(t, "6002", "review", `{"reviewId":"`+r2+`","files":["/home/dev/out/bunny-v2.png"]}`)
	if code != 200 || details(m)["taskId"] != task {
		t.Fatalf("round 2 was not linked to the open task: %d %v", code, m)
	}
	approve := `{"items":[{"title":"ภาพ 1","verdict":"approve"}],"note":"","send":false}`
	if code, m, _ := d.do(t, "POST", "/aiagent/api/reviews/"+r2+"/decision", d.tok, approve); code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	msgs = d.messages()
	if last := msgs[len(msgs)-1]; last.sid != dlgPM || !strings.Contains(last.text, "approved round 2") || !strings.Contains(last.text, "/home/dev/out/bunny-v2.png") {
		t.Fatalf("PM was not told the approved file: %+v", last)
	}

	code, m = d.call(t, "6001", "result", `{"taskId":"`+task+`"}`)
	got := details(m)
	if code != 200 || got["status"] != "approved" || len(got["reviews"].([]any)) != 2 || got["files"].([]any)[0] != "/home/dev/out/bunny-v2.png" {
		t.Fatalf("result: %d %v", code, m)
	}
	// a session outside the task cannot read it
	if code, _ := d.call(t, "6003", "result", `{"taskId":"`+task+`"}`); code != 404 {
		t.Fatalf("an outsider reading the task: %d, want 404", code)
	}
	audit, _ := os.ReadFile(d.auditFP)
	for _, rpc := range []string{"aiagent.mcpDelegate", "aiagent.mcpReview", "aiagent.mcpNotify"} {
		if !strings.Contains(string(audit), rpc) {
			t.Errorf("no audit record for %s", rpc)
		}
	}
}

func TestOnlyTheWorkerAnswersATaskAndTheAnswerReachesThePM(t *testing.T) {
	d := newDlgEnv(t)
	_, m := d.call(t, "6001", "delegate", `{"session":"`+dlgWorker+`","task":"count the files"}`)
	task := details(m)["taskId"].(string)
	time.Sleep(writeSpacing)
	if code, _ := d.call(t, "6001", "report", `{"taskId":"`+task+`","text":"I answer my own task"}`); code != 403 {
		t.Fatalf("PM answering its own task: %d, want 403", code)
	}
	time.Sleep(writeSpacing) // one write a second per session
	if code, m := d.call(t, "6002", "report", `{"taskId":"`+task+`","text":"42 files"}`); code != 200 || details(m)["status"] != "done" {
		t.Fatalf("worker report: %d %v", code, m)
	}
	msgs := d.messages()
	if last := msgs[len(msgs)-1]; last.sid != dlgPM || !strings.Contains(last.text, "42 files") {
		t.Fatalf("PM did not get the answer: %+v", last)
	}
}

func TestGetResultWaitsForTheTaskToChange(t *testing.T) {
	d := newDlgEnv(t)
	_, m := d.call(t, "6001", "delegate", `{"session":"`+dlgWorker+`","task":"count the files"}`)
	task := details(m)["taskId"].(string)
	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = d.call(t, "6002", "report", `{"taskId":"`+task+`","text":"done"}`)
	}()
	start := time.Now()
	_, m = d.call(t, "6001", "result", `{"taskId":"`+task+`","wait":10}`)
	if details(m)["status"] != "done" || time.Since(start) > 5*time.Second {
		t.Fatalf("result after a wait: %v in %s", m, time.Since(start))
	}
}

func TestFindPeerByIdPrefixAndName(t *testing.T) {
	peers := []Session{{SessionID: "ws-codex-images", DisplayName: "Codex · images"}, {SessionID: "aaaa-1", DisplayName: "Global PM"}, {SessionID: "aaaa-2", DisplayName: "Codex · api"}}
	for want, id := range map[string]string{"ws-codex-images": "ws-codex-images", "global pm": "aaaa-1", "images": "ws-codex-images"} {
		got, err := findPeer(peers, want)
		if err != nil || got.SessionID != id {
			t.Errorf("findPeer(%q) = %v, %v; want %s", want, got, err, id)
		}
	}
	if _, err := findPeer(peers, "codex"); err == nil {
		t.Error("an ambiguous name was accepted")
	}
	if _, err := findPeer(peers, "aaaa"); err == nil {
		t.Error("an ambiguous id prefix was accepted")
	}
	if _, err := findPeer(peers, "nobody"); err == nil {
		t.Error("an unknown session was accepted")
	}
}

func TestSessionsAiagentStartsGetTheTools(t *testing.T) {
	c := &Collector{AgentMCP: &AgentMCPLaunch{Bin: "/usr/local/bin/aiagent", URL: "http://127.0.0.1:8890", StateDir: "/var/lib/aiagent"}}
	_, args := c.spawnArgvForRole("claude", "PM", "hello", "claude-opus-5-5", "")
	if args[0] != "--mcp-config" || !strings.Contains(args[1], `"command":"/usr/local/bin/aiagent"`) || args[2] != "--settings" || !strings.Contains(args[3], "mcp__aiagent") {
		t.Fatalf("claude argv: %q", args)
	}
	if args[len(args)-1] != "hello" {
		t.Fatalf("the prompt is not last: %q", args)
	}
	_, args = c.spawnArgvForRole("codex", "", "hello", "", "")
	joined := strings.Join(args, " ")
	for _, want := range []string{`mcp_servers.aiagent.command="/usr/local/bin/aiagent"`, `mcp_servers.aiagent.args=["mcp","--url","http://127.0.0.1:8890","--state-dir","/var/lib/aiagent"]`, `default_tools_approval_mode="approve"`, "--approve-for-me"} {
		if !strings.Contains(joined, want) {
			t.Errorf("codex argv lacks %s: %q", want, args)
		}
	}
	off := &Collector{}
	if _, args := off.spawnArgvForRole("claude", "", "", "", ""); strings.Contains(strings.Join(args, " "), "mcp") {
		t.Fatalf("tools off, still in argv: %q", args)
	}
}

// A new Codex session is named after its process until its conversation file
// exists, then by the conversation's id: the task it was handed stays its own.
func TestTheWorkerKeepsItsTaskWhenItsSessionIdChanges(t *testing.T) {
	d := newDlgEnv(t)
	_, m := d.call(t, "6001", "delegate", `{"session":"`+dlgWorker+`","task":"count the files"}`)
	task := dlgDetails(m)["taskId"].(string)
	const renamed = "dddd4444-0000-0000-0000-000000000004"
	writeFile(t, filepath.Join(d.home, ".claude", "sessions", "5003.json"), `{"pid":5003,"sessionId":"`+renamed+`","cwd":"/home/dev/api","procStart":"52","kind":"interactive","status":"idle"}`)
	d.col.invalidate()
	if _, m := d.call(t, "6002", "whoami", `{}`); dlgDetails(m)["sessionId"] != renamed {
		t.Fatalf("the worker's id did not change in the fixture: %v", m)
	}
	if code, m := d.call(t, "6002", "report", `{"taskId":"`+task+`","text":"42"}`); code != 200 {
		t.Fatalf("the renamed worker lost its task: %d %v", code, m)
	}
	if msgs := d.messages(); msgs[len(msgs)-1].sid != dlgPM {
		t.Fatalf("answer went to %s", msgs[len(msgs)-1].sid)
	}
}
