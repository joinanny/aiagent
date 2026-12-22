// internal/world/collector.go
package world

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Collector builds snapshots of AI agent activity on this host and performs
// the agcmd-backed actions. It is safe for concurrent use.
type Collector struct {
	// AgentMCP gives the sessions this service starts the aiagent tools
	// (delegations.go); nil starts them without.
	AgentMCP *AgentMCPLaunch
	// ModelTier is the tier (small | mid | top | "") of a model id by the
	// admin's tiers; nil leaves sub-agents without one (subagent_tier.go).
	ModelTier func(model string) string
	// tmuxParents caches each tmux session's AIAGENT_PARENT_SESSION
	// (childsessions.go); collectLocked holds the lock.
	tmuxParents map[string]string
	// Homes lists home directories to scan. Empty → /root plus every
	// /home/* that contains .claude or .codex.
	Homes    []string
	ProcRoot string
	// Loc is the zone ps prints start times in where there is no /proc;
	// nil means time.Local.
	Loc        *time.Location
	RunsDir    string
	AgcmdPath  string
	TmuxPath   string
	Runner     Runner
	Now        func() time.Time
	CacheTTL   time.Duration
	HistoryMax int
	// Workspaces are the named checkouts an agent may be dispatched into,
	// loaded from the operator's config (workspaces.go). Empty is valid and
	// means view-only: every dispatch is refused as "unknown workspace".
	Workspaces []workspaceEntry
	// ClaudePath runs `claude stop`; ServiceHome is whose bg sessions this
	// service may stop (its own; default $HOME).
	ClaudePath  string
	CodexPath   string
	ServiceHome string
	// StateDir holds managed-sessions.json (defaults to DefaultStateDir()).
	StateDir string
	// AgyKeychain also looks for Antigravity's sign-in in the macOS login
	// keychain (accounts.go agySignedIn); NewCollector sets it on darwin.
	AgyKeychain bool
	// InstallAgy: "Update all CLIs" installs Antigravity when it is missing
	// (clis.go); NewCollector sets it on Linux.
	InstallAgy bool
	// SystemAgy is where root installs agy for every room (SystemAgyPath,
	// set by NewCollector for root on Linux); "" installs per user.
	SystemAgy string
	// ClaudeEnv is the environment Claude Code runs with here (nil: this
	// process's); ClaudeKeychain reads Claude Code's macOS keychain item (nil
	// where there is none). See claude_account.go.
	ClaudeEnv      func(string) string
	ClaudeKeychain func(service, account string) ([]byte, bool)
	// ClaudeSecurity runs macOS's security tool to put a web sign-in in
	// that item (claude_keychain.go); nil where there is no keychain.
	ClaudeSecurity SecurityRunner
	claudeLoginAt  time.Time // when this service started a Claude sign-in
	claudeMu       sync.Mutex
	claudeCur      ClaudeLogin
	claudeKnown    bool
	claudeAt       time.Time
	agyModels      agyModelCache
	Sleep          func(time.Duration)
	// TrustedRoots returns the folders whose subfolders may be marked trusted
	// for Claude Code before a session is started there (trust.go); nil or
	// empty trusts nothing. OnTrust records each attempt (the audit log).
	TrustedRoots func() []string
	OnTrust      func(dir string, changed []string, err error)
	// DefaultModel returns the admin's configured main Claude model when no
	// workspace/request model overrides it.
	DefaultModel func() string
	// CodexDefault returns the Codex model aiagent itself stores for new
	// Codex sessions (policy.json); "" when none.
	CodexDefault func() string
	// ModelDefaults returns the four admin-configured default models
	// (claudeAdmin, claudeNew, agy, codex).
	ModelDefaults func() ModelDefaults
	// SubagentEnv is the CLAUDE_CODE_SUBAGENT_MODEL* environment every Claude
	// Code session this instance starts gets (subagentEnv of the policy).
	SubagentEnv func() []string
	// AutoApprove reports the admin's autoApproveStart switch (policy.json);
	// nil means on (autoapprove.go).
	AutoApprove func() bool
	// agyAutoRunner runs the agy Auto-mode check off the request path; nil
	// means a goroutine. Tests set it to run inline (agy_auto.go).
	agyAutoRunner func(func())
	// IsUserRoom marks a collector running inside a user room instance
	// (--listen systemd), where un-overridden Claude spawns use claudeNew.
	IsUserRoom bool
	// RoomName and OwnAccountsPath (a room): this room's name and the list
	// of rooms using their own AI accounts (ownaccounts.go).
	RoomName, OwnAccountsPath string
	// RoomRulesDir holds the rooms' rules files room-share.py writes
	// (userrules.go); empty is DefaultRoomRulesDir.
	RoomRulesDir string
	// Channels reaches terminal and VS Code sessions that run `aiagent
	// channel` (channels.go); nil, the default, leaves them read-only.
	Channels *ChannelHub

	mu             sync.Mutex
	cli            cliState
	transcripts    map[string]*transcriptState
	transcriptPath map[string]string
	// subs caches what was read of each sub-agent transcript (subagents.go)
	subs     map[string]*subAgentFile
	cached   *Snapshot
	cachedAt time.Time
	// relayLooked is when the snapshot last opened a relay just to read a
	// blocked job's screen, by job id (askrelay.go relayLook); guarded by mu.
	relayLooked map[string]time.Time

	daemonMu    sync.Mutex
	managedMu   sync.Mutex
	sendLocks   sync.Map // tmux target → *sync.Mutex, see lockSend
	daemonCache []daemonEntry
	daemonAt    time.Time
	daemonOK    time.Time // when daemonCache was last read successfully
	// origins counts commands sent per session (origin_counts.go), opened once.
	origins     *originCounts
	originsOnce sync.Once
}

// NewCollector returns a collector with the packaged defaults, overridable
// from the environment (AIAGENT_HOMES colon-separated, AGCMD_BIN,
// AGCMD_RUNS, AIAGENT_TMUX).
func NewCollector() *Collector {
	c := &Collector{
		ProcRoot:    "/proc",
		RunsDir:     envOr("AGCMD_RUNS", filepath.Join(DefaultStateDir(), "runs")),
		AgcmdPath:   envOr("AGCMD_BIN", findBin("agcmd")),
		TmuxPath:    envOr("AIAGENT_TMUX", "tmux"),
		ClaudePath:  os.Getenv("AIAGENT_CLAUDE"),
		CodexPath:   os.Getenv("AIAGENT_CODEX"),
		AgyKeychain: runtime.GOOS == "darwin",
		InstallAgy:  runtime.GOOS == "linux",
		Runner:      ExecRunner{},
		CacheTTL:    3 * time.Second,
		HistoryMax:  60,
	}
	if dest, _ := AgyTarget(os.Geteuid(), runtime.GOOS, ""); dest == SystemAgyPath {
		c.SystemAgy = SystemAgyPath
	}
	if runtime.GOOS == "darwin" {
		c.ClaudeKeychain = MacKeychain
		c.ClaudeSecurity = MacSecurity
	}
	if v := os.Getenv("AIAGENT_HOMES"); v != "" {
		for _, h := range strings.Split(v, ":") {
			if h = strings.TrimSpace(h); h != "" {
				c.Homes = append(c.Homes, h)
			}
		}
	}
	return c
}

// ClaudeBin is the Claude Code CLI to run. Unless it is pinned it is looked up
// on every call: a CLI installed after the service started must be found
// without a restart, or the web shows a signed-in CLI as signed out.
func (c *Collector) ClaudeBin() string {
	if c.ClaudePath != "" {
		return c.ClaudePath
	}
	return findBin("claude")
}

func (c *Collector) codexBin() string {
	if c.CodexPath != "" {
		return c.CodexPath
	}
	return findBin("codex")
}

// findBin falls back to the bare name, which fails with a readable error.
func findBin(name string) string {
	if p, err := lookBin(name); err == nil {
		return p
	}
	return name
}

// lookBin also tries ~/.local/bin, which a service's PATH usually lacks.
func lookBin(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err == nil {
		return p, nil
	}
	if h, herr := os.UserHomeDir(); herr == nil {
		if p := filepath.Join(h, ".local", "bin", name); fileExists(p) {
			return p, nil
		}
	}
	return "", err
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) homes() []string {
	if len(c.Homes) > 0 {
		return c.Homes
	}
	out := []string{"/root"}
	ents, _ := os.ReadDir("/home")
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		h := filepath.Join("/home", e.Name())
		for _, d := range []string{".claude", ".codex"} {
			if fi, err := os.Stat(filepath.Join(h, d)); err == nil && fi.IsDir() {
				out = append(out, h)
				break
			}
		}
	}
	return out
}

// Snapshot returns the current state, served from a short cache so many open
// browser tabs cost one collection.
func (c *Collector) Snapshot(ctx context.Context) Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && c.now().Sub(c.cachedAt) < c.CacheTTL {
		return *c.cached
	}
	snap := c.collectLocked(ctx)
	snap.nonNil()
	c.cached, c.cachedAt = &snap, c.now()
	return snap
}

// nonNil replaces nil slices with empty ones before the snapshot is sent.
//
// A nil slice marshals to `null`, not `[]`, and the browser then reads
// `st.snap.runs.length` off null. That threw inside render(); poll() caught it
// along with everything else, and the list view drew nothing at all — no
// error, no empty state, a blank screen on any machine that happened to have
// no agcmd runs. Only the list view touched runs.length, so it survived every
// session that stayed on the map.
func (s *Snapshot) nonNil() {
	if s.Sessions == nil {
		s.Sessions = []Session{}
	}
	if s.Runs == nil {
		s.Runs = []Run{}
	}
	if s.Workspaces == nil {
		s.Workspaces = []Workspace{}
	}
	if s.EndedSessions == nil {
		s.EndedSessions = []EndedSession{}
	}
	if s.Quotas == nil {
		s.Quotas = []Quota{}
	}
	if s.Warnings == nil {
		s.Warnings = []string{}
	}
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func (c *Collector) collectLocked(ctx context.Context) Snapshot {
	if c.transcripts == nil {
		c.transcripts = map[string]*transcriptState{}
		c.transcriptPath = map[string]string{}
		c.subs = map[string]*subAgentFile{}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	now := c.now()
	since := startOfDay(now.In(time.Local))
	host, _ := os.Hostname()
	snap := Snapshot{GeneratedAt: now.UTC(), Host: host, Version: Version, Sessions: []Session{}, Runs: []Run{}, Warnings: []string{}}

	pt := c.readProcTable(ctx)
	tm := c.readTmux(ctx)
	open := openFiles(c.ProcRoot, ".jsonl")
	procs := tmuxCodexProcs(tm, codexProcesses(c.ProcRoot))
	var reading *codexReading
	seen := map[string]bool{}
	at := map[string]int{}
	for _, h := range c.homes() {
		owner := filepath.Base(h)
		for _, s := range c.collectClaude(h, owner, since, pt) {
			// the one-shot run behind a message suggestion is not an agent
			if emptyBackground(s) || (s.Cwd != "" && s.Cwd == c.suggestDir()) {
				continue
			}
			seen[s.RuntimeType+s.SessionID] = true
			snap.Sessions = keepSession(snap.Sessions, at, s)
		}
		ss, r := c.collectCodex(h, owner, since, open, procs)
		for _, s := range ss {
			if !seen[s.RuntimeType+s.SessionID] {
				seen[s.RuntimeType+s.SessionID] = true
				snap.Sessions = append(snap.Sessions, s)
			}
		}
		if r != nil && (reading == nil || r.at.After(reading.at)) {
			reading = r
		}
	}
	snap.Sessions = dropParked(c.mergeDaemon(ctx, snap.Sessions))
	for i := range snap.Sessions {
		s := &snap.Sessions[i]
		if s.Live && s.RuntimeType == "claudeCode" && s.sourcePath != "" {
			s.SubAgents, s.SubAgentTally = c.subAgents(s.sourcePath, s.SessionID)
		}
	}
	snap.Sessions = codexPresence(procs, snap.Sessions)
	c.forgetUnseen(snap.Sessions)

	snap.Workspaces = c.workspaces(tm)
	snap.Sessions = append(snap.Sessions, c.agySessions(ctx, tm)...)
	snap.Sessions, snap.EndedSessions = c.mergeManaged(ctx, snap.Sessions, tm, pt)
	c.markParents(ctx, snap.Sessions, pt)
	for i := range snap.Sessions {
		snap.Sessions[i].Commands = c.commandCounts(snap.Sessions[i].SessionID)
	}
	c.markModelReverts(snap.Sessions)
	snap.Runs = c.readRuns(tm)
	if _, err := os.Stat(c.AgcmdPath); err != nil {
		snap.Warnings = append(snap.Warnings, "agcmd not found at "+c.AgcmdPath+" — sending work is unavailable")
	}

	// panes running `claude attach <id>` deliver typed text to that session
	attached := map[string]string{} // attach target → workspace
	if len(tm.agentPid) > 0 {
		for _, w := range snap.Workspaces {
			if pane := tm.agentPid[w.TmuxSession]; w.AgentReady && pane > 0 {
				if t := pt.attachTarget(pane); t != "" {
					attached[t] = w.Name
				}
			}
		}
	}
	for i := range snap.Sessions {
		ss := &snap.Sessions[i]
		ss.Workspace = c.workspaceFor(ss.Cwd)
		for t, ws := range attached {
			if ss.Live && ss.RuntimeType == "claudeCode" && (len(t) >= 8 && strings.HasPrefix(ss.SessionID, t) || t == ss.DisplayName) {
				ss.DispatchVia = ws
			}
		}
		if ss.DispatchVia != "" {
			// an attach client in an agcmd pane draws the session's
			// questions there too
			for _, w := range snap.Workspaces {
				if w.Name == ss.DispatchVia {
					c.panePrompt(ctx, ss, w.TmuxSession)
				}
			}
			continue
		}
		if !ss.Live || ss.Pid <= 0 {
			continue
		}
		for _, w := range snap.Workspaces {
			if pane := tm.agentPid[w.TmuxSession]; w.AgentReady && pane > 0 && pt.descendsFrom(ss.Pid, pane) {
				ss.DispatchVia = w.Name
				ss.inPane = w.Name
				if ss.RuntimeType == "agyCli" {
					break // agySessions has read its screen
				}
				c.panePrompt(ctx, ss, w.TmuxSession)
				break
			}
		}
	}
	installed := c.installedClaudeVersion()
	for i := range snap.Sessions {
		ss := &snap.Sessions[i]
		if ss.Model == "" {
			wsName := ss.DispatchVia
			if wsName == "" {
				wsName = ss.Workspace
			}
			if w, ok := c.lookupWorkspace(wsName); ok && w.model != "" {
				ss.Model = w.model
			}
		}
		c.decideStop(ss)
		c.decideMessage(ss)
		c.relayPrompt(ctx, ss, tm.sessions)
		if ss.Prompt == nil && ss.MessageVia == "channel" {
			ss.Prompt = c.Channels.Prompt(ss.SessionID)
		}
		c.decideCLI(ss, installed) // after the prompts: a question is not rest
	}
	sort.SliceStable(snap.Sessions, func(i, j int) bool {
		a, b := snap.Sessions[i], snap.Sessions[j]
		if a.Live != b.Live {
			return a.Live
		}
		return lastEvent(a).After(lastEvent(b))
	})
	// sessions the admin removed, or auto-close took off (autoclose.go)
	snap.Sessions = c.dropDismissed(snap.Sessions)
	// cap ended history
	live, hist := 0, 0
	kept := snap.Sessions[:0]
	for _, s := range snap.Sessions {
		if s.Live {
			live++
			kept = append(kept, s)
			continue
		}
		hist++
		if hist <= c.HistoryMax {
			kept = append(kept, s)
		}
	}
	snap.Sessions = kept

	for _, s := range snap.Sessions {
		switch s.Status {
		case StatusRunning:
			snap.Summary.Running++
		case StatusIdle:
			snap.Summary.Idle++
		case StatusNeedsInput:
			snap.Summary.NeedsInput++
		case StatusCompleted:
			snap.Summary.Completed++
		case StatusEnded:
			snap.Summary.EndedToday++
		}
	}
	for _, r := range snap.Runs {
		if r.Status == "WAITING_DECISION" {
			snap.Summary.WaitingApproval++
		}
		if r.Lost {
			snap.Summary.Lost++
		}
		upd := parseTS(r.UpdatedAt)
		if upd.IsZero() || upd.Before(since) {
			continue
		}
		switch r.Status {
		case "DONE", "READY":
			snap.Summary.RunsDoneToday++
		case "ABORTED":
			snap.Summary.RunsAbortedToday++
		}
	}

	snap.Quotas = append(append(codexQuotas(reading, now), c.claudeQuotas(now)...), c.googleQuotas(now)...)
	for i := range snap.Quotas {
		snap.Quotas[i].Pace = quotaPace(snap.Quotas[i], now)
	}
	return snap
}

// forgetUnseen drops cached transcript state for files no longer listed so
// the cache cannot grow without bound.
func (c *Collector) forgetUnseen(ss []Session) {
	keep := map[string]bool{}
	for _, s := range ss {
		keep[s.sourcePath] = true
	}
	for p := range c.transcripts {
		if !keep[p] {
			delete(c.transcripts, p)
		}
	}
	if len(c.transcriptPath) > 1000 {
		c.transcriptPath = map[string]string{}
	}
}

func filepathBase(p string) string { return filepath.Base(p) }

func lastEvent(s Session) time.Time {
	if s.LastEventAt != nil {
		return *s.LastEventAt
	}
	if s.StartedAt != nil {
		return *s.StartedAt
	}
	return time.Time{}
}

// decideStop picks the only supported stop path for a live session, or
// records why the web must not stop it.
func (c *Collector) decideStop(ss *Session) {
	if !ss.Live {
		return
	}
	switch {
	case ss.managedTmux != "":
		ss.StopVia = "managedStop"
	case ss.inPane != "":
		ss.StopVia = "agcmdRestart"
	case ss.RuntimeType == "claudeCode" && ss.Kind == "bg" && ss.home == c.serviceHome():
		ss.StopVia = "claudeStop"
	case ss.RuntimeType == "claudeCode" && ss.Kind == "bg":
		ss.StopBlocked = "background session ของผู้ใช้ " + ss.Owner + " — บริการนี้หยุดได้เฉพาะ session ของ " + filepath.Base(c.serviceHome())
	case ss.RuntimeType == "claudeCode":
		ss.StopBlocked = "เปิดอยู่ในเทอร์มินัล/VS Code ของผู้ใช้ (interactive) — ปิดจากที่นั่น เว็บไม่ปิดให้"
	default:
		ss.StopBlocked = "ไม่ได้รันใน tmux ที่ agcmd ดูแล — ไม่มีวิธีหยุดที่รองรับและปลอดภัย"
	}
}

func (c *Collector) serviceHome() string {
	if c.ServiceHome != "" {
		return c.ServiceHome
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "/root"
	}
	return h
}

// invalidate drops the cached snapshot so the next read reflects an action.
func (c *Collector) invalidate() {
	c.mu.Lock()
	c.cached = nil
	c.mu.Unlock()
	// after a write (stop, message, login) the agent view may have changed
	// (read again next time; the last good list stays for daemonList)
	c.daemonMu.Lock()
	c.daemonAt = time.Time{}
	c.daemonMu.Unlock()
}

// SessionDetail is a session plus its recent tool timeline.
type SessionDetail struct {
	Session  Session        `json:"session"`
	Timeline []TimelineItem `json:"timeline"`
}

// Detail finds one session in the current snapshot.
func (c *Collector) Detail(ctx context.Context, id string) (SessionDetail, error) {
	snap := c.Snapshot(ctx)
	for _, s := range snap.Sessions {
		if s.SessionID == id {
			tl := s.timeline
			if tl == nil {
				tl = []TimelineItem{}
			}
			return SessionDetail{Session: s, Timeline: tl}, nil
		}
	}
	return SessionDetail{}, ErrNotFound("ไม่พบ session นี้")
}
