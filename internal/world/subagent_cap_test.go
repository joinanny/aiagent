package world

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	envSubModel = "CLAUDE_CODE_SUBAGENT_MODEL="
	envSubForce = "CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1"
)

// subEnvOf picks the sub-agent variables out of the "-e NAME=value" pairs of a
// tmux new-session call. Each is its own argv element: never one shell string.
func subEnvOf(t *testing.T, call []string) (model string, force bool) {
	t.Helper()
	for i, a := range call {
		if a == "--" {
			break
		}
		if i == 0 || call[i-1] != "-e" {
			continue
		}
		switch {
		case strings.HasPrefix(a, envSubModel):
			model = strings.TrimPrefix(a, envSubModel)
		case a == envSubForce:
			force = true
		case strings.HasPrefix(a, "CLAUDE_CODE_SUBAGENT_MODEL_FORCE="):
			t.Fatalf("FORCE must be exactly 1, got %q", a)
		}
	}
	return
}

func TestSubagentEnvOffUsesTheSmallTierNotForced(t *testing.T) {
	got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5"})
	if !slices.Equal(got, []string{envSubModel + "claude-haiku-5-5"}) {
		t.Fatalf("env = %v", got)
	}
	// a small tier that is not a model id never reaches an environment
	if got := subagentEnv(ModelTiers{ClaudeSmall: "--bad value"}); !slices.Equal(got, []string{envSubModel + DefaultClaudeSmallModel}) {
		t.Fatalf("bad small tier: env = %v", got)
	}
}

func TestSubagentEnvCapForcesTheCap(t *testing.T) {
	got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5", ClaudeSubagentCap: "sonnet"})
	if !slices.Equal(got, []string{envSubModel + "sonnet", envSubForce}) {
		t.Fatalf("env = %v", got)
	}
	// a cap hand-edited into policy.json that is not a model id is off
	for _, bad := range []string{"-x", "Sonnet!", "a b", "$(id)", "x;y", strings.Repeat("a", 65)} {
		if got := subagentEnv(ModelTiers{ClaudeSmall: "claude-haiku-5-5", ClaudeSubagentCap: bad}); !slices.Equal(got, []string{envSubModel + "claude-haiku-5-5"}) {
			t.Fatalf("cap %q: env = %v", bad, got)
		}
	}
}

func TestCleanDropsABadCap(t *testing.T) {
	tt := ModelTiers{ClaudeSubagentCap: "--model"}
	tt.clean()
	if tt.ClaudeSubagentCap != "" {
		t.Fatalf("cap = %q", tt.ClaudeSubagentCap)
	}
	tt = ModelTiers{ClaudeSubagentCap: "haiku"}
	tt.clean()
	if tt.ClaudeSubagentCap != "haiku" {
		t.Fatalf("cap = %q", tt.ClaudeSubagentCap)
	}
}

func firstNewSession(t *testing.T, e *env, match func([]string) bool) []string {
	t.Helper()
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" && match(c) {
			return c
		}
	}
	t.Fatal("no matching new-session call")
	return nil
}

// A session started by aiagent (admin, shared mode, the Mac) gets the variable
// as its own tmux -e argument; the cap, when set, forces it.
func TestSpawnedClaudeSessionCarriesTheSubagentModel(t *testing.T) {
	e := newEnv(t)
	e.col.Workspaces = []workspaceEntry{{name: "w", session: "w", dir: t.TempDir(), provider: "claude"}}
	no := false
	spawn := func() []string {
		e.runner.calls = nil
		if _, err := e.col.CreateSession(context.Background(), CreateSessionRequest{Workspace: "w", Provider: "claude", Worktree: &no, Role: RoleAdmin}); err != nil {
			t.Fatal(err)
		}
		return firstNewSession(t, e, func([]string) bool { return true })
	}
	if m, f := subEnvOf(t, spawn()); m != DefaultClaudeSmallModel || f {
		t.Fatalf("off: model %q force %v", m, f)
	}
	e.col.SubagentEnv = func() []string { return subagentEnv(ModelTiers{ClaudeSubagentCap: "sonnet"}) }
	if m, f := subEnvOf(t, spawn()); m != "sonnet" || !f {
		t.Fatalf("cap: model %q force %v", m, f)
	}
}

func TestPMHelperAndWakeCarryTheSubagentModel(t *testing.T) {
	e, _, _, _, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	e.col.SubagentEnv = func() []string { return subagentEnv(ModelTiers{ClaudeSubagentCap: "haiku"}) }
	creds := filepath.Join(e.home, ".claude", ".credentials.json")
	writeFile(t, creds, strings.Replace(rootCredsJSON, "1765230000000", strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10), 1))
	e.svc.keepRootClaude(context.Background(), time.Now())
	c := firstNewSession(t, e, func(c []string) bool { return slices.Contains(c, "--no-session-persistence") })
	if m, f := subEnvOf(t, c); m != "haiku" || !f {
		t.Fatalf("PM helper: model %q force %v in %v", m, f, c)
	}
}

func TestWakeCarriesTheSubagentModel(t *testing.T) {
	e := newEnv(t)
	e.col.SubagentEnv = func() []string { return subagentEnv(ModelTiers{ClaudeSubagentCap: "sonnet"}) }
	tok, _ := e.store.Enable("test")
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", outboxSession+".jsonl"),
		`{"type":"user","timestamp":"2026-11-04T10:00:00Z","message":{"role":"user","content":"x"}}`+"\n")
	if code, m, _ := e.do(t, "POST", "/aiagent/api/sessions/"+outboxSession+"/resume", tok, ""); code != 200 {
		t.Fatalf("resume: %d %v", code, m)
	}
	c := firstNewSession(t, e, isWake)
	if m, f := subEnvOf(t, c); m != "sonnet" || !f {
		t.Fatalf("wake: model %q force %v in %v", m, f, c)
	}
}

// The tiers form posts the cap with the other tiers. Admin only, validated,
// audited; a client that does not know the field leaves it alone.
func TestTiersCapRoundTripGuardAndAudit(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("bob", "")
	if err != nil {
		t.Fatal(err)
	}
	post := func(tok, body string) (int, string) {
		e.svc.lastWrite = time.Time{}
		code, _, raw := e.do(t, "POST", apiPrefix+"/policy/tiers", tok, body)
		return code, raw
	}
	base := `"claudeTop":"claude-opus-5-5","claudeSmall":"claude-haiku-5-5"`
	if code, raw := post(user, `{`+base+`,"claudeSubagentCap":"sonnet"}`); code != 403 {
		t.Fatalf("a user set the cap: %d %s", code, raw)
	}
	for _, bad := range []string{"--dangerously", "gpt-6.1-sol", "claude-sonnet-5-5; id", "nonsense", "$(id)"} {
		if code, raw := post(admin, `{`+base+`,"claudeSubagentCap":"`+bad+`"}`); code != 400 {
			t.Fatalf("cap %q = %d %s, want 400", bad, code, raw)
		}
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "" {
		t.Fatalf("a refused cap was stored: %q", got)
	}
	if code, raw := post(admin, `{`+base+`,"claudeSubagentCap":"sonnet"}`); code != 200 || !strings.Contains(raw, `"claudeSubagentCap":"sonnet"`) {
		t.Fatalf("set cap: %d %s", code, raw)
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "sonnet" {
		t.Fatalf("stored cap = %q", got)
	}
	// an older page that does not send the field keeps the cap
	if code, raw := post(admin, `{`+base+`}`); code != 200 {
		t.Fatalf("no cap field: %d %s", code, raw)
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "sonnet" {
		t.Fatalf("a post without the field changed the cap: %q", got)
	}
	// "" is off
	if code, raw := post(admin, `{`+base+`,"claudeSubagentCap":""}`); code != 200 {
		t.Fatalf("off: %d %s", code, raw)
	}
	if got := e.svc.LoadPolicy().Tiers.ClaudeSubagentCap; got != "" {
		t.Fatalf("cap after off = %q", got)
	}
	// audited like the other tiers: the change is one intent and one result
	b, _ := os.ReadFile(e.auditFP)
	if n := strings.Count(string(b), "aiagent.modelTiers"); n < 8 {
		t.Fatalf("audit has %d modelTiers records, want an intent and a result for each of 4 writes", n)
	}
}

// Rooms: the launcher reads the cap from a file next to subagent-model.
func TestRoomPublishesTheSubagentCapFile(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	e.svc.StartRooms(context.Background())
	read := func() string {
		b, err := os.ReadFile(filepath.Join(o.ModelDir, "subagent-cap"))
		if err != nil {
			t.Fatalf("subagent-cap: %v", err)
		}
		return strings.TrimSpace(string(b))
	}
	if got := read(); got != "" {
		t.Fatalf("cap file with the cap off = %q", got)
	}
	tiers := e.svc.LoadPolicy().Tiers
	tiers.ClaudeSubagentCap = "sonnet"
	if _, err := e.svc.SetModelTiers(tiers); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "sonnet" {
		t.Fatalf("cap file = %q", got)
	}
	// the room's own aiagent reads the host's tiers, the cap with them
	b, _ := os.ReadFile(filepath.Join(o.ModelDir, "defaults.json"))
	if !strings.Contains(string(b), `"claudeSubagentCap":"sonnet"`) {
		t.Fatalf("defaults.json lacks the cap: %s", b)
	}
}

// packaging/agent-loop.sh: the cap file wins and forces; a bad or missing file
// is off; nothing from the file is ever run.
func TestRoomLoopReadsTheSubagentCapSafely(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	m := regexp.MustCompile(`(?s)# subagent:begin\n(.*?)# subagent:end`).FindStringSubmatch(launcherScript(t, "agent-loop.sh"))
	if m == nil {
		t.Fatal("no # subagent:begin ... # subagent:end block in agent-loop.sh")
	}
	run := func(model, capv string, inheritForce bool) string {
		dir := t.TempDir()
		mf, cf := filepath.Join(dir, "subagent-model"), filepath.Join(dir, "subagent-cap")
		if model != "-" {
			writeFile(t, mf, model)
		}
		if capv != "-" {
			writeFile(t, cf, capv)
		}
		cmd := exec.Command("bash", "-c", "set -u\n"+m[1]+"\nsubagent_env\necho \"m=${CLAUDE_CODE_SUBAGENT_MODEL-unset} f=${CLAUDE_CODE_SUBAGENT_MODEL_FORCE-unset}\"")
		cmd.Env = append(os.Environ(), "AIAGENT_SUBAGENT_MODEL_FILE="+mf, "AIAGENT_SUBAGENT_CAP_FILE="+cf, "PWNED="+filepath.Join(dir, "pwned"))
		if inheritForce {
			cmd.Env = append(cmd.Env, "CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1")
		} else {
			cmd.Env = append(cmd.Env, "CLAUDE_CODE_SUBAGENT_MODEL_FORCE=")
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
			t.Fatal("the cap file ran a command")
		}
		return strings.TrimSpace(string(out))
	}
	for _, tt := range []struct {
		model, capv string
		force       bool
		want        string
	}{
		{"claude-haiku-5-5\n", "\n", false, "m=claude-haiku-5-5 f=unset"},
		{"claude-haiku-5-5\n", "-", false, "m=claude-haiku-5-5 f=unset"},
		{"-", "-", false, "m=claude-haiku-5-5 f=unset"},
		{"claude-haiku-5-5\n", "sonnet\n", false, "m=sonnet f=1"},
		{"claude-haiku-5-5\n", "claude-sonnet-5-5", false, "m=claude-sonnet-5-5 f=1"},
		// the cap turned off drops a FORCE left in the environment
		{"claude-haiku-5-5\n", "\n", true, "m=claude-haiku-5-5 f=unset"},
		// not a model id: off, never run, never exported
		{"claude-haiku-5-5\n", "$(touch $PWNED)\n", false, "m=claude-haiku-5-5 f=unset"},
		{"claude-haiku-5-5\n", "-x\n", false, "m=claude-haiku-5-5 f=unset"},
		{"claude-haiku-5-5\n", "Sonnet\n", false, "m=claude-haiku-5-5 f=unset"},
		{"claude-haiku-5-5\n", "a b\n", false, "m=claude-haiku-5-5 f=unset"},
	} {
		if got := run(tt.model, tt.capv, tt.force); got != tt.want {
			t.Errorf("model %q cap %q force %v: got %q, want %q", tt.model, tt.capv, tt.force, got, tt.want)
		}
	}
}
