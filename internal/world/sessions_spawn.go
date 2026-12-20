// internal/world/sessions_spawn.go
//
// Opening a new live agent session (Claude Code, Codex CLI or Antigravity)
// from the web or app, optionally in its own git worktree, always in auto
// permission mode so it can work unattended and stream its transcript back.
//
// Security boundaries (docs/SECURITY.md):
//   - Only configured workspaces (workspaces.json) may be used as base repos.
//   - Fixed argv everywhere (git, tmux, CLI); never sh -c.
//   - Worktree/branch/tmux names are strictly slugged ([a-z0-9-]).
//   - Sending into a managed pane re-checks IsAgentCommand before pasting.
package world

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	managedSessionsFile = "managed-sessions.json"
	managedTmuxPrefix   = "aiagent-ws-"
	managedIDPrefix     = "ws-"
	maxManagedSessions  = 32
)

var slugCleanRE = regexp.MustCompile(`[^a-z0-9-]+`)

// CreateSessionRequest describes a new agent session to open.
type CreateSessionRequest struct {
	Workspace string `json:"workspace"`
	Provider  string `json:"provider"` // claude | codex | agy (alias: gemini)
	Model     string `json:"model,omitempty"`
	Name      string `json:"name"`
	Worktree  *bool  `json:"worktree"` // nil defaults to true
	Prompt    string `json:"prompt"`
	// WorkspaceType is "" or "local" (Workspace names a folder) or "remote"
	// (the room's remote workspace, remotews.go).
	WorkspaceType string `json:"workspaceType,omitempty"`
	// Remote is the validated target of a remote session; set by the room's
	// handler from the main service's headers, never read from JSON.
	Remote *RemoteWorkspace `json:"-"`
	// RemoteAlso: the room's other remote entries, named to the agent as
	// allowed after asking (set by the room from the main service's headers)
	RemoteAlso []RemoteWorkspace `json:"-"`
	// Role identifies whether the session is being started for the admin
	// ("admin", default) or for a user/room ("user"). Never read from JSON.
	Role string `json:"-"`
	// Parent is the session that opens this one (delegate's new_session);
	// the new session is folded under it (childsessions.go). Never read
	// from JSON.
	Parent string `json:"-"`
	// CreatedBy and CreatedByRole name who opens it (creatorOf); MaxRunning
	// is the user's limit of sessions opened from the web (0 = none). Set
	// by the service, never read from JSON.
	CreatedBy     string `json:"-"`
	CreatedByRole string `json:"-"`
	MaxRunning    int    `json:"-"`
}

// CreateSessionResult is returned to the caller once the tmux agent is up.
type CreateSessionResult struct {
	SessionID   string `json:"sessionId"`
	Provider    string `json:"provider"`
	Model       string `json:"model,omitempty"`
	Workspace   string `json:"workspace"`
	WorkDir     string `json:"workDir"`
	Branch      string `json:"branch,omitempty"`
	TmuxSession string `json:"tmuxSession"`
	DisplayName string `json:"displayName"`
	// who opened it (userrules.go); absent when not known
	CreatedBy     string `json:"createdBy,omitempty"`
	CreatedByRole string `json:"createdByRole,omitempty"`
	// the remote workspace it works on, when it has one
	RemoteWorkspace *RemoteWorkspace `json:"remoteWorkspace,omitempty"`
}

// createSessionAnswer is POST /sessions' answer: CommandSID names the session
// when a first prompt was sent, so a main service that forwarded the request
// counts that command (forwardedSend).
type createSessionAnswer struct {
	CreateSessionResult
	CommandSID string `json:"commandSid,omitempty"`
}

type managedSession struct {
	ID          string    `json:"id"`
	TmuxSession string    `json:"tmuxSession"`
	Provider    string    `json:"provider"` // claude | codex | agy
	Model       string    `json:"model,omitempty"`
	Workspace   string    `json:"workspace"`
	RepoDir     string    `json:"repoDir"`
	WorkDir     string    `json:"workDir"`
	Branch      string    `json:"branch,omitempty"`
	DisplayName string    `json:"displayName"`
	CreatedAt   time.Time `json:"createdAt"`
	// who opened it; empty for one made before v1.29.0
	CreatedBy     string `json:"createdBy,omitempty"`
	CreatedByRole string `json:"createdByRole,omitempty"`
	// the remote workspace it works on over ssh (remotews.go)
	RemoteWorkspace *RemoteWorkspace `json:"remoteWorkspace,omitempty"`
}

func normalizeSpawnProvider(p string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "claude":
		return "claude", true
	case "codex":
		return "codex", true
	case "agy", "gemini", "antigravity":
		return "agy", true
	default:
		return "", false
	}
}

func (c *Collector) pickSpawnProvider(ctx context.Context, provider string) string {
	if p, ok := normalizeSpawnProvider(provider); ok {
		return p
	}
	if strings.ToLower(strings.TrimSpace(provider)) != "auto" {
		return ""
	}
	quotas := c.Snapshot(ctx).Quotas
	order := append([]string(nil), routableProviders...)
	sort.SliceStable(order, func(i, j int) bool {
		return usedForRouting(quotas, order[i]) < usedForRouting(quotas, order[j])
	})
	for _, p := range order {
		np, ok := normalizeSpawnProvider(p)
		if !ok {
			continue
		}
		bin, _ := c.spawnArgv(np, "", "")
		if c.cliInstalled(bin) {
			return np
		}
	}
	return ""
}

// spawnForMission opens a new session for a tracked job that routing found
// no running workspace for. A worktree keeps the job off the workspace's own
// checkout; a folder that is not a git repository cannot have one, so the
// session opens in the folder itself, where the workspace's own agent works.
func (c *Collector) spawnForMission(ctx context.Context, provider, task string) (CreateSessionResult, error) {
	prov := c.pickSpawnProvider(ctx, provider)
	if prov == "" {
		return CreateSessionResult{}, ErrConflict("ไม่พบ CLI ของ claude, codex หรือ agy บนเครื่องนี้")
	}
	w, err := c.resolveSpawnWorkspace("", prov)
	if err != nil {
		return CreateSessionResult{}, err
	}
	wt := c.isGitRepo(ctx, w.dir)
	return c.CreateSession(ctx, CreateSessionRequest{Provider: prov, Worktree: &wt, Prompt: task})
}

func (c *Collector) stateDir() string {
	if c.StateDir != "" {
		return c.StateDir
	}
	return DefaultStateDir()
}

func (c *Collector) managedPath() string {
	return filepath.Join(c.stateDir(), managedSessionsFile)
}

func (c *Collector) loadManaged() []managedSession {
	b, err := os.ReadFile(c.managedPath())
	if err != nil {
		return nil
	}
	var list []managedSession
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return list
}

func (c *Collector) saveManaged(list []managedSession) error {
	dir := c.stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.managedPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.managedPath())
}

func makeSlug(name, provider string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugCleanRE.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 22 {
		s = strings.TrimRight(s[:22], "-")
	}
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	suf := hex.EncodeToString(rnd[:])
	if s == "" {
		return provider + "-" + suf
	}
	return s + "-" + suf
}

func (c *Collector) cliInstalled(bin string) bool {
	if _, isExec := c.Runner.(ExecRunner); !isExec {
		return true
	}
	if _, err := lookBin(bin); err == nil {
		return true
	}
	_, err := os.Stat(bin)
	return err == nil
}

// resolveSpawnWorkspace picks a configured workspace by name, or when empty,
// the first non-protected existing workspace (preferring one matching provider).
func (c *Collector) resolveSpawnWorkspace(name, provider string) (workspaceEntry, error) {
	if name != "" {
		w, ok := c.lookupWorkspace(name)
		if !ok {
			return workspaceEntry{}, ErrBadRequest("ไม่รู้จัก workspace นี้")
		}
		if fi, err := os.Stat(w.dir); err != nil || !fi.IsDir() {
			return workspaceEntry{}, ErrConflict("ไม่พบโฟลเดอร์ของ workspace " + w.name)
		}
		return w, nil
	}
	wantProv := provider
	if wantProv == "agy" {
		wantProv = "gemini"
	}
	var fallback *workspaceEntry
	for i := range c.Workspaces {
		w := c.Workspaces[i]
		if w.protected {
			continue
		}
		if fi, err := os.Stat(w.dir); err != nil || !fi.IsDir() {
			continue
		}
		if w.provider == wantProv {
			return w, nil
		}
		if fallback == nil {
			cp := w
			fallback = &cp
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return workspaceEntry{}, ErrConflict("ยังไม่มี workspace ที่พร้อมเปิด session บนเครื่องนี้")
}

// spawnSettle is how long a new session is given before it is checked: a CLI
// that cannot start (not signed in, a flag it does not know, a question it
// exits on) has gone by then.
const spawnSettle = 3 * time.Second

// CreateSession opens a new interactive agent session in tmux in auto mode,
// optionally creating a dedicated git worktree first. It returns only once
// the agent has been seen running; one that exited at once is an error that
// carries the last lines of its screen, and stays on the List as ended.
func (c *Collector) CreateSession(ctx context.Context, req CreateSessionRequest) (CreateSessionResult, error) {
	res, err := c.createSession(ctx, req)
	if err != nil {
		return res, err
	}
	c.sleep(spawnSettle)
	if why := c.spawnDied(ctx, res.TmuxSession); why != "" {
		c.invalidate()
		return CreateSessionResult{}, &APIError{statusShown, "AIAGENT_SPAWN_EXITED",
			res.DisplayName + " ปิดตัวลงทันทีหลังเปิด: " + why + " (ดูได้ในรายการ Session ที่หยุดไปแล้ว)"}
	}
	return res, nil
}

// spawnDied says why a just-spawned session is not running an agent, or ""
// when it is.
func (c *Collector) spawnDied(ctx context.Context, tmuxName string) string {
	out, err := c.tmux(ctx, "list-panes", "-t", "="+tmuxName+":", "-F", "#{pane_dead} #{pane_current_command} #{pane_dead_status} #{pane_pid}")
	if err != nil {
		return "session ใน tmux หายไปแล้ว"
	}
	f := strings.Fields(strings.SplitN(strings.TrimSpace(out), "\n", 2)[0])
	dead := len(f) > 0 && f[0] == "1"
	cmd := ""
	if len(f) > 1 {
		cmd = f[1]
	}
	if !dead {
		if cmd == "node" && len(f) > 3 {
			if pid, err := strconv.Atoi(f[3]); err == nil {
				if cli := paneAgent(c.readProcTable(ctx), cmd, pid); cli != "" {
					cmd = cli
				}
			}
		}
		if agentReady(cmd) {
			return ""
		}
	}
	why := "agent ไม่ได้รันอยู่"
	if dead && len(f) > 2 && f[2] != "" {
		why = "agent จบการทำงาน (exit " + f[2] + ")"
	}
	if lines := lastScreenLines(c.paneScreen(ctx, tmuxName), 6); len(lines) > 0 {
		why += "\n" + strings.Join(lines, "\n")
	}
	return why
}

// lastScreenLines is the last n non-blank lines of a pane, without tmux's own
// "Pane is dead" note, redacted and shortened for the web.
func lastScreenLines(screen string, n int) []string {
	var lines []string
	for _, l := range strings.Split(screen, "\n") {
		l = strings.TrimRight(l, " \r\t")
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "Pane is dead") {
			continue
		}
		lines = append(lines, truncateRunes(Redact(l), 300))
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func (c *Collector) createSession(ctx context.Context, req CreateSessionRequest) (CreateSessionResult, error) {
	prov, ok := normalizeSpawnProvider(req.Provider)
	if !ok {
		return CreateSessionResult{}, ErrBadRequest("provider ต้องเป็น claude, codex หรือ agy")
	}
	switch req.WorkspaceType {
	case "", "local":
	case "remote":
		// the launch folder is the room's own default; the target is only
		// ever told to the agent (remotews.go)
		if req.Remote == nil {
			return CreateSessionResult{}, ErrBadRequest("ห้องนี้ไม่มี remote workspace")
		}
		req.Workspace = ""
	default:
		return CreateSessionResult{}, ErrBadRequest("workspaceType ต้องเป็น local หรือ remote")
	}
	w, err := c.resolveSpawnWorkspace(strings.TrimSpace(req.Workspace), prov)
	if err != nil {
		return CreateSessionResult{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model != "" {
		if err := c.ValidateModel(prov, model); err != nil {
			return CreateSessionResult{}, err
		}
	}
	if model == "" && w.model != "" && (w.provider == "" || w.provider == prov || (w.provider == "gemini" && prov == "agy")) {
		model = w.model
	}
	if model == "" {
		model = c.defaultSpawnModel(prov, req.Role)
	}
	var prompt string
	if strings.TrimSpace(req.Prompt) != "" {
		prompt, err = cleanText(req.Prompt)
		if err != nil {
			return CreateSessionResult{}, err
		}
	}
	display := strings.TrimSpace(req.Name)
	if display != "" {
		display, err = cleanSessionName(display)
		if err != nil {
			return CreateSessionResult{}, err
		}
	}
	bin, args := c.spawnArgvRemote(prov, display, prompt, model, req.Role, req.Remote, req.RemoteAlso)
	if !c.cliInstalled(bin) {
		return CreateSessionResult{}, ErrConflict("ไม่พบ CLI ของ " + prov + " (" + bin + ") บนเครื่องนี้")
	}

	c.managedMu.Lock()
	defer c.managedMu.Unlock()

	all, running := c.managedRunning(ctx)
	if running >= maxManagedSessions {
		return CreateSessionResult{}, ErrConflict("เปิด session ค้างไว้เต็มจำนวนแล้ว กรุณาปิดบางอันก่อน")
	}
	// the user's own limit (userrules.go), counted under the same lock
	if req.MaxRunning > 0 && running >= req.MaxRunning {
		return CreateSessionResult{}, &APIError{403, "AIAGENT_RULES_MAX_SESSIONS", "เปิด session จากเว็บค้างไว้ได้สูงสุด " + strconv.Itoa(req.MaxRunning) + " อันตามกฎของ admin ปิดบางอันก่อน"}
	}

	slug := makeSlug(display, prov)
	workDir := w.dir
	branch := ""
	useWorktree := (req.Worktree == nil || *req.Worktree) && req.Remote == nil
	if useWorktree {
		wtDir, br, werr := c.createWorktree(ctx, w.dir, slug)
		if werr != nil {
			return CreateSessionResult{}, werr
		}
		workDir, branch = wtDir, br
	}
	switch prov {
	case "claude":
		c.trustFolder(workDir)
	case "codex":
		c.trustCodexFolder(workDir)
	}

	tmuxName := managedTmuxPrefix + slug
	// A detached tmux window is 80x24 and wraps a long message over many rows;
	// attaching a terminal resizes it, so give it a normal width from the start.
	tmuxArgs := []string{"new-session", "-d", "-s", tmuxName, "-n", "agent", "-x", strconv.Itoa(managedCols), "-y", strconv.Itoa(managedRows), "-c", workDir}
	if parentIDRE.MatchString(req.Parent) {
		tmuxArgs = append(tmuxArgs, "-e", ParentSessionEnv+"="+req.Parent)
	}
	if prov == "claude" {
		tmuxArgs = append(tmuxArgs, c.subagentTmuxArgs()...)
		tmuxArgs = append(append(tmuxArgs, "--"), c.claudeArgv(bin, args...)...)
	} else {
		tmuxArgs = append(append(tmuxArgs, "--", bin), args...)
	}
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := c.Runner.Run(tctx, c.TmuxPath, tmuxArgs...); err != nil {
		if branch != "" {
			_, _ = c.Runner.Run(context.Background(), "git", "-C", w.dir, "worktree", "remove", "--force", workDir)
			_, _ = c.Runner.Run(context.Background(), "git", "-C", w.dir, "branch", "-D", branch)
		}
		return CreateSessionResult{}, &APIError{statusShown, "AIAGENT_SPAWN_FAILED", "เปิด session ใน tmux ไม่สำเร็จ: " + trimErr(string(out))}
	}
	// Keep the pane when the agent exits, so the session stays on the List
	// with its last words instead of vanishing (relays do the same).
	_, _ = c.tmux(ctx, "set-option", "-w", "-t", "="+tmuxName+":", "remain-on-exit", "on")

	if display == "" {
		display = defaultManagedName(prov, repoID(w.dir), slug)
		// lists of many people's sessions stay readable: who opened it first
		if req.CreatedBy != "" {
			display = req.CreatedBy + " · " + display
		}
	}
	rec := managedSession{
		ID:          managedIDPrefix + slug,
		TmuxSession: tmuxName,
		Provider:    prov,
		Model:       model,
		Workspace:   w.name,
		RepoDir:     w.dir,
		WorkDir:     workDir,
		Branch:      branch,
		DisplayName: display,
		CreatedAt:   c.now().UTC(),

		CreatedBy:     req.CreatedBy,
		CreatedByRole: req.CreatedByRole,

		RemoteWorkspace: req.Remote,
	}
	all = append(all, rec)
	_ = c.saveManaged(all)
	c.invalidate()
	if prov == "agy" {
		c.enableAgyAutoAfterSpawn(tmuxName)
	}
	return CreateSessionResult{
		SessionID:   rec.ID,
		Provider:    rec.Provider,
		Model:       rec.Model,
		Workspace:   rec.Workspace,
		WorkDir:     rec.WorkDir,
		Branch:      rec.Branch,
		TmuxSession: rec.TmuxSession,
		DisplayName: rec.DisplayName,

		CreatedBy:     rec.CreatedBy,
		CreatedByRole: rec.CreatedByRole,

		RemoteWorkspace: rec.RemoteWorkspace,
	}, nil
}

func (c *Collector) defaultSpawnModel(prov, role string) string {
	isUser := role == RoleUser || c.IsUserRoom
	var defs ModelDefaults
	if c.ModelDefaults != nil {
		defs = c.ModelDefaults()
	}
	switch prov {
	case "claude":
		if isUser {
			if defs.ClaudeNew != "" && modelIDRE.MatchString(defs.ClaudeNew) {
				return defs.ClaudeNew
			}
			return DefaultClaudeNewModel
		}
		if c.DefaultModel != nil {
			if m := strings.TrimSpace(c.DefaultModel()); m != "" && modelIDRE.MatchString(m) {
				return m
			}
		}
		if defs.ClaudeAdmin != "" && modelIDRE.MatchString(defs.ClaudeAdmin) {
			return defs.ClaudeAdmin
		}
		return DefaultClaudeAdminModel
	case "agy":
		if defs.Agy != "" && modelIDRE.MatchString(defs.Agy) {
			return defs.Agy
		}
		return DefaultAgyModel
	case "codex":
		if c.CodexDefault != nil {
			return c.storedCodexDefault()
		}
		if defs.Codex != "" && modelIDRE.MatchString(defs.Codex) {
			return defs.Codex
		}
		return ""
	}
	return ""
}

// spawnArgv returns the fixed binary and argv for starting each CLI in auto
// mode with an optional initial prompt.
func (c *Collector) spawnArgv(provider, name, prompt string) (string, []string) {
	return c.spawnArgvModel(provider, name, prompt, "")
}

func (c *Collector) spawnArgvModel(provider, name, prompt, model string) (string, []string) {
	return c.spawnArgvForRole(provider, name, prompt, model, "")
}

func (c *Collector) spawnArgvForRole(provider, name, prompt, model, role string) (string, []string) {
	return c.spawnArgvRemote(provider, name, prompt, model, role, nil, nil)
}

// spawnArgvRemote is spawnArgvForRole for a session that works on a remote
// workspace: the fixed block (remotews.go) goes to the CLI with the room's
// rules, after them. Antigravity has no instruction slot, so its block leads
// the first prompt.
func (c *Collector) spawnArgvRemote(provider, name, prompt, model, role string, rw *RemoteWorkspace, also []RemoteWorkspace) (string, []string) {
	model = strings.TrimSpace(model)
	switch provider {
	case "claude":
		if model == "" {
			model = c.defaultSpawnModel("claude", role)
		}
		args := append(c.agentMCPArgs("claude"), autoApproveArgs("claude", c.autoApproveOn())...)
		if d := c.roomHooksDir(); d != "" {
			args = withClaudeHooks(args, d)
		}
		if model != "" && validModelName(model) {
			args = append(args, "--model", model)
		}
		// a name that starts with a dash would be read as the next flag
		if name != "" && !strings.HasPrefix(name, "-") {
			args = append(args, "--name", name)
		}
		// the room's rules, in the system prompt from a file the room cannot change
		if f := c.roomRulesFile(); f != "" {
			args = append(args, "--append-system-prompt-file", f)
		}
		if rw != nil {
			args = append(args, "--append-system-prompt", remoteInstructionBlock(*rw, also))
		}
		if prompt != "" {
			args = append(args, prompt)
		}
		return c.ClaudeBin(), args
	case "codex":
		args := append(c.agentMCPArgs("codex"), "--no-daemon")
		// --approve-for-me runs in the workspace-write sandbox itself, and
		// Codex 0.172 refuses --sandbox next to it (exits 2)
		if auto := autoApproveArgs("codex", c.autoApproveOn()); len(auto) > 0 {
			args = append(args, auto...)
		} else {
			args = append(args, "--sandbox", "workspace-write")
		}
		if d := c.roomHooksDir(); d != "" {
			args = append(args, codexHookArgs(d)...)
		}
		m := ""
		if model != "" && modelIDRE.MatchString(model) && !claudeModelRE.MatchString(model) {
			if list := c.CodexModels(); len(list) > 0 {
				for _, cm := range list {
					if cm.ID == model {
						m = model
						break
					}
				}
			} else {
				m = model
			}
		}
		if m == "" {
			m = c.defaultSpawnModel("codex", role)
		}
		if m != "" && modelIDRE.MatchString(m) {
			args = append(args, "-m", m)
		}
		// the room's rules, then the shared skills index and base rules, as
		// developer instructions, above any AGENTS.md
		text := c.roomInstructions()
		if rw != nil {
			text = strings.TrimSpace(text + "\n\n" + remoteInstructionBlock(*rw, also))
		}
		if text != "" {
			args = append(args, "-c", "developer_instructions="+tomlString(text))
		}
		if prompt != "" {
			args = append(args, prompt)
		}
		return c.codexBin(), args
	default: // agy
		args := autoApproveArgs("agy", c.autoApproveOn())
		if d := c.roomHooksDir(); d != "" {
			_ = writeAgyHooks(c.serviceHome(), d) // best effort: the rules text still says the same
		}
		m := model
		if m == "" {
			m = c.defaultSpawnModel("agy", role)
		}
		if m != "" && validModelName(m) && !claudeModelRE.MatchString(m) {
			if list := c.AgyModels(); len(list) > 0 {
				for _, am := range list {
					if am.ID == m {
						args = append(args, "--model", m)
						break
					}
				}
			} else {
				args = append(args, "--model", m)
			}
		}
		if rw != nil {
			prompt = strings.TrimSpace(remoteInstructionBlock(*rw, also) + "\n\n" + prompt)
		}
		if prompt != "" {
			args = append(args, "-i", prompt)
		}
		return agyBin(), args
	}
}

// isGitRepo reports whether dir is inside a git work tree.
func (c *Collector) isGitRepo(ctx context.Context, dir string) bool {
	gctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := c.Runner.Run(gctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func (c *Collector) createWorktree(ctx context.Context, repoDir, slug string) (string, string, error) {
	if !c.isGitRepo(ctx, repoDir) {
		return "", "", ErrConflict("โฟลเดอร์ " + filepath.Base(repoDir) + " ไม่ใช่ git repository จึงสร้าง worktree ไม่ได้ (เอาติ๊ก worktree ออกเพื่อเปิดตรงในโฟลเดอร์)")
	}
	gctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	wtRoot := filepath.Join(repoDir, ".worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
			// systemd's ProtectSystem=strict or ProtectHome=read-only, or plain
			// permissions: name the folder and what lets the service write it
			return "", "", ErrConflict("service นี้เขียนโฟลเดอร์ " + repoDir + " ไม่ได้ จึงสร้าง worktree ไม่ได้: เพิ่ม ReadWritePaths=" + repoDir + " ใน systemd unit ของ aiagent (หรือให้สิทธิ์เขียน) แล้ว restart service")
		}
		return "", "", &APIError{500, "AIAGENT_WORKTREE_FAILED", "สร้างโฟลเดอร์ .worktrees ไม่ได้: " + err.Error()}
	}
	wtDir := filepath.Join(wtRoot, slug)
	branch := "aiagent/" + slug
	if out, err := c.Runner.Run(gctx, "git", "-C", repoDir, "worktree", "add", "-b", branch, wtDir, "HEAD"); err != nil {
		return "", "", &APIError{statusShown, "AIAGENT_WORKTREE_FAILED", "สร้าง git worktree ไม่สำเร็จ: " + trimErr(string(out))}
	}
	return wtDir, branch, nil
}

func defaultManagedName(provider, repo, slug string) string {
	switch provider {
	case "codex":
		return "Codex · " + repo + " (" + slug + ")"
	case "agy":
		return "Antigravity · " + repo + " (" + slug + ")"
	default:
		return "Claude · " + repo + " (" + slug + ")"
	}
}

// managedRunning returns every spawned-session record — an ended one is kept
// until the user removes it — and how many of them still run an agent, which
// is what the limit counts.
func (c *Collector) managedRunning(ctx context.Context) ([]managedSession, int) {
	all := c.loadManaged()
	if len(all) == 0 {
		return nil, 0
	}
	tm := c.readTmux(ctx)
	n := 0
	for _, m := range all {
		if managedAlive(tm, m.TmuxSession) {
			n++
		}
	}
	return all, n
}

// managedAlive: the session exists and its agent pane runs an agent CLI.
func managedAlive(tm tmuxState, name string) bool {
	_, up := tm.sessions[name]
	return up && !tm.paneDead[name] && agentReady(tm.agentCmd[name])
}

// endedManaged describes a spawned session that no longer runs its agent.
func (c *Collector) endedManaged(ctx context.Context, tm tmuxState, m managedSession) EndedSession {
	e := EndedSession{
		CreatedBy: m.CreatedBy, CreatedByRole: m.CreatedByRole, RemoteWorkspace: m.RemoteWorkspace,
		SessionID: m.ID, DisplayName: m.DisplayName, Provider: m.Provider, Model: m.Model,
		Workspace: m.Workspace, WorkDir: m.WorkDir, Branch: m.Branch, TmuxSession: m.TmuxSession,
	}
	if !m.CreatedAt.IsZero() {
		t := m.CreatedAt
		e.StartedAt = &t
	}
	if _, up := tm.sessions[m.TmuxSession]; !up {
		e.Gone = true
		return e
	}
	if tm.paneDead[m.TmuxSession] {
		if n, err := strconv.Atoi(tm.deadStatus[m.TmuxSession]); err == nil {
			e.ExitStatus = &n
		}
	} else {
		e.Command = tm.agentCmd[m.TmuxSession]
	}
	e.LastLines = lastScreenLines(c.paneScreen(ctx, m.TmuxSession), 8)
	return e
}

// RemoveEnded closes one ended spawned session for good: it kills that
// aiagent-ws-* tmux session (if it is still there) and drops the record. The
// worktree and branch are left alone; they may hold the agent's work.
func (c *Collector) RemoveEnded(ctx context.Context, id string) error {
	if !c.isManaged(id) {
		return c.removeStopped(ctx, id) // not opened from here: off the lists only (autoclose.go)
	}
	c.managedMu.Lock()
	defer c.managedMu.Unlock()
	all := c.loadManaged()
	idx := -1
	for i, m := range all {
		if m.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return ErrNotFound("ไม่พบ session นี้ในรายการที่เปิดจากที่นี่")
	}
	m := all[idx]
	if !strings.HasPrefix(m.TmuxSession, managedTmuxPrefix) {
		return ErrBadRequest("session นี้ไม่ได้เปิดจากที่นี่")
	}
	tm := c.readTmux(ctx)
	if managedAlive(tm, m.TmuxSession) {
		return ErrConflict(m.DisplayName + " ยังทำงานอยู่ ใช้ปุ่มหยุดแทน")
	}
	if _, up := tm.sessions[m.TmuxSession]; up {
		if out, err := c.tmux(ctx, "kill-session", "-t", "="+m.TmuxSession); err != nil {
			return &APIError{statusShown, "AIAGENT_REMOVE_FAILED", "ปิด session ใน tmux ไม่สำเร็จ: " + trimErr(out)}
		}
	}
	kept := append(append([]managedSession(nil), all[:idx]...), all[idx+1:]...)
	if err := c.saveManaged(kept); err != nil {
		return err
	}
	c.invalidate()
	return nil
}

func (c *Collector) isManaged(id string) bool {
	c.managedMu.Lock()
	defer c.managedMu.Unlock()
	for _, m := range c.loadManaged() {
		if m.ID == id {
			return true
		}
	}
	return false
}

// mergeManaged attaches managed tmux metadata to discovered Claude/Codex
// sessions (so web/app can message, stop and answer them) and adds live entries
// for managed sessions whose transcript is not listed separately (agy, or newly
// spawned claude/codex sessions before their first transcript line). A
// managed session whose agent is no longer running is returned as ended, and
// its record is kept until the user removes it (RemoveEnded).
func (c *Collector) mergeManaged(ctx context.Context, sessions []Session, tm tmuxState, pt procTable) ([]Session, []EndedSession) {
	all := c.loadManaged()
	if len(all) == 0 {
		return sessions, nil
	}
	home := c.serviceHome()
	var ended []EndedSession
	for _, m := range all {
		if !managedAlive(tm, m.TmuxSession) {
			ended = append(ended, c.endedManaged(ctx, tm, m))
			continue
		}
		panePid := tm.agentPid[m.TmuxSession]
		workClean := filepath.Clean(m.WorkDir)
		workReal := canonicalDir(m.WorkDir)
		matched := false
		for i := range sessions {
			ss := &sessions[i]
			if !ss.Live {
				continue
			}
			byPid := panePid > 0 && ss.Pid > 0 && pt.descendsFrom(ss.Pid, panePid)
			byDir := ss.Cwd != "" && sameWorkspaceDir(ss.Cwd, workClean, workReal) && managedMatchesRuntime(m.Provider, ss.RuntimeType)
			if !byPid && !byDir {
				continue
			}
			matched = true
			ss.managedTmux = m.TmuxSession
			ss.CreatedBy, ss.CreatedByRole = m.CreatedBy, m.CreatedByRole
			ss.RemoteWorkspace = m.RemoteWorkspace
			if ss.Workspace == "" {
				ss.Workspace = m.Workspace
			}
			if ss.GitBranch == "" && m.Branch != "" {
				ss.GitBranch = m.Branch
			}
			if ss.Model == "" && m.Model != "" {
				ss.Model = m.Model
			}
			if ss.Pid == 0 && panePid > 0 {
				ss.Pid = panePid
			}
			c.panePrompt(ctx, ss, m.TmuxSession)
			break
		}
		if matched {
			continue
		}
		rt, provID := managedRuntime(m.Provider)
		s := Session{
			SessionID:    m.ID,
			RuntimeType:  rt,
			ProviderID:   provID,
			DisplayName:  m.DisplayName,
			Owner:        filepath.Base(home),
			Cwd:          m.WorkDir,
			RepoID:       repoID(m.RepoDir),
			Workspace:    m.Workspace,
			GitBranch:    m.Branch,
			Model:        m.Model,
			Status:       StatusIdle,
			ActivityType: ActivityIdle,
			Live:         true,
			LiveEvidence: "process",
			Pid:          panePid,
			Kind:         "interactive",
			Usage:        Usage{Source: "notCounted"},
			managedTmux:  m.TmuxSession,

			CreatedBy:     m.CreatedBy,
			CreatedByRole: m.CreatedByRole,

			RemoteWorkspace: m.RemoteWorkspace,
		}
		if !m.CreatedAt.IsZero() {
			t := m.CreatedAt
			s.StartedAt = &t
			s.LastEventAt = &t
		}
		if m.Provider == "agy" {
			if path, started, last, model := agyTranscript(home, m.WorkDir); path != "" {
				s.sourcePath = path
				if model != "" {
					s.Model = model
				}
				if !started.IsZero() {
					t := started
					s.StartedAt = &t
				}
				if !last.IsZero() {
					t := last
					s.LastEventAt = &t
				}
			}
		}
		screen := c.paneScreen(ctx, m.TmuxSession)
		p := parsePrompt(screen)
		switch {
		case m.Provider == "agy" && strings.Contains(screen, "not signed in"):
			s.Title = "ยังไม่ได้ login"
		case paneOnDialog(screen, m.Provider == "agy"):
			s.Prompt = p
			s.Status, s.Title = StatusNeedsInput, "รอคำตอบในหน้าต่าง tmux"
		case m.Provider == "agy" && agyBusy(screen):
			s.Status = StatusRunning
		}
		sessions = append(sessions, s)
	}
	return sessions, ended
}

func managedMatchesRuntime(provider, runtimeType string) bool {
	switch provider {
	case "claude":
		return runtimeType == "claudeCode"
	case "codex":
		return runtimeType == "codexCli"
	case "agy":
		return runtimeType == "agyCli"
	}
	return false
}

func managedRuntime(provider string) (runtimeType, providerID string) {
	switch provider {
	case "codex":
		return "codexCli", "openai"
	case "agy":
		return "agyCli", "google"
	default:
		return "claudeCode", "anthropic"
	}
}

// sendManaged types a message into a managed tmux pane after re-verifying the
// active pane runs an allowed agent CLI.
func (c *Collector) sendManaged(ctx context.Context, tmuxSession, message string) error {
	defer c.lockSend("managed:" + tmuxSession)()
	tm := c.readTmux(ctx)
	if _, ok := tm.sessions[tmuxSession]; !ok {
		return ErrConflict("session " + tmuxSession + " ปิดไปแล้ว")
	}
	cmd := tm.agentCmd[tmuxSession]
	if !agentReady(cmd) {
		return ErrConflict("หน้าต่างนี้กำลังรัน " + cmd + " ซึ่งไม่ใช่ CLI ของ AI agent จึงไม่พิมพ์เข้าไป")
	}
	pane := tmuxPane(tmuxSession)
	tmux := func(args ...string) (string, error) { return c.tmux(ctx, args...) }
	agent := paneAgent(nil, cmd, 0)
	err := Typer{
		Claude: agent == "claude",
		Agy:    agent == "gemini",
		Tmux:   tmux,
		Sleep:  c.sleep,
		Pane:   pane,
		Type: func(s string) error {
			return c.pasteToPane(ctx, pane, s)
		},
		PaneSize:  PaneSizeFrom(tmux, pane),
		OnCleared: func(d string) { noteClearedDraft(ctx, d) },
	}.Submit(message)
	if err != nil {
		var ns *ErrNotSubmitted
		var od *ErrOnDialog
		var td *ErrTypedIntoDialog
		switch {
		case errors.As(err, &ns):
			return errNotSubmittedFor(ns)
		case errors.As(err, &od):
			return &APIError{409, "AIAGENT_DIALOG", "agent กำลังแสดงคำถามอยู่ ถ้าพิมพ์จะกลายเป็นคำตอบ — ตอบคำถามนั้นก่อนแล้วส่งใหม่"}
		case errors.As(err, &td):
			return typedIntoDialogError()
		}
	}
	return err
}

// pasteToPane puts text in a pane as one bracketed paste: tmux load-buffer from
// stdin, then paste-buffer -p. Multi-line text stays in the input box, and a
// long one is not cut the way typed keys are (Collector.submit). Only a runner
// that cannot feed stdin falls back to send-keys -l.
func (c *Collector) pasteToPane(ctx context.Context, pane, text string) error {
	if _, ok := c.Runner.(dirRunner); ok {
		buf := "aiagent-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if _, err := c.runIn(ctx, "", text, c.TmuxPath, "load-buffer", "-b", buf, "-"); err != nil {
			return err
		}
		if _, err := c.tmux(ctx, "paste-buffer", "-b", buf, "-d", "-p", "-t", pane); err != nil {
			_, _ = c.tmux(ctx, "delete-buffer", "-b", buf)
			return err
		}
		return nil
	}
	_, err := c.tmux(ctx, "send-keys", "-t", pane, "-l", "--", text)
	return err
}

func (c *Collector) stopManaged(ctx context.Context, tmuxSession string) error {
	_, err := c.tmux(ctx, "kill-session", "-t", "="+tmuxSession)
	c.managedMu.Lock()
	all := c.loadManaged()
	kept := all[:0]
	for _, m := range all {
		if m.TmuxSession != tmuxSession {
			kept = append(kept, m)
		}
	}
	if len(kept) != len(all) {
		_ = c.saveManaged(kept)
	}
	c.managedMu.Unlock()
	c.invalidate()
	return err
}

// managedCols and managedRows: the size of a managed session opened with no
// terminal attached (tmux would make it 80x24).
const (
	managedCols = 200
	managedRows = 50
)

// ManagedSessionIDFromTmux is the session id of an agent the web started, from
// the name of the tmux session it runs in ("" for any other name). Antigravity
// sets no session variable, so this is how `aiagent review` finds its session.
func ManagedSessionIDFromTmux(name string) string {
	slug := strings.TrimPrefix(name, managedTmuxPrefix)
	if slug == name || slug == "" || slugCleanRE.MatchString(slug) {
		return ""
	}
	return managedIDPrefix + slug
}
