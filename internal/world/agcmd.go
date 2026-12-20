// internal/world/agcmd.go
//
// agcmd is the write path: AI Agent World never types into tmux itself and
// never runs a shell. Every action is
// `agcmd <fixed subcommand> <args...>` executed with an argv (no shell), after:
//
//   - the workspace resolves to a configured entry (see workspaces.go); an
//     unknown name is refused and never reaches the command line,
//   - the text is length-limited and stripped of control characters,
//   - the target tmux `agent` window is confirmed to be running an agent CLI
//     (claude/codex/node), NOT a bare shell — typing into a shell would run
//     the operator's text as a command. agcmd re-checks this itself.
package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// workspaceEntry, the workspace list and the two lookups live in
// workspaces.go: they are configuration, not a compiled-in table.

// Runner executes a program with an argv. Tests substitute a fake.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs real processes (never through a shell).
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "TERM=dumb")
	out, err := cmd.CombinedOutput()
	if limit := runOutputCap(name, args); len(out) > limit {
		out = out[:limit]
	}
	return out, err
}

// runOutputCap is how much of a command's output is kept. Most commands are
// read for a line or two, so 64 KB is plenty. A process list and the agent
// view are read whole: cut, they lost every process after the cut (a busy Mac
// prints 150 KB of `ps`), and live sessions looked ended (2026-11-28).
func runOutputCap(name string, args []string) int {
	if filepath.Base(name) == "ps" || (len(args) > 0 && args[0] == "agents") {
		return 16 << 20
	}
	return 64 << 10
}

// tmuxState is one read of the tmux server: alive sessions + what the agent
// window's active pane is running.
type tmuxState struct {
	sessions map[string]time.Time
	agentCmd map[string]string
	agentPid map[string]int
	agentCwd map[string]string
	// paneDead: the agent's pane outlived its process (remain-on-exit);
	// deadStatus is how it exited, when tmux says.
	paneDead   map[string]bool
	deadStatus map[string]string
}

// agentCommands are the pane commands text may be typed into. It is an
// allowlist, not a list of shells to avoid: an editor, a REPL or a pager in an
// agent window would run the text as something the operator did not ask for.
// node is deliberately absent — see paneAgent.
var agentCommands = map[string]bool{"claude": true, "codex": true, "gemini": true, "agy": true}

// claudeVersionBinary matches the name tmux reports for Claude Code on macOS,
// where ~/.local/bin/claude links to a binary named after its version
// (for example 2.1.318).
var claudeVersionBinary = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// IsAgentCommand reports whether a pane running cmd is an agent CLI that may
// be typed into.
func IsAgentCommand(cmd string) bool {
	return agentCommands[cmd] || claudeVersionBinary.MatchString(cmd)
}

// paneAgent names the agent CLI a pane runs — "claude", "codex" or "gemini" —
// or returns "" when it is not one.
//
// codex and gemini installed through npm show in tmux as node, and so does a
// bare node REPL, which would run typed text as JavaScript. So a node pane is
// identified by the argv of the processes at and below its pid: it counts only
// when one of them is the codex or gemini script.
func paneAgent(pt procTable, cmd string, panePid int) string {
	switch {
	case cmd == "codex" || cmd == "gemini":
		return cmd
	case cmd == "agy": // Google's Antigravity CLI, the gemini provider's CLI for personal plans
		return "gemini"
	case cmd == "claude" || claudeVersionBinary.MatchString(cmd):
		return "claude"
	case cmd != "node" || panePid <= 0:
		return ""
	}
	kids := pt.children()
	queue := []int{panePid}
	for depth := 0; depth < 4 && len(queue) > 0; depth++ {
		var next []int
		for _, pid := range queue {
			if cli := nodeCLI(pt[pid].argv); cli != "" {
				return cli
			}
			next = append(next, kids[pid]...)
		}
		queue = next
	}
	return ""
}

// nodeCLI recognises `node <script>` where the script is codex or gemini.
func nodeCLI(argv []string) string {
	if len(argv) < 2 || filepath.Base(argv[0]) != "node" {
		return ""
	}
	script := argv[1]
	switch base := strings.TrimSuffix(filepath.Base(script), ".js"); {
	case base == "codex" || strings.Contains(script, "/@openai/codex/"):
		return "codex"
	case base == "gemini" || strings.Contains(script, "/@google/gemini-cli/"):
		return "gemini"
	}
	return ""
}

// PaneAgent is paneAgent for a caller without a collector (agcmd): it reads
// the process table itself, from procRoot or from ps.
func PaneAgent(ctx context.Context, r Runner, procRoot, cmd string, panePid int) string {
	if cmd != "node" {
		return paneAgent(nil, cmd, panePid)
	}
	c := &Collector{ProcRoot: procRoot, Runner: r}
	return paneAgent(c.readProcTable(ctx), cmd, panePid)
}

func (c *Collector) readTmux(ctx context.Context) tmuxState {
	st := tmuxState{sessions: map[string]time.Time{}, agentCmd: map[string]string{}, agentPid: map[string]int{}, agentCwd: map[string]string{}, paneDead: map[string]bool{}, deadStatus: map[string]string{}}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := c.Runner.Run(ctx, c.TmuxPath, "list-sessions", "-F", "#{session_name}\t#{session_activity}")
	if err != nil {
		return st // "no server running" → no sessions
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		var at time.Time
		if sec, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			at = time.Unix(sec, 0).UTC()
		}
		st.sessions[parts[0]] = at
	}
	out, err = c.Runner.Run(ctx, c.TmuxPath, "list-panes", "-a", "-F", "#{session_name}\t#{window_name}\t#{pane_active}\t#{pane_current_command}\t#{pane_pid}\t#{pane_current_path}\t#{pane_dead}\t#{pane_dead_status}")
	if err != nil {
		return st
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p := strings.Split(line, "\t")
		if len(p) < 4 || p[2] != "1" {
			continue
		}
		key := tmuxKey(p[0], p[1])
		if key != p[0] {
			st.sessions[key] = st.sessions[p[0]]
		}
		st.agentCmd[key] = p[3]
		if len(p) > 4 {
			if pid, err := strconv.Atoi(p[4]); err == nil {
				st.agentPid[key] = pid
			}
		}
		if len(p) > 5 && p[5] != "" {
			st.agentCwd[key] = p[5]
		}
		if len(p) > 6 && p[6] == "1" {
			st.paneDead[key] = true
			if len(p) > 7 {
				st.deadStatus[key] = strings.TrimSpace(p[7])
			}
		}
	}
	// A node pane is named by what it runs, so everything that asks whether a
	// pane is an agent sees "codex" or "gemini" — or a plain "node" it will
	// refuse. The process table is read only when there is a node pane.
	var pt procTable
	for s, cmd := range st.agentCmd {
		if cmd != "node" {
			continue
		}
		if pt == nil {
			pt = c.readProcTable(ctx)
		}
		if cli := paneAgent(pt, cmd, st.agentPid[s]); cli != "" {
			st.agentCmd[s] = cli
		}
	}
	return st
}

// tmuxKey names an agent's place: the bare session for its "agent" window,
// "session:window" for any other, so one session can hold several agents.
func tmuxKey(session, window string) string {
	if window == "" || window == "agent" {
		return session
	}
	return session + ":" + window
}

func agentReady(cmd string) bool { return IsAgentCommand(cmd) }

func (c *Collector) workspaces(tm tmuxState) []Workspace {
	out := make([]Workspace, 0, len(c.Workspaces))
	for _, w := range c.Workspaces {
		ws := Workspace{Name: w.name, TmuxSession: w.session, Dir: w.dir, Model: w.model}
		if fi, err := os.Stat(w.dir); err == nil && fi.IsDir() {
			ws.DirExists = true
		}
		if at, ok := tm.sessions[w.session]; ok {
			ws.TmuxAlive = true
			if !at.IsZero() {
				t := at
				ws.LastActivity = &t
			}
			ws.AgentCommand = tm.agentCmd[w.session]
			ws.AgentReady = agentReady(ws.AgentCommand)
		}
		out = append(out, ws)
	}
	return out
}

// ---- agcmd eng runs (read) ----

var runIDPattern = regexp.MustCompile(`^ENG-[0-9]{8}-[0-9]{3,}$`)

type runFile struct {
	ID        string    `json:"id"`
	Task      string    `json:"task"`
	Workspace string    `json:"workspace"`
	Session   string    `json:"session"`
	Status    string    `json:"status"`
	CreatedAt string    `json:"created_at"`
	UpdatedAt string    `json:"updated_at"`
	Decision  *Decision `json:"decision"`
}

func (c *Collector) readRuns(tm tmuxState) []Run {
	files, _ := filepath.Glob(filepath.Join(c.RunsDir, "ENG-*.json"))
	var out []Run
	for _, p := range files {
		rf, err := readRunFile(p)
		if err != nil || rf.Status == "ARCHIVED" {
			continue
		}
		_, alive := tm.sessions[rf.Session]
		out = append(out, Run{
			ID: rf.ID, Task: truncateRunes(rf.Task, 600), Workspace: rf.Workspace, TmuxSession: rf.Session,
			Status: rf.Status, CreatedAt: rf.CreatedAt, UpdatedAt: rf.UpdatedAt, Decision: rf.Decision,
			TmuxAlive: alive, Lost: rf.Status == "RUNNING" && !alive,
		})
	}
	return out
}

func readRunFile(p string) (runFile, error) {
	var rf runFile
	b, err := os.ReadFile(p)
	if err != nil {
		return rf, err
	}
	err = jsonUnmarshal(b, &rf)
	return rf, err
}

// RunLog returns the last n lines of a run's log (agent-written notes).
func (c *Collector) RunLog(id string, n int) ([]string, error) {
	if !runIDPattern.MatchString(id) {
		return nil, ErrBadRequest("รหัส run ไม่ถูกต้อง")
	}
	p := filepath.Join(c.RunsDir, id+".log")
	fi, err := os.Stat(p)
	if err != nil {
		return nil, ErrNotFound("ไม่พบ run นี้")
	}
	var lines []string
	for _, l := range readTail(p, fi.Size(), 64<<10) {
		if s := strings.TrimRight(string(l), "\r"); s != "" {
			lines = append(lines, truncateRunes(s, 500))
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// ---- actions (write, via agcmd only) ----

// APIError carries an HTTP status for the handler layer.
type APIError struct {
	Status int
	Code   string
	Msg    string
}

func (e *APIError) Error() string { return e.Msg }

// ErrBadRequest is a 400.
func ErrBadRequest(msg string) error { return &APIError{400, "AIAGENT_BAD_REQUEST", msg} }

// ErrNotFound is a 404.
func ErrNotFound(msg string) error { return &APIError{404, "AIAGENT_NOT_FOUND", msg} }

// ErrConflict is a 409 (target not in a state that can accept the action).
func ErrConflict(msg string) error { return &APIError{409, "AIAGENT_CONFLICT", msg} }

const maxTextRunes = 20000 // messages are pasted as one bracketed paste (relay.go), so long ones arrive whole

// engReserved are words `agcmd eng` would treat as a subcommand, not task text.
var engReserved = map[string]bool{
	"status": true, "inbox": true, "open": true, "watch": true, "answer": true, "decision": true,
	"note": true, "set-status": true, "pause": true, "resume": true, "approve": true, "abort": true,
	"archive": true, "cleanup": true, "diff": true, "exec": true, "wait": true, "help": true,
}

// cleanText normalises operator text that ends up as a command argument:
// cleanProse, and no leading '-'.
func cleanText(s string) (string, error) {
	s, err := cleanProse(s)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(s, "-") {
		return "", ErrBadRequest("ข้อความต้องไม่ขึ้นต้นด้วย '-'")
	}
	return s, nil
}

// cleanProse normalises text a person typed: CRLF→LF, control characters
// other than newline/tab removed, trimmed, 1..maxTextRunes runes.
func cleanProse(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrBadRequest("ข้อความต้องเป็น UTF-8 ที่ถูกต้อง")
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 {
		return "", ErrBadRequest("ต้องใส่ข้อความ")
	}
	if n > maxTextRunes {
		return "", ErrBadRequest(fmt.Sprintf("ข้อความยาวเกิน %d ตัวอักษร", maxTextRunes))
	}
	return s, nil
}

func (c *Collector) requireAgentReady(ctx context.Context, session string) error {
	tm := c.readTmux(ctx)
	if _, ok := tm.sessions[session]; !ok {
		return ErrConflict("tmux session " + session + " ไม่ได้รันอยู่ ให้เปิด agent ก่อน (agcmd start)")
	}
	if cmd := tm.agentCmd[session]; !agentReady(cmd) {
		return ErrConflict("หน้าต่าง agent ของ " + session + " กำลังรัน " + cmd + " ซึ่งไม่ใช่ CLI ของ AI agent จึงไม่พิมพ์เข้าไป")
	}
	return nil
}

// Exit codes by which agcmd tells the service why a message was not sent.
const (
	ExitNotSubmitted = 3
	ExitDialog       = 4
	// ExitTypedIntoDialog: the text went into a question that opened as it
	// was typed, and could not be taken out (ErrTypedIntoDialog).
	ExitTypedIntoDialog = 5
	// ExitMayArrive: the text was typed and the CLI had shown nothing of it
	// when the wait ended, but a busy CLI takes a paste late (MayArrive).
	ExitMayArrive = 6
)

// The messages of a "/command" refused because of the CLI's command menu. The
// web translates them whole (web/i18n*.js), so they hold no names or numbers.
const (
	msgSlashUnconfirmed = "เมนูคำสั่ง (/) ของ agent แสดงอยู่และยืนยันไม่ได้ว่าช่องพิมพ์เป็นคำสั่งที่ส่ง จึงลบออกและยังไม่ได้ส่ง ลองส่งคำสั่งเดิมอีกครั้ง"
	msgSlashAmbiguous   = "เมนูคำสั่ง (/) ของ agent จะรันคำสั่งอื่นแทนที่พิมพ์ (เช่น /do จะกลายเป็น /done) จึงลบออกและยังไม่ได้ส่ง ส่งชื่อคำสั่งให้เต็มอีกครั้ง"
)

// msgMayArrive is the refusal when the paste may still arrive: it must not
// invite an immediate resend, which would type the message a second time. The
// web translates it whole (web/i18n*.js).
const msgMayArrive = "agent ยังไม่แสดงข้อความที่ส่งไป อาจกำลังทำงานหนักหรือตอบช้า ข้อความอาจยังมาถึงทีหลัง ให้ดูใน session ว่าข้อความมาแล้วหรือยังก่อนส่งซ้ำ"

func errMayArrive() error {
	return &APIError{statusShown, "AIAGENT_NOT_SUBMITTED", msgMayArrive}
}

func errNotSubmitted() error {
	return &APIError{statusShown, "AIAGENT_NOT_SUBMITTED", "พิมพ์ข้อความแล้วแต่ agent ยังไม่รับ — ข้อความอาจค้างในช่องพิมพ์ของ agent ลองกดส่งข้อความเดิมอีกครั้ง"}
}

// errNotSubmittedFor is errNotSubmitted, or, when the box held other text and
// was cleared, the error that says so: nothing is left to resend by hand.
func errNotSubmittedFor(e *ErrNotSubmitted) error {
	if e != nil && e.MayArrive {
		return errMayArrive()
	}
	if e != nil && e.Cleared && e.Slash == slashAmbiguous {
		return &APIError{statusShown, "AIAGENT_SLASH_AMBIGUOUS", msgSlashAmbiguous}
	}
	if e != nil && e.Cleared && e.Slash != "" {
		return &APIError{statusShown, "AIAGENT_SLASH_UNCONFIRMED", msgSlashUnconfirmed}
	}
	if e != nil && e.Cleared {
		return &APIError{statusShown, "AIAGENT_NOT_SUBMITTED", "ข้อความในช่องพิมพ์ของ agent ไม่ครบหรือไม่ตรงกับที่ส่ง จึงลบออกและยังไม่ได้ส่ง ลองส่งข้อความเดิมอีกครั้ง"}
	}
	return errNotSubmitted()
}

func typedIntoDialogError() *APIError {
	return &APIError{409, "AIAGENT_TYPED_INTO_DIALOG", "agent เปิดคำถามขึ้นมาตอนที่กำลังพิมพ์ข้อความ ข้อความจึงไปอยู่ในช่อง \"Type something\" ของคำถามนั้นและลบออกเองไม่ได้ " +
		"ให้เปิดเทอร์มินัลของ agent ลบข้อความในช่องนั้น (ctrl+e แล้ว ctrl+u) แล้วตอบคำถาม ข้อความนี้จะไม่ถูกส่งซ้ำ"}
}

func (c *Collector) agcmd(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := c.Runner.Run(ctx, c.AgcmdPath, args...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			switch ee.ExitCode() {
			case ExitNotSubmitted:
				return text, errNotSubmitted()
			case ExitMayArrive:
				return text, errMayArrive()
			case ExitDialog:
				return text, &APIError{409, "AIAGENT_DIALOG", "agent กำลังแสดงคำถามอยู่ ถ้าพิมพ์จะกลายเป็นคำตอบ — ตอบคำถามนั้นก่อนแล้วส่งใหม่"}
			case ExitTypedIntoDialog:
				return text, typedIntoDialogError()
			}
		}
		if errors.As(err, &ee) || text != "" {
			return text, &APIError{statusShown, "AGCMD_BIN_FAILED", "agcmd ทำงานไม่สำเร็จ: " + truncateRunes(text, 300)}
		}
		return text, &APIError{statusShown, "AGCMD_BIN_FAILED", "agcmd ทำงานไม่สำเร็จ: " + err.Error()}
	}
	return text, nil
}

var createdRunPattern = regexp.MustCompile(`(ENG-[0-9]{8}-[0-9]{3,})\s+RUNNING`)

// Mission creates a tracked agcmd eng run in a workspace.
func (c *Collector) Mission(ctx context.Context, workspace, task string) (string, error) {
	w, ok := c.lookupWorkspace(workspace)
	if !ok {
		return "", ErrBadRequest("ไม่รู้จัก workspace นี้")
	}
	if w.protected {
		return "", ErrConflict("workspace นั้นเป็นของ admin จึงไม่ส่งงานเข้าไป")
	}
	task, err := cleanText(task)
	if err != nil {
		return "", err
	}
	if engReserved[strings.ToLower(task)] {
		return "", ErrBadRequest("ข้อความงานตรงกับคำสงวนของ agcmd ให้เขียนงานเป็นประโยค")
	}
	defer c.lockSend("ws:" + w.session)()
	if err := c.requireAgentReady(ctx, w.session); err != nil {
		return "", err
	}
	out, err := c.agcmd(ctx, "eng", task, w.name)
	if err != nil {
		return "", err
	}
	if m := createdRunPattern.FindStringSubmatch(out); m != nil {
		return m[1], nil
	}
	return "", nil
}

// Message types a free-form message into a workspace's running agent.
func (c *Collector) Message(ctx context.Context, workspace, message string) error {
	w, ok := c.lookupWorkspace(workspace)
	if !ok {
		return ErrBadRequest("ไม่รู้จัก workspace นี้")
	}
	message, err := cleanText(message)
	if err != nil {
		return err
	}
	defer c.lockSend("ws:" + w.session)()
	if err := c.requireAgentReady(ctx, w.session); err != nil {
		return err
	}
	out, err := c.agcmd(ctx, "dispatch", w.name, message)
	noteClearedDraft(ctx, clearedDraftFrom(out))
	return err
}

// lockSend serialises everything typed into one tmux target — the API, the
// outbox, the model policy, idle ideas, review replies — so two messages
// cannot interleave between one's text and its Enter. It returns the unlock.
func (c *Collector) lockSend(key string) func() {
	v, _ := c.sendLocks.LoadOrStore(key, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

// tryLockSend is lockSend for a caller that must not wait (the snapshot): it
// reports false, holding nothing, while someone else has the target.
func (c *Collector) tryLockSend(key string) (func(), bool) {
	v, _ := c.sendLocks.LoadOrStore(key, &sync.Mutex{})
	m := v.(*sync.Mutex)
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
}

func (c *Collector) loadRun(id string) (runFile, error) {
	if !runIDPattern.MatchString(id) {
		return runFile{}, ErrBadRequest("รหัส run ไม่ถูกต้อง")
	}
	rf, err := readRunFile(filepath.Join(c.RunsDir, id+".json"))
	if err != nil {
		return rf, ErrNotFound("ไม่พบ run นี้")
	}
	return rf, nil
}

// Answer replies to a run waiting for a decision.
func (c *Collector) Answer(ctx context.Context, id, answer string) error {
	rf, err := c.loadRun(id)
	if err != nil {
		return err
	}
	if rf.Status != "WAITING_DECISION" {
		return ErrConflict("run is " + rf.Status + " ไม่ได้รอการตัดสินใจ")
	}
	answer, err = cleanText(answer)
	if err != nil {
		return err
	}
	if err := c.requireAgentReady(ctx, rf.Session); err != nil {
		return err
	}
	_, err = c.agcmd(ctx, "eng", "answer", id, answer)
	return err
}

// SetRunStatus records approve (→READY) or abort (→ABORTED) on a run. It
// changes agcmd bookkeeping only; it does not merge, deploy or kill anything.
func (c *Collector) SetRunStatus(ctx context.Context, id, action string) error {
	rf, err := c.loadRun(id)
	if err != nil {
		return err
	}
	switch action {
	case "approve", "abort":
	default:
		return ErrBadRequest("ไม่รู้จักคำสั่งนี้")
	}
	switch rf.Status {
	case "DONE", "ABORTED", "ARCHIVED":
		return ErrConflict("run นี้เป็น " + rf.Status)
	}
	_, err = c.agcmd(ctx, "eng", action, id)
	return err
}

var shortIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// Stop stops one live agent through its supported path only (see
// decideStop). The decision is re-made on a fresh snapshot, never trusted
// from the browser.
func (c *Collector) Stop(ctx context.Context, sessionID string) (string, error) {
	c.invalidate()
	snap := c.Snapshot(ctx)
	var target *Session
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == sessionID {
			target = &snap.Sessions[i]
		}
	}
	if target == nil || !target.Live {
		return "", ErrNotFound("ไม่พบ session ที่เปิดอยู่ด้วยรหัสนี้")
	}
	switch target.StopVia {
	case "managedStop":
		return "tmux kill-session " + target.managedTmux, c.stopManaged(ctx, target.managedTmux)
	case "agcmdRestart":
		_, err := c.agcmd(ctx, "restart", target.inPane)
		return "agcmd restart " + target.inPane, err
	case "claudeStop":
		short := target.SessionID
		if len(short) > 8 {
			short = short[:8]
		}
		if !shortIDPattern.MatchString(short) {
			return "", ErrConflict("รูปแบบรหัส session ไม่ถูกต้อง")
		}
		for _, o := range snap.Sessions {
			if o.Live && o.SessionID != target.SessionID && strings.HasPrefix(o.SessionID, short) {
				return "", ErrConflict("รหัสย่อ " + short + " ซ้ำกับ session อื่น ให้หยุดจากเทอร์มินัล")
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := c.Runner.Run(cctx, c.ClaudeBin(), "stop", short)
		if err != nil {
			return "", &APIError{statusShown, "AIAGENT_STOP_FAILED", "claude stop ไม่สำเร็จ: " + truncateRunes(strings.TrimSpace(string(out)), 300)}
		}
		return "claude stop " + short, nil
	}
	return "", ErrConflict(target.StopBlocked)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// RunIn runs a process in dir with stdin (never through a shell).
func (ExecRunner) RunIn(ctx context.Context, dir, stdin, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=dumb")
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if len(out) > 64<<10 {
		out = out[:64<<10]
	}
	return out, err
}

type dirRunner interface {
	RunIn(ctx context.Context, dir, stdin, name string, args ...string) ([]byte, error)
}

func (c *Collector) runIn(ctx context.Context, dir, stdin, name string, args ...string) (string, error) {
	r, ok := c.Runner.(dirRunner)
	if !ok {
		return "", errors.New("runner cannot run in a directory")
	}
	b, err := r.RunIn(ctx, dir, stdin, name, args...)
	return string(b), err
}
