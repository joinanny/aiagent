// internal/world/setup.go
//
// The setup wizard's one status call, GET /aiagent/api/setup/status (admin
// only): what a new user still has to do before a session can start. It is
// read only: it never installs, signs in or edits a workspace. It reuses the
// lookups behind /clis and /accounts, and keeps its answer for five seconds,
// since the two sign-in checks are the CLIs' own slow commands.
package world

import (
	"context"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

const setupCacheTTL = 5 * time.Second

// setupServer says what this service is and whether it can run sessions.
type setupServer struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	OSUsers bool   `json:"osUsers"`
	Tmux    bool   `json:"tmux"`
}

// setupProvider is one agent CLI. Installed means its binary was found; it is
// never read from the sign-in detail text.
type setupProvider struct {
	Provider  string `json:"provider"`
	Label     string `json:"label"`
	Installed bool   `json:"installed"`
	Path      string `json:"path"`
	Version   string `json:"version"`
	LoggedIn  bool   `json:"loggedIn"`
	Email     string `json:"email"`
	Detail    string `json:"detail"`
}

type setupStatus struct {
	Server          setupServer     `json:"server"`
	Providers       []setupProvider `json:"providers"`
	Workspaces      int             `json:"workspaces"`
	CanStartSession bool            `json:"canStartSession"`
	Next            string          `json:"next"`
}

// setupCache holds the last status for setupCacheTTL. freshAt records, per
// identity, when a ?fresh=1 read last rebuilt it, so that is allowed once per
// window too.
type setupCache struct {
	mu      sync.Mutex
	clock   func() time.Time
	have    bool
	at      time.Time
	val     setupStatus
	freshAt map[string]time.Time
}

var setupLabels = map[string]string{
	"claude": "Claude Code",
	"codex":  "Codex",
	"agy":    "Gemini (Antigravity)",
}

func (s *Service) handleSetupStatus(c fiber.Ctx) error {
	return c.JSON(okEnv(s.setupStatusFor(c.Context(), identity(c), c.Query("fresh") == "1")))
}

// setupStatusFor returns the cached status unless it has expired, or a fresh
// read is allowed for this identity. The lock is held while the status is
// built, so concurrent polls wait for one build instead of running it again.
func (s *Service) setupStatusFor(ctx context.Context, who Identity, fresh bool) setupStatus {
	sc := &s.setup
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.clock == nil {
		sc.clock = time.Now
	}
	now := sc.clock()
	key := who.Role + "/" + who.UserID
	last, seen := sc.freshAt[key]
	allowFresh := fresh && (!seen || now.Sub(last) >= setupCacheTTL)
	if allowFresh {
		if sc.freshAt == nil {
			sc.freshAt = map[string]time.Time{}
		}
		sc.freshAt[key] = now
	}
	if sc.have && !allowFresh && now.Sub(sc.at) < setupCacheTTL {
		return sc.val
	}
	sc.val = s.buildSetupStatus(ctx)
	sc.at, sc.have = now, true
	return sc.val
}

func (s *Service) buildSetupStatus(ctx context.Context) setupStatus {
	c := s.Collector
	providers := c.setupProviders(ctx)
	workspaces := len(c.Workspaces)
	tmux := c.setupTmux(ctx)
	st := setupStatus{
		Server: setupServer{
			Version: Version,
			OS:      runtime.GOOS,
			OSUsers: s.OSUsers != nil,
			Tmux:    tmux,
		},
		Providers:  providers,
		Workspaces: workspaces,
		Next:       setupNext(providers, workspaces, tmux),
	}
	st.CanStartSession = st.Server.Tmux && workspaces >= 1 && setupSignedIn(providers)
	return st
}

// setupProviders reads the three CLIs. Installed is the /clis lookup, and the
// sign-in check runs only for an installed CLI, through the same functions
// /accounts uses. It never calls loginFlow, which can end a login in progress.
func (c *Collector) setupProviders(ctx context.Context) []setupProvider {
	found := map[string]CLIInfo{}
	for _, cli := range c.InstalledCLIs(ctx) {
		found[cli.Name] = cli
	}
	out := make([]setupProvider, 0, len(setupLabels))
	for _, name := range []string{"claude", "codex", "agy"} {
		p := setupProvider{Provider: name, Label: setupLabels[name]}
		info, ok := found[name]
		if !ok {
			p.Detail = statusDetail(exec.ErrNotFound)
			out = append(out, p)
			continue
		}
		p.Installed, p.Path, p.Version = true, info.Path, info.Version
		var a Account
		switch name {
		case "claude":
			a = c.claudeAccount(ctx)
		case "codex":
			a = c.codexAccount(ctx)
		default:
			a = c.agyAccount()
		}
		p.LoggedIn, p.Email, p.Detail = a.LoggedIn, a.Email, a.Detail
		out = append(out, p)
	}
	return out
}

// setupTmux is the same tmux binary, through the same runner, that the
// session spawner starts sessions with.
func (c *Collector) setupTmux(ctx context.Context) bool {
	_, err := c.tmux(ctx, "-V")
	return err == nil
}

// setupSignedIn: at least one CLI is both installed and signed in.
func setupSignedIn(ps []setupProvider) bool {
	for _, p := range ps {
		if p.Installed && p.LoggedIn {
			return true
		}
	}
	return false
}

// setupNext is the first step still missing. Without tmux no session can be
// started, so it comes right after the CLIs: a status that said "ready" there
// would send the person to a button that cannot work.
func setupNext(ps []setupProvider, workspaces int, tmux bool) string {
	installed := false
	for _, p := range ps {
		installed = installed || p.Installed
	}
	switch {
	case !installed:
		return "install_cli"
	case !tmux:
		return "install_tmux"
	case !setupSignedIn(ps):
		return "login"
	case workspaces < 1:
		return "add_workspace"
	}
	return "ready"
}
