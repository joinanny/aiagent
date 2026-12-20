// internal/world/delegations.go
//
// Delegations: one session handing a task to another through the aiagent MCP
// tools (agentmcp.go), and the answer finding its way back. The routes below
// are what a local `aiagent mcp` process calls. Like the channel routes they
// are not behind the web token: the caller proves itself with the MCP key, a
// file only this OS user can read, and names its own process id. The service
// then finds the session that process belongs to (a live session whose agent
// process is an ancestor of it); that session, never a name the agent passes,
// is the caller.
//
// Rules, all enforced here:
//
//   - Only this instance's own sessions are seen, so a call never crosses OS
//     users (a room has its own instance; rooms do not get the tools yet).
//
//   - A session a user may command (not protected) never sees, messages or
//     wakes a protected (admin-only) session. An admin-only session may hand
//     work to any session of its instance.
//
//   - Every task sent, every answer passed back and every wake is audited and
//     rate-limited like a web message (sessionMessage).
//
//   - Only the session a task was handed to may answer it or file a review
//     for it; only the two sessions of a task may read it.
//
//     POST /aiagent/mcp/whoami    → {sessionId, name, runtime, cwd}
//     POST /aiagent/mcp/sessions  → {sessions}
//     POST /aiagent/mcp/delegate  {session, task, attachments} → Delegation
//     POST /aiagent/mcp/review    {reviewId, taskId, files} → Delegation | {}
//     POST /aiagent/mcp/result    {taskId, wait} → Delegation
//     POST /aiagent/mcp/report    {taskId, text, files} → Delegation
package world

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/hotkhwan/aiagent/internal/audit"
)

// Headers an `aiagent mcp` process sends. The key is never logged.
const (
	AgentMCPKeyHeader = "X-Aiagent-Mcp-Key"
	AgentMCPPidHeader = "X-Aiagent-Mcp-Pid"
	agentMCPKeyFile   = "mcp.key"
	delegationsFile   = "delegations.json"
	delegationsKeep   = 30 * 24 * time.Hour
	delegationsMax    = 300
	delegationTaskMax = 8000
)

// Delegation is one task handed from one session to another.
type Delegation struct {
	ID       string `json:"taskId"`
	From     string `json:"from"`
	FromName string `json:"fromName"`
	To       string `json:"to"`
	ToName   string `json:"toName"`
	// FromPid and ToPid are the two sessions' agent processes. A session's
	// id can change while it runs (a new Codex session is named by its
	// process until its conversation file exists; /clear), the process not.
	FromPid int `json:"fromPid,omitempty"`
	ToPid   int `json:"toPid,omitempty"`
	// ToTmux is the tmux session of a worker delegate opened itself: its id
	// is the spawn's "ws-…" until its CLI names it, and no pid is known yet.
	ToTmux string `json:"toTmux,omitempty"`
	// Opened: delegate opened the worker for this task (a child session).
	Opened      bool               `json:"opened,omitempty"`
	Task        string             `json:"task"`
	Attachments []string           `json:"attachments,omitempty"`
	Status      string             `json:"status"` // sent | in_review | revise | approved | done | failed
	Reviews     []DelegationReview `json:"reviews,omitempty"`
	Files       []string           `json:"files,omitempty"`
	Result      string             `json:"result,omitempty"`
	Note        string             `json:"note,omitempty"`
	// MessageID is the task's message to the worker (sent.go), followed with
	// GET /sessions/:to/sent; MessageStatus and Position are as it was sent.
	// Set in delegate's answer only, not kept in delegations.json.
	MessageID     string    `json:"messageId,omitempty"`
	MessageStatus string    `json:"messageStatus,omitempty"`
	Position      int       `json:"position,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// DelegationReview is one review round of a task.
type DelegationReview struct {
	ReviewID string   `json:"reviewId"`
	Title    string   `json:"title,omitempty"`
	Files    []string `json:"files,omitempty"`
	Status   string   `json:"status"` // open | approved | revise
}

// isWorker: caller is the session the task was handed to.
func (d *Delegation) isWorker(caller *Session) bool {
	return sameParty(caller, d.To, d.ToPid) || (d.ToTmux != "" && caller.managedTmux == d.ToTmux)
}

// isAsker: caller is the session that handed the task over.
func (d *Delegation) isAsker(caller *Session) bool { return sameParty(caller, d.From, d.FromPid) }

func sameParty(caller *Session, id string, pid int) bool {
	return caller.SessionID == id || (pid > 1 && caller.Live && caller.Pid == pid)
}

func (d *Delegation) active() bool {
	return d.Status == "sent" || d.Status == "in_review" || d.Status == "revise"
}

var errAlreadyTold = errors.New("already told")

var delegationIDRE = regexp.MustCompile(`^t[0-9a-f]{12}$`)

// agentMCP is the service's side of the MCP tools.
type agentMCP struct {
	key    [32]byte
	mu     sync.Mutex // the delegations file
	change chan struct{}
	wg     sync.WaitGroup // notifications in flight; tests wait on it
}

// AgentMCPKeyPath is where serve keeps the MCP key.
func AgentMCPKeyPath(stateDir string) string { return filepath.Join(stateDir, agentMCPKeyFile) }

// WriteAgentMCPKey makes a fresh MCP key only this user can read.
func WriteAgentMCPKey(stateDir string) (string, error) {
	return writeKeyFile(stateDir, agentMCPKeyFile)
}

// ReadAgentMCPKey reads the key, refusing a file others can read.
func ReadAgentMCPKey(stateDir string) (string, error) {
	fi, err := os.Stat(AgentMCPKeyPath(stateDir))
	if err != nil {
		return "", errors.New("the aiagent service is not running here (no MCP key)")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", errors.New("the MCP key file is readable by other users; refusing to use it")
	}
	b, err := os.ReadFile(AgentMCPKeyPath(stateDir))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// EnableAgentMCP turns the routes on with key; an empty key leaves them off.
func (s *Service) EnableAgentMCP(key string) {
	if key == "" {
		s.mcp = nil
		return
	}
	m := &agentMCP{change: make(chan struct{})}
	m.key = sha256Sum(key)
	s.mcp = m
}

func (s *Service) mountAgentMCP(app *fiber.App) {
	app.Post("/aiagent/mcp/whoami", s.mcpGate(s.handleMCPWhoami))
	app.Post("/aiagent/mcp/sessions", s.mcpGate(s.handleMCPSessions))
	app.Post("/aiagent/mcp/delegate", s.mcpGate(s.handleMCPDelegate))
	app.Post("/aiagent/mcp/review", s.mcpGate(s.handleMCPReview))
	app.Post("/aiagent/mcp/result", s.mcpGate(s.handleMCPResult))
	app.Post("/aiagent/mcp/report", s.mcpGate(s.handleMCPReport))
	app.Post("/aiagent/mcp/handback/add", s.mcpGate(s.handleMCPHandbackAdd))
	app.Post("/aiagent/mcp/handback/list", s.mcpGate(s.handleMCPHandbackList))
}

// mcpGate hides the routes unless the tools are on and the caller is a direct
// loopback client with the key, then finds the calling session.
func (s *Service) mcpGate(h func(fiber.Ctx, *Session) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		m := s.mcp
		if m == nil || !s.Store.Enabled() || !directLoopback(c) {
			return hidden(c)
		}
		c.Set("Cache-Control", "no-store")
		now := time.Now()
		ip := clientAddr(c)
		if s.tooManyFailures(ip, now) {
			return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_LOCKED", "too many wrong keys; wait a little"))
		}
		if !sameSecret(m.key, c.Get(AgentMCPKeyHeader)) {
			s.recordFailure(ip, now)
			return s.fail(c, &APIError{401, "AIAGENT_MCP_AUTH", "the MCP key is not valid"})
		}
		var pid int
		if _, err := fmt.Sscanf(c.Get(AgentMCPPidHeader), "%d", &pid); err != nil || pid <= 1 {
			return s.fail(c, ErrBadRequest("the MCP process did not say its process id"))
		}
		caller, err := s.mcpCaller(c.Context(), pid)
		if err != nil {
			return s.fail(c, err)
		}
		return h(c, caller)
	}
}

// mcpCaller is the live session whose agent process started pid: the nearest
// ancestor of pid that is a session's process.
func (s *Service) mcpCaller(ctx context.Context, pid int) (*Session, error) {
	if s.mcpCallerFor != nil {
		return s.mcpCallerFor(ctx, pid)
	}
	t := s.Collector.readProcTable(ctx)
	if _, ok := t[pid]; !ok {
		return nil, &APIError{403, "AIAGENT_MCP_CALLER", "this process is not running on this machine"}
	}
	snap := s.Collector.Snapshot(ctx)
	var best *Session
	bestDepth := 99
	for i := range snap.Sessions {
		ss := &snap.Sessions[i]
		if !ss.Live || ss.Pid <= 1 {
			continue
		}
		p := pid
		for d := 0; d < 16 && p > 1; d++ {
			if p == ss.Pid {
				if d < bestDepth {
					best, bestDepth = ss, d
				}
				break
			}
			p = t.parent(p)
		}
	}
	if best == nil {
		return nil, &APIError{403, "AIAGENT_MCP_CALLER", "these tools work only inside an agent session AI Agent World lists"}
	}
	cp := *best
	return &cp, nil
}

func sessionLabel(ss *Session) string {
	if n := strings.TrimSpace(ss.DisplayName); n != "" {
		return n
	}
	return shortID(ss.SessionID)
}

func agentOf(ss *Session) string {
	switch ss.RuntimeType {
	case "codexCli":
		return "codex"
	case "claudeCode":
		return "claude"
	case "":
		return "agent"
	}
	return ss.RuntimeType
}

// mcpPeers are the sessions caller may see and hand work to.
func (s *Service) mcpPeers(ctx context.Context, caller *Session) []Session {
	snap := s.Collector.Snapshot(ctx)
	prot := s.protectionsFor(snap.Sessions)
	admin := prot.covers(caller.SessionID)
	var out []Session
	for _, ss := range snap.Sessions {
		if ss.SessionID == caller.SessionID || (!admin && prot.covers(ss.SessionID)) {
			continue
		}
		if !ss.Live && !ss.reachable() && !ss.Resumable {
			continue
		}
		out = append(out, ss)
	}
	return out
}

func (s *Service) peerOf(ss Session, ov map[string]capOverride) PeerSession {
	state := ss.Status
	if !ss.Live {
		state = "finished"
	}
	return PeerSession{ID: ss.SessionID, Name: sessionLabel(&ss), Agent: agentOf(&ss), State: state,
		Folder: filepath.Base(ss.Cwd), CanTake: ss.reachable() || ss.Resumable, Capabilities: s.capsFor(&ss, ov)}
}

// findPeer picks the target by id, unique id prefix, name, or unique part of a name.
func findPeer(peers []Session, want string) (*Session, error) {
	want = strings.TrimSpace(want)
	lw := strings.ToLower(want)
	pick := func(match func(*Session) bool) ([]*Session, bool) {
		var hits []*Session
		for i := range peers {
			if match(&peers[i]) {
				hits = append(hits, &peers[i])
			}
		}
		return hits, len(hits) > 0
	}
	steps := []func(*Session) bool{
		func(ss *Session) bool { return ss.SessionID == want },
		func(ss *Session) bool { return len(want) >= 4 && strings.HasPrefix(ss.SessionID, want) },
		func(ss *Session) bool { return strings.ToLower(sessionLabel(ss)) == lw },
		func(ss *Session) bool { return lw != "" && strings.Contains(strings.ToLower(sessionLabel(ss)), lw) },
	}
	for _, m := range steps {
		if hits, ok := pick(m); ok {
			if len(hits) > 1 {
				names := make([]string, 0, len(hits))
				for _, h := range hits {
					names = append(names, fmt.Sprintf("%q (%s)", sessionLabel(h), h.SessionID))
				}
				return nil, ErrConflict("more than one session matches " + want + ": " + strings.Join(names, ", ") + "; pass the id")
			}
			return hits[0], nil
		}
	}
	return nil, ErrNotFound("no session you may hand work to matches " + want + " (list_sessions shows them)")
}

// ---------- store ----------

func (s *Service) delegationsPath() string { return filepath.Join(s.Store.dir, delegationsFile) }

func (s *Service) loadDelegations() []Delegation {
	var list []Delegation
	b, err := os.ReadFile(s.delegationsPath())
	if err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

func (s *Service) saveDelegations(list []Delegation) error {
	cut := time.Now().Add(-delegationsKeep)
	kept := list[:0]
	for _, d := range list {
		if d.UpdatedAt.After(cut) {
			kept = append(kept, d)
		}
	}
	if len(kept) > delegationsMax {
		kept = kept[len(kept)-delegationsMax:]
	}
	b, _ := json.MarshalIndent(kept, "", "  ")
	tmp := s.delegationsPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.delegationsPath())
}

// updateDelegation changes one task under the lock and wakes waiting readers.
func (s *Service) updateDelegation(match func(*Delegation) bool, fn func(*Delegation) error) (Delegation, error) {
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	list := s.loadDelegations()
	for i := range list {
		if !match(&list[i]) {
			continue
		}
		if err := fn(&list[i]); err != nil {
			return Delegation{}, err
		}
		list[i].UpdatedAt = time.Now().UTC()
		if err := s.saveDelegations(list); err != nil {
			return Delegation{}, err
		}
		close(s.mcp.change)
		s.mcp.change = make(chan struct{})
		return list[i], nil
	}
	return Delegation{}, ErrNotFound("no such task")
}

func (s *Service) addDelegation(d Delegation) error {
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	return s.saveDelegations(append(s.loadDelegations(), d))
}

func (s *Service) delegation(id string) (Delegation, <-chan struct{}, bool) {
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	for _, d := range s.loadDelegations() {
		if d.ID == id {
			return d, s.mcp.change, true
		}
	}
	return Delegation{}, s.mcp.change, false
}

// ---------- sending ----------

func mcpIdentity(sid string) Identity { return Identity{Role: RoleUser, UserID: "mcp:" + sid} }

func mcpSubject(sid string) string { return "session:" + shortID(sid) }

// agentSend types text into sid as a message from another session. A
// finished session is woken first, never a protected one; a busy one gets it
// from the outbox. The wake is audited like the web's.
func (s *Service) agentSend(ctx context.Context, by, sid, text, origin string) (sendOutcome, error) {
	if s.agentSendFn != nil {
		via, err := s.agentSendFn(ctx, sid, text, origin)
		return sendOutcome{SessionID: sid, Via: via, Queued: via == "queued"}, err
	}
	if s.Collector.wakeNeeded(ctx, sid) {
		if s.protections(ctx).covers(sid) {
			return sendOutcome{}, ErrConflict("that session is pinned to the admin and is not running; it is never woken by another session")
		}
		if !s.allowWake(mcpIdentity(by), time.Now()) {
			return sendOutcome{}, &APIError{429, "AIAGENT_SLOW_DOWN", "3 wakes a minute at most; try again shortly"}
		}
		sub, ph := mcpSubject(by), paramsHash(sid)
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: "aiagent.sessionWake", AdminSub: sub, ParamsHash: ph}); err != nil {
			return sendOutcome{}, &APIError{500, "AIAGENT_AUDIT_FAILED", "could not write the audit log, so nothing was sent"}
		}
		_, err := s.Collector.WakeSession(ctx, sid)
		rec := audit.Record{Event: "result", RPC: "aiagent.sessionWake", AdminSub: sub, ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", err.Error()
		}
		_ = s.Auditor.Write(rec)
		if err != nil {
			return sendOutcome{}, err
		}
	}
	// not awaited: the delegating agent's call answers at once, and the
	// sent tick follows the message from there
	return s.sendTracked(ctx, outgoing{SessionID: sid, Text: text, Sender: "mcp:" + by, Origin: origin, Source: SourceDelegation},
		func(ctx context.Context) (string, string, error) {
			via, err := s.Collector.SendToSession(ctx, sid, text)
			return sid, via, err
		})
}

// mcpAudited runs one write of a session's, with its audit records and the
// one-write-a-second limit every identity has. An audit failure aborts it.
func (s *Service) mcpAudited(caller *Session, rpc string, params []string, fn func() error) error {
	if !s.allowWrite(mcpIdentity(caller.SessionID), time.Now()) {
		return &APIError{429, "AIAGENT_SLOW_DOWN", "one write a second; try again"}
	}
	sub, ph := mcpSubject(caller.SessionID), paramsHash(params...)
	if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: sub, ParamsHash: ph}); err != nil {
		return &APIError{500, "AIAGENT_AUDIT_FAILED", "could not write the audit log, so nothing was done"}
	}
	err := fn()
	rec := audit.Record{Event: "result", RPC: rpc, AdminSub: sub, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = s.Auditor.Write(rec)
	if err == nil {
		s.Collector.invalidate()
	}
	return err
}

// notify passes word of a task back to the session that asked, in the
// background, audited. It never blocks the caller's answer.
func (s *Service) notifyRequester(d Delegation, text string) {
	s.mcp.wg.Add(1)
	go func() {
		defer s.mcp.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		sub, ph := mcpSubject(d.To), paramsHash(d.From, text)
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: "aiagent.mcpNotify", AdminSub: sub, ParamsHash: ph}); err != nil {
			log.Printf("delegations: %s: no audit, so %s was not told: %v", d.ID, shortID(d.From), err)
			return
		}
		_, err := s.agentSend(ctx, d.To, s.currentID(ctx, d.From, d.FromPid), text, "")
		rec := audit.Record{Event: "result", RPC: "aiagent.mcpNotify", AdminSub: sub, ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", err.Error()
			log.Printf("delegations: %s: could not tell %s: %v", d.ID, shortID(d.From), err)
		}
		_ = s.Auditor.Write(rec)
	}()
}

func taskHead(d Delegation) string { return "[aiagent · task " + d.ID + "]" }

func delegateMessage(d Delegation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[aiagent · task %s · from %q]\n%s\n", d.ID, d.FromName, d.Task)
	if len(d.Attachments) > 0 {
		b.WriteString("\nAttached files:\n")
		for _, a := range d.Attachments {
			b.WriteString("- " + a + "\n")
		}
	}
	fmt.Fprintf(&b, "\nWhen done: pictures or a page to check → aiagent tool file_review with task_id %q (one picture per file; the person marks each pass or needs fix). "+
		"Anything else → report_result with task_id %q. On a needs-fix verdict, fix it and call file_review again with the same task_id. "+
		"Without the aiagent tools, file the page with `aiagent review` instead.", d.ID, d.ID)
	return b.String()
}

func fileList(files []string) string {
	var b strings.Builder
	for _, f := range files {
		b.WriteString("\n- " + f)
	}
	return b.String()
}

// ---------- handlers ----------

func (s *Service) handleMCPWhoami(c fiber.Ctx, caller *Session) error {
	return c.JSON(okEnv(fiber.Map{"sessionId": caller.SessionID, "name": sessionLabel(caller), "runtime": caller.RuntimeType, "cwd": caller.Cwd}))
}

func (s *Service) handleMCPSessions(c fiber.Ctx, caller *Session) error {
	out := []PeerSession{}
	ov := s.capOverrides()
	for _, ss := range s.mcpPeers(c.Context(), caller) {
		out = append(out, s.peerOf(ss, ov))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CanTake && !out[j].CanTake })
	return c.JSON(okEnv(fiber.Map{"sessions": out}))
}

func (s *Service) handleMCPDelegate(c fiber.Ctx, caller *Session) error {
	var b struct {
		Session     string      `json:"session"`
		Task        string      `json:"task"`
		Attachments []string    `json:"attachments"`
		NewSession  *NewSession `json:"newSession"`
		Needs       []string    `json:"needs"`
	}
	if err := c.Bind().Body(&b); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"session", "task"}`))
	}
	task, err := cleanProse(b.Task)
	if err != nil {
		return s.fail(c, err)
	}
	if len([]rune(task)) > delegationTaskMax {
		return s.fail(c, ErrBadRequest(fmt.Sprintf("the task is longer than %d characters; put the detail in a file and attach it", delegationTaskMax)))
	}
	if len(b.Attachments) > 10 {
		return s.fail(c, ErrBadRequest("10 attachments at most"))
	}
	for _, a := range b.Attachments {
		if !filepath.IsAbs(a) || strings.ContainsAny(a, "\n\r\x00") || len(a) > 1024 {
			return s.fail(c, ErrBadRequest("attachments are absolute file paths"))
		}
	}
	needs, err := cleanNeeds(b.Needs)
	if err != nil {
		return s.fail(c, err)
	}
	if b.NewSession != nil {
		if rt := spawnRuntime(b.NewSession.Agent); len(needs) > 0 && rt != "" {
			// the new session's CLI is known now: check it before opening
			if miss := missingCaps(applyCaps(baseCaps(rt), s.capOverrides()[s.roomOf(caller)]), needs); len(miss) > 0 {
				return s.fail(c, ErrConflict("a "+b.NewSession.Agent+" session lacks "+strings.Join(miss, ", ")))
			}
		}
		return s.delegateToNewSession(c, caller, task, b.Attachments, *b.NewSession)
	}
	peers := s.mcpPeers(c.Context(), caller)
	var target *Session
	if strings.TrimSpace(b.Session) == "" && len(needs) > 0 {
		target, err = s.pickByNeeds(peers, needs)
	} else {
		target, err = findPeer(peers, b.Session)
		if err == nil && len(needs) > 0 {
			if miss := missingCaps(s.capsFor(target, s.capOverrides()), needs); len(miss) > 0 {
				err = ErrConflict(sessionLabel(target) + " lacks " + strings.Join(miss, ", ") + "; list_sessions shows each session's capabilities")
			}
		}
	}
	if err != nil {
		return s.fail(c, err)
	}
	if !target.reachable() && !target.Resumable {
		return s.fail(c, ErrConflict(sessionLabel(target)+" cannot take a message now: "+target.MessageBlocked))
	}
	idHex, _ := randomHex(6)
	now := time.Now().UTC()
	d := Delegation{ID: "t" + idHex, From: caller.SessionID, FromName: sessionLabel(caller), To: target.SessionID, ToName: sessionLabel(target),
		FromPid: caller.Pid, ToPid: target.Pid,
		Task: task, Attachments: b.Attachments, Status: "sent", CreatedAt: now, UpdatedAt: now}
	err = s.mcpAudited(caller, "aiagent.mcpDelegate", []string{target.SessionID, task}, func() error {
		if err := s.addDelegation(d); err != nil {
			return err
		}
		sent, err := s.agentSend(c.Context(), caller.SessionID, target.SessionID, delegateMessage(d), originPM)
		if err != nil {
			_, _ = s.updateDelegation(func(x *Delegation) bool { return x.ID == d.ID }, func(x *Delegation) error {
				x.Status, x.Note = "failed", "not sent: "+err.Error()
				return nil
			})
			return err
		}
		if sent.Queued {
			d.Note = "queued: the session is busy and gets it when it is free"
		}
		d.MessageID, d.MessageStatus, d.Position = sent.MessageID, sent.Status, sent.Position
		return nil
	})
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(d))
}

// NewSession is delegate's request to open a session for the task.
type NewSession struct {
	Agent     string `json:"agent"` // claude | codex | agy
	Workspace string `json:"workspace,omitempty"`
	Name      string `json:"name,omitempty"`
	Worktree  bool   `json:"worktree,omitempty"`
}

// delegateToNewSession opens a session for the task, with the task as its
// first message and the caller as its parent: it is folded under the caller
// (childsessions.go) and answers it like any worker.
func (s *Service) delegateToNewSession(c fiber.Ctx, caller *Session, task string, attachments []string, ns NewSession) error {
	prov, ok := normalizeSpawnProvider(ns.Agent)
	if !ok {
		return s.fail(c, ErrBadRequest("new_session.agent is claude, codex or agy"))
	}
	ctx := c.Context()
	role := RoleAdmin
	if !s.protections(ctx).covers(caller.SessionID) && s.hasUsers() {
		// a session a user may command opens what a user may open
		if !s.businessForUser(Identity{Role: RoleUser}).Allows(prov) {
			return s.fail(c, &APIError{403, "AIAGENT_ADMIN_ONLY", "opening a " + prov + " session is for the admin here"})
		}
		role = RoleUser
	}
	if !s.allowWake(mcpIdentity(caller.SessionID), time.Now()) {
		return s.fail(c, &APIError{429, "AIAGENT_SLOW_DOWN", "3 sessions opened or woken a minute at most; try again shortly"})
	}
	ws := strings.TrimSpace(ns.Workspace)
	if ws == "" {
		ws = caller.Workspace
	}
	idHex, _ := randomHex(6)
	now := time.Now().UTC()
	d := Delegation{ID: "t" + idHex, From: caller.SessionID, FromName: sessionLabel(caller), FromPid: caller.Pid,
		Task: task, Attachments: attachments, Status: "sent", Opened: true, CreatedAt: now, UpdatedAt: now}
	name := strings.TrimSpace(ns.Name)
	if name == "" {
		name = truncateRunes(task, 40)
	}
	worktree := ns.Worktree
	err := s.mcpAudited(caller, "aiagent.mcpDelegate", []string{"new:" + prov, ws, task}, func() error {
		res, err := s.Collector.CreateSession(ctx, CreateSessionRequest{Workspace: ws, Provider: prov, Name: name, Worktree: &worktree,
			Prompt: delegateMessage(d), Role: role, Parent: caller.SessionID})
		if err != nil {
			return err
		}
		d.To, d.ToName, d.ToTmux = res.SessionID, res.DisplayName, res.TmuxSession
		s.Collector.countOrigin(res.SessionID, originPM)
		return s.addDelegation(d)
	})
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(d))
}

// hasUsers reports a user token (or a user's phone) that can sign in: only
// then can a person other than the admin command an unprotected session.
func (s *Service) hasUsers() bool {
	st, err := s.Store.Load()
	if err != nil {
		return true // cannot tell: the stricter rule
	}
	for _, u := range st.Users {
		if u.Hash != "" {
			return true
		}
	}
	return false
}

// handleMCPReview links a review the caller filed to the task it answers and
// tells the session that asked.
func (s *Service) handleMCPReview(c fiber.Ctx, caller *Session) error {
	var b struct {
		ReviewID string   `json:"reviewId"`
		TaskID   string   `json:"taskId"`
		Files    []string `json:"files"`
	}
	if err := c.Bind().Body(&b); err != nil || !reviewIDRE.MatchString(b.ReviewID) {
		return s.fail(c, ErrBadRequest(`expected {"reviewId"}`))
	}
	r, err := s.Collector.review(b.ReviewID)
	if err != nil {
		return s.fail(c, err)
	}
	if r.SessionID != caller.SessionID {
		return s.fail(c, &APIError{403, "AIAGENT_MCP_NOT_YOURS", "that review was not filed by this session"})
	}
	var d Delegation
	err = s.mcpAudited(caller, "aiagent.mcpReview", []string{b.ReviewID, b.TaskID}, func() error {
		var lerr error
		d, lerr = s.linkReview(caller, b.TaskID, DelegationReview{ReviewID: r.ID, Title: r.Title, Files: b.Files, Status: "open"})
		return lerr
	})
	if err != nil {
		if ae, ok := err.(*APIError); ok && ae.Status == 404 && b.TaskID == "" {
			return c.JSON(okEnv(fiber.Map{"reviewId": r.ID}))
		}
		return s.fail(c, err)
	}
	s.notifyRequester(d, fmt.Sprintf("%s %s filed the work for review (round %d): %q. Tell the person it is ready on the Review page of the app, "+
		"where they mark each item pass or needs fix. Their verdict goes to %s by itself; this session is told the outcome.",
		taskHead(d), d.ToName, len(d.Reviews), r.Title, d.ToName))
	return c.JSON(okEnv(d))
}

// linkReview adds a review round to the worker's task: the one named, or its
// only open task when none is named.
func (s *Service) linkReview(worker *Session, taskID string, rv DelegationReview) (Delegation, error) {
	if taskID != "" && !delegationIDRE.MatchString(taskID) {
		return Delegation{}, ErrBadRequest("task_id is not one delegate returned")
	}
	var only string
	if taskID == "" {
		s.mcp.mu.Lock()
		n := 0
		for _, d := range s.loadDelegations() {
			if d.isWorker(worker) && d.active() {
				only, n = d.ID, n+1
			}
		}
		s.mcp.mu.Unlock()
		if n != 1 {
			return Delegation{}, ErrNotFound("no single open task to link this review to")
		}
		taskID = only
	}
	return s.updateDelegation(func(d *Delegation) bool { return d.ID == taskID }, func(d *Delegation) error {
		if !d.isWorker(worker) {
			return &APIError{403, "AIAGENT_MCP_NOT_YOURS", "that task was not handed to this session"}
		}
		if !d.active() {
			return ErrConflict("that task is already " + d.Status)
		}
		for _, x := range d.Reviews {
			if x.ReviewID == rv.ReviewID {
				return nil
			}
		}
		d.Reviews = append(d.Reviews, rv)
		d.Status = "in_review"
		return nil
	})
}

func (s *Service) handleMCPResult(c fiber.Ctx, caller *Session) error {
	var b struct {
		TaskID string `json:"taskId"`
		Wait   int    `json:"wait"`
	}
	if err := c.Bind().Body(&b); err != nil || !delegationIDRE.MatchString(b.TaskID) {
		return s.fail(c, ErrBadRequest(`expected {"taskId"}`))
	}
	d, change, ok := s.delegation(b.TaskID)
	if !ok || (!d.isAsker(caller) && !d.isWorker(caller)) {
		return s.fail(c, ErrNotFound("no such task of this session"))
	}
	if b.Wait > 0 {
		wait := min(time.Duration(b.Wait)*time.Second, agentMCPWaitMax)
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-change:
		case <-t.C:
		case <-c.Context().Done():
		}
		d, _, _ = s.delegation(b.TaskID)
	}
	return c.JSON(okEnv(d))
}

func (s *Service) handleMCPReport(c fiber.Ctx, caller *Session) error {
	var b struct {
		TaskID string   `json:"taskId"`
		Text   string   `json:"text"`
		Files  []string `json:"files"`
	}
	if err := c.Bind().Body(&b); err != nil || !delegationIDRE.MatchString(b.TaskID) {
		return s.fail(c, ErrBadRequest(`expected {"taskId", "text"}`))
	}
	text, err := cleanProse(b.Text)
	if err != nil {
		return s.fail(c, err)
	}
	text = truncateRunes(text, 4000)
	if len(b.Files) > 20 {
		return s.fail(c, ErrBadRequest("20 files at most"))
	}
	var d Delegation
	err = s.mcpAudited(caller, "aiagent.mcpReport", []string{b.TaskID, text}, func() error {
		var uerr error
		d, uerr = s.updateDelegation(func(x *Delegation) bool { return x.ID == b.TaskID }, func(x *Delegation) error {
			if !x.isWorker(caller) {
				return &APIError{403, "AIAGENT_MCP_NOT_YOURS", "that task was not handed to this session"}
			}
			x.Status, x.Result, x.Files = "done", text, b.Files
			return nil
		})
		return uerr
	})
	if err != nil {
		return s.fail(c, err)
	}
	msg := fmt.Sprintf("%s %s answered:\n%s", taskHead(d), d.ToName, text)
	if len(d.Files) > 0 {
		msg += "\nFiles named (NOT delivered unless listed as delivered below; a path in another user's folder cannot be opened here):" + fileList(d.Files)
	}
	if l, err := s.handback().List(d.ID); err == nil && (len(l.Delivered) > 0 || len(l.NotDelivered) > 0) {
		msg += "\nHanded back, verified by aiagent:" + l.summary()
	}
	s.notifyRequester(d, msg+"\nPass this on to the person in plain words.")
	return c.JSON(okEnv(d))
}

// reviewDecided moves the task a review answers on, after the person's
// verdict, and tells the session that asked. sent says the verdict reached
// the worker. A review filed without the tools (aiagent review) is linked
// here, when its session has exactly one open task.
func (s *Service) reviewDecided(id string, sent bool) {
	if s.mcp == nil {
		return
	}
	r, err := s.Collector.review(id)
	if err != nil || (r.Status != "approved" && r.Status != "revise") {
		return
	}
	var round int
	d, err := s.updateDelegation(func(d *Delegation) bool {
		for _, x := range d.Reviews {
			if x.ReviewID == id {
				return true
			}
		}
		return false
	}, func(d *Delegation) error {
		for i := range d.Reviews {
			if d.Reviews[i].ReviewID == id {
				if d.Reviews[i].Status != "open" {
					return errAlreadyTold // copied again: the asker already knows
				}
				d.Reviews[i].Status, round = r.Status, i+1
				if r.Status == "approved" {
					d.Status, d.Files = "approved", d.Reviews[i].Files
				} else {
					d.Status = "revise"
				}
				d.Note = r.Note
			}
		}
		return nil
	})
	if errors.Is(err, errAlreadyTold) {
		return
	}
	if err != nil {
		if r.SessionID == "" {
			return
		}
		if _, lerr := s.linkReview(&Session{SessionID: r.SessionID}, "", DelegationReview{ReviewID: id, Title: r.Title, Status: "open"}); lerr != nil {
			return
		}
		s.reviewDecided(id, sent)
		return
	}
	var msg string
	if r.Status == "approved" {
		msg = fmt.Sprintf("%s The person approved round %d of %q ✅.", taskHead(d), round, r.Title)
		if len(d.Files) > 0 {
			msg += " Approved files:" + fileList(d.Files)
		}
		msg += "\nTell the person the work is done and where the files are."
	} else {
		msg = fmt.Sprintf("%s The person asked for changes in round %d of %q.", taskHead(d), round, r.Title)
		if sent {
			msg += fmt.Sprintf(" Their notes went to %s, which is fixing it; a new round comes to the Review page by itself.", d.ToName)
		} else {
			msg += fmt.Sprintf(" Their notes did NOT reach %s; pass them on with delegate.", d.ToName)
		}
		if r.Reply != "" {
			msg += "\n" + r.Reply
		} else if r.Note != "" {
			msg += "\n" + r.Note
		}
	}
	s.notifyRequester(d, msg)
}

// reviewTask names the open task a review belongs to, or "".
func (s *Service) reviewTask(reviewID string) string {
	if s.mcp == nil {
		return ""
	}
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	for _, d := range s.loadDelegations() {
		for _, x := range d.Reviews {
			if x.ReviewID == reviewID && d.active() {
				return d.ID
			}
		}
	}
	return ""
}

func sha256Sum(s string) [32]byte { return sha256.Sum256([]byte(s)) }

// AgentMCPLaunch is how the sessions this service starts reach `aiagent mcp`.
type AgentMCPLaunch struct {
	Bin      string // this aiagent binary, absolute
	URL      string // the service on loopback
	StateDir string
}

func (l *AgentMCPLaunch) mcpArgs() []string {
	return []string{"mcp", "--url", l.URL, "--state-dir", l.StateDir}
}

// agentMCPArgs are the flags that give a starting CLI the aiagent tools: the
// server and, so an unattended session is not stopped by a question, the
// tools allowed up front. They go first, before any flag a value could be
// mistaken for. nil when the tools are off or the CLI has no such flags.
func (c *Collector) agentMCPArgs(provider string) []string {
	l := c.AgentMCP
	if l == nil || l.Bin == "" {
		return nil
	}
	switch provider {
	case "claude":
		cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"aiagent": map[string]any{
			"type": "stdio", "command": l.Bin, "args": l.mcpArgs(),
		}}})
		allow, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": []string{"mcp__aiagent"}}})
		// --mcp-config takes several values: --settings ends the list
		return []string{"--mcp-config", string(cfg), "--settings", string(allow)}
	case "codex":
		args, _ := json.Marshal(l.mcpArgs()) // a JSON string array is a TOML array
		cmd, _ := json.Marshal(l.Bin)
		return []string{
			"-c", "mcp_servers.aiagent.command=" + string(cmd),
			"-c", "mcp_servers.aiagent.args=" + string(args),
			"-c", "mcp_servers.aiagent.tool_timeout_sec=120",
			"-c", `mcp_servers.aiagent.default_tools_approval_mode="approve"`,
		}
	}
	return nil
}

// currentID is the id a session goes by now: id while a session has it, else
// that of the live session running in process pid.
func (s *Service) currentID(ctx context.Context, id string, pid int) string {
	if pid <= 1 {
		return id
	}
	var byPid string
	for _, ss := range s.Collector.Snapshot(ctx).Sessions {
		if ss.SessionID == id {
			return id
		}
		if ss.Live && ss.Pid == pid {
			byPid = ss.SessionID
		}
	}
	if byPid != "" {
		return byPid
	}
	return id
}
