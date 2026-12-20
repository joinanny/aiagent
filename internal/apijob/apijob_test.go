package apijob

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "sk-ant-api03-FAKE-NOT-A-REAL-KEY-ABCDEFGHIJ-0000000000000000000000000000000000"

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestValidateKey(t *testing.T) {
	cases := []struct {
		name, key string
		ok        bool
	}{
		{"good", testKey, true},
		{"wrong prefix", "sk-proj-" + strings.Repeat("a", 70), false},
		{"short", "sk-ant-abc", false},
		{"newline", testKey + "\n", false},
		{"space inside", testKey[:30] + " " + testKey[30:], false},
		{"too long", "sk-ant-" + strings.Repeat("a", 400), false},
		{"quote", testKey[:30] + "'" + testKey[31:], false},
		{"empty", "", false},
	}
	for _, c := range cases {
		err := ValidateKey(c.key)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v want ok=%v", c.name, err, c.ok)
		}
		if err != nil && len(c.key) > 20 && strings.Contains(err.Error(), c.key[:20]) {
			t.Errorf("%s: error echoes the key: %v", c.name, err)
		}
	}
}

func TestKeyStoreSetStatusRemove(t *testing.T) {
	s := newStore(t)
	if set, _ := s.KeyStatus(); set {
		t.Fatal("fresh store has a key")
	}
	if err := s.SetKey(testKey); err != nil {
		t.Fatal(err)
	}
	set, last4 := s.KeyStatus()
	if !set || last4 != "ZZ"[:0]+testKey[len(testKey)-4:] {
		t.Fatalf("status = %v %q", set, last4)
	}
	st, err := os.Stat(s.KeyPath())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v err %v", st.Mode(), err)
	}
	di, _ := os.Stat(s.Dir)
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
	b, _ := json.Marshal(s.Summary(time.Now()))
	if strings.Contains(string(b), testKey) || strings.Contains(string(b), testKey[10:40]) {
		t.Fatal("summary carries the key")
	}
	if err := s.RemoveKey(); err != nil {
		t.Fatal(err)
	}
	if set, _ := s.KeyStatus(); set {
		t.Fatal("key still set after remove")
	}
	if err := s.RemoveKey(); err != nil {
		t.Fatalf("remove of nothing: %v", err)
	}
	if err := s.SetKey("nope"); err == nil {
		t.Fatal("bad key accepted")
	}
}

func TestOpenWithoutCreateRefusesMissingStore(t *testing.T) {
	if _, err := Open(t.TempDir(), false); err == nil {
		t.Fatal("expected an error: no store here")
	}
}

func TestConfigValidation(t *testing.T) {
	s := newStore(t)
	def := s.Config()
	if def.PerJobUSD != 5 || def.Model != "opus" || def.MaxConcurrent != 2 || def.DailyCapUSD != 20 {
		t.Fatalf("defaults %+v", def)
	}
	bad := []Config{
		{PerJobUSD: 0, DailyCapUSD: 10, MaxConcurrent: 1, Model: "opus"},
		{PerJobUSD: HardMaxJobUSD + 1, DailyCapUSD: 10, MaxConcurrent: 1, Model: "opus"},
		{PerJobUSD: 1, DailyCapUSD: HardMaxDailyUSD + 1, MaxConcurrent: 1, Model: "opus"},
		{PerJobUSD: 1, DailyCapUSD: 10, MaxConcurrent: 99, Model: "opus"},
		{PerJobUSD: 1, DailyCapUSD: 10, MaxConcurrent: 1, Model: "gpt"},
	}
	for i, c := range bad {
		if err := s.SetConfig(c); err == nil {
			t.Errorf("bad config %d accepted", i)
		}
	}
	if err := s.SetConfig(Config{PerJobUSD: 2, DailyCapUSD: 7, MaxConcurrent: 3, Model: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Config(); got.PerJobUSD != 2 || got.Model != "sonnet" {
		t.Fatalf("got %+v", got)
	}
}

func TestResolveDirRestrictsToRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	sub := filepath.Join(root, "sub")
	evil := filepath.Join(base, "ws-evil")
	for _, d := range []string{sub, evil} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(evil, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveDir(root, sub); err != nil || !strings.HasSuffix(got, "sub") {
		t.Fatalf("inside: %q %v", got, err)
	}
	if _, err := ResolveDir(root, root); err != nil {
		t.Fatalf("root itself: %v", err)
	}
	for name, d := range map[string]string{
		"dotdot":   filepath.Join(root, "..", "ws-evil"),
		"sibling":  evil,
		"symlink":  filepath.Join(root, "link"),
		"missing":  filepath.Join(root, "nope"),
		"file":     filepath.Join(root, "file"),
		"relative": "sub",
	} {
		if _, err := ResolveDir(root, d); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, r := range []string{"/", "", "relative", filepath.Join(root, "a,b")} {
		if _, err := ResolveDir(r, sub); err == nil {
			t.Errorf("root %q accepted", r)
		}
	}
}

type captured struct {
	cmd      Cmd
	settings []byte
	mode     os.FileMode
}

func fakeExec(t *testing.T, cap *captured, out string) ExecFunc {
	return func(ctx context.Context, c Cmd) ([]byte, []byte, int, error) {
		cap.cmd = c
		for i, a := range c.Argv {
			if a == "--settings" {
				cap.settings, _ = os.ReadFile(c.Argv[i+1])
				if st, err := os.Stat(c.Argv[i+1]); err == nil {
					cap.mode = st.Mode().Perm()
				}
			}
		}
		return []byte(out), []byte("warn " + testKey), 0, nil
	}
}

func newWorkspace(t *testing.T) string {
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	return root
}

func argAfter(argv []string, flag string) string {
	for i, a := range argv {
		if a == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

func TestRunBuildsArgvSettingsAndRedactsResult(t *testing.T) {
	s := newStore(t)
	if err := s.SetKey(testKey); err != nil {
		t.Fatal(err)
	}
	root := newWorkspace(t)
	var cp captured
	body := `{"type":"result","is_error":false,"result":"leaked ` + testKey + ` and sk-ant-api03-` + strings.Repeat("Q", 40) + `","total_cost_usd":0.5}`
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-from-env-should-be-stripped")
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, body), Home: "/home/u", Now: time.Now}
	res, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "review this", Web: true})
	if err != nil {
		t.Fatal(err)
	}
	argv := cp.cmd.Argv
	if argv[0] != "claude" || argv[1] != "-p" {
		t.Fatalf("argv %v", argv)
	}
	want := map[string]string{"--model": "opus", "--max-budget-usd": "5", "--output-format": "json", "--permission-mode": "default", "--tools": "Read,Grep,Glob,WebFetch,WebSearch"}
	for f, v := range want {
		if got := argAfter(argv, f); got != v {
			t.Errorf("%s = %q want %q", f, got, v)
		}
	}
	if !contains(argv, "--no-session-persistence") {
		t.Error("missing --no-session-persistence")
	}
	if a := argAfter(argv, "--allowedTools"); !strings.Contains(a, "Read(/"+root+"/**)") || strings.Contains(a, "Bash") || strings.Contains(a, "Edit") || strings.Contains(a, "Write") {
		t.Errorf("allowedTools %q", a)
	}
	if string(cp.cmd.Stdin) != "review this" {
		t.Error("prompt not on stdin")
	}
	if cp.cmd.Dir != root {
		t.Errorf("dir %q", cp.cmd.Dir)
	}
	all := strings.Join(argv, "\n") + "\n" + strings.Join(cp.cmd.Env, "\n")
	if strings.Contains(all, testKey) || strings.Contains(all, "from-env") {
		t.Fatal("key in argv or env")
	}
	for _, e := range cp.cmd.Env {
		if strings.HasPrefix(e, "ANTHROPIC_API_KEY=") || strings.HasPrefix(e, "ANTHROPIC_AUTH_TOKEN=") {
			t.Fatalf("env keeps %s", e)
		}
	}
	// settings
	if cp.mode != 0o600 {
		t.Errorf("settings mode %v", cp.mode)
	}
	if strings.Contains(string(cp.settings), testKey) {
		t.Fatal("key in settings")
	}
	var st struct {
		APIKeyHelper string            `json:"apiKeyHelper"`
		Env          map[string]string `json:"env"`
		Permissions  struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(cp.settings, &st); err != nil {
		t.Fatal(err)
	}
	if st.APIKeyHelper != "cat '"+s.KeyPath()+"'" {
		t.Errorf("helper %q", st.APIKeyHelper)
	}
	if st.Env["CLAUDE_CODE_SUBAGENT_MODEL"] != "sonnet" {
		t.Errorf("env %v", st.Env)
	}
	// ANTHROPIC_DEFAULT_<TIER>_MODEL pointed at a bare alias makes --model fail
	for k, v := range st.Env {
		if strings.HasPrefix(k, "ANTHROPIC_DEFAULT_") && strings.HasSuffix(k, "_MODEL") {
			t.Errorf("settings env sets %s=%s", k, v)
		}
	}
	deny := strings.Join(st.Permissions.Deny, "\n")
	for _, p := range []string{"/home/u/.ssh/**", "/home/u/.aws/**", "joinanny-keys/**", s.Dir + "/**", filepath.Dir(s.Dir) + "/**"} {
		if !strings.Contains(deny, p) {
			t.Errorf("deny lacks %s", p)
		}
	}
	if _, err := os.Stat(argAfter(argv, "--settings")); !os.IsNotExist(err) {
		t.Error("settings file not removed")
	}
	// result
	b, err := os.ReadFile(res.ResultPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), testKey) || strings.Contains(string(b), strings.Repeat("Q", 40)) {
		t.Fatal("result not redacted")
	}
	if !strings.HasPrefix(res.ResultPath, filepath.Join(root, ".aiagent", "jobs")) {
		t.Errorf("result path %s", res.ResultPath)
	}
	if st, _ := os.Stat(res.ResultPath); st.Mode().Perm() != 0o600 {
		t.Errorf("result mode %v", st.Mode())
	}
	if res.CostUSD != 0.5 || res.Billed != BilledKey {
		t.Errorf("res %+v", res)
	}
	led, _ := json.Marshal(s.Summary(time.Now()))
	if strings.Contains(string(led), testKey) {
		t.Fatal("key in summary")
	}
	if s.Summary(time.Now()).SpentToday != 0.5 {
		t.Errorf("spent %v", s.Summary(time.Now()).SpentToday)
	}
}

func contains(a []string, v string) bool {
	for _, x := range a {
		if x == v {
			return true
		}
	}
	return false
}

func TestRunWithoutKeyUsesLoginAndNeverCountsAgainstCap(t *testing.T) {
	s := newStore(t)
	root := newWorkspace(t)
	var cp captured
	t.Setenv("ANTHROPIC_API_KEY", "keep-me")
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":3,"result":"x"}`), Home: "/h", Now: time.Now}
	res, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "p", Model: "haiku", Web: false})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cp.settings), "apiKeyHelper") {
		t.Fatal("apiKeyHelper present with no key")
	}
	if argAfter(cp.cmd.Argv, "--tools") != "Read,Grep,Glob" || argAfter(cp.cmd.Argv, "--model") != "haiku" {
		t.Errorf("argv %v", cp.cmd.Argv)
	}
	if res.Billed != BilledLogin || s.Summary(time.Now()).SpentToday != 0 {
		t.Errorf("billing %+v", res)
	}
	found := false
	for _, e := range cp.cmd.Env {
		found = found || e == "ANTHROPIC_API_KEY=keep-me"
	}
	if !found {
		t.Error("login mode should keep the environment")
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	s := newStore(t)
	root := newWorkspace(t)
	outside := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{}`), Home: "/h", Now: time.Now}
	for name, j := range map[string]Job{
		"outside":   {Root: root, Dir: outside, Prompt: "p"},
		"model":     {Root: root, Dir: root, Prompt: "p", Model: "gpt-9"},
		"empty":     {Root: root, Dir: root, Prompt: " "},
		"over hard": {Root: root, Dir: root, Prompt: "p", BudgetUSD: HardMaxJobUSD + 1},
		"negative":  {Root: root, Dir: root, Prompt: "p", BudgetUSD: -1},
		"huge":      {Root: root, Dir: root, Prompt: strings.Repeat("a", MaxPromptBytes+1)},
	} {
		if _, err := r.Run(context.Background(), j); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if cp.cmd.Argv != nil {
		t.Error("claude was started for a bad job")
	}
}

func TestDailyCapAndBudgetClamp(t *testing.T) {
	s := newStore(t)
	if err := s.SetKey(testKey); err != nil {
		t.Fatal(err)
	}
	if err := s.SetConfig(Config{PerJobUSD: 5, DailyCapUSD: 6, MaxConcurrent: 2, Model: "opus"}); err != nil {
		t.Fatal(err)
	}
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":4.5,"result":"x"}`), Home: "/h", Now: time.Now}
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "a"}); err != nil {
		t.Fatal(err)
	}
	// 1.5 left: the second job's budget is clamped to it
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "b"}); err != nil {
		t.Fatal(err)
	}
	if got := argAfter(cp.cmd.Argv, "--max-budget-usd"); got != "1.5" {
		t.Errorf("clamped budget %q", got)
	}
	// now 9 spent of 6
	cp.cmd = Cmd{}
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "c"}); err != ErrDailyCap {
		t.Fatalf("err %v", err)
	}
	if cp.cmd.Argv != nil {
		t.Error("started past the cap")
	}
}

func TestUnreadableCostChargesBudgetWhenKeyBilled(t *testing.T) {
	s := newStore(t)
	_ = s.SetKey(testKey)
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `not json`), Home: "/h", Now: time.Now}
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "a", BudgetUSD: 2}); err != nil {
		t.Fatal(err)
	}
	if got := s.Summary(time.Now()).SpentToday; got != 2 {
		t.Errorf("spent %v", got)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	s := newStore(t)
	_ = s.SetConfig(Config{PerJobUSD: 5, DailyCapUSD: 20, MaxConcurrent: 1, Model: "opus"})
	root := newWorkspace(t)
	started, release := make(chan struct{}), make(chan struct{})
	blocking := func(ctx context.Context, c Cmd) ([]byte, []byte, int, error) {
		close(started)
		<-release
		return []byte(`{"total_cost_usd":0}`), nil, 0, nil
	}
	r := &Runner{Store: s, Exec: blocking, Home: "/h", Now: time.Now}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "a"}) }()
	<-started
	r2 := &Runner{Store: s, Exec: fakeExec(t, &captured{}, `{}`), Home: "/h", Now: time.Now}
	if _, err := r2.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "b"}); err != ErrBusy {
		t.Fatalf("err %v", err)
	}
	close(release)
	wg.Wait()
	if _, err := r2.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "b"}); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

func TestRedactCatchesKeyShapes(t *testing.T) {
	in := "a " + testKey + " b sk-ant-oat01-" + strings.Repeat("x", 30)
	out := Redact(in, testKey)
	if strings.Contains(out, "sk-ant-") || !strings.Contains(out, "a ") {
		t.Fatalf("%q", out)
	}
}

// The whole thing with a fake `claude` first in PATH.
func TestFakeClaudeBinaryEndToEnd(t *testing.T) {
	bin, _ := filepath.Abs("testdata")
	fake := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLAUDE_DIR", fake)
	s := newStore(t)
	_ = s.SetKey(testKey)
	root := newWorkspace(t)
	r := &Runner{Store: s, Home: t.TempDir(), Now: time.Now}
	res, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "hello fake", Model: "sonnet", BudgetUSD: 1.5, Web: true})
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(filepath.Join(fake, "argv.txt"))
	for _, w := range []string{"-p\n", "--model\nsonnet\n", "--max-budget-usd\n1.5\n", "--output-format\njson\n", "--no-session-persistence\n", "--tools\nRead,Grep,Glob,WebFetch,WebSearch\n"} {
		if !strings.Contains(string(argv), w) {
			t.Errorf("argv lacks %q:\n%s", w, argv)
		}
	}
	if stdin, _ := os.ReadFile(filepath.Join(fake, "stdin.txt")); string(stdin) != "hello fake" {
		t.Errorf("stdin %q", stdin)
	}
	envb, _ := os.ReadFile(filepath.Join(fake, "env.txt"))
	if strings.Contains(string(envb), testKey) || strings.Contains(string(argv), testKey) {
		t.Fatal("key in env or argv")
	}
	// the fake read the key through apiKeyHelper and put it in its output
	b, _ := os.ReadFile(res.ResultPath)
	if strings.Contains(string(b), testKey) || !strings.Contains(string(b), redactedMark) {
		t.Fatalf("result not redacted: %s", b)
	}
	if res.CostUSD != 0.25 {
		t.Errorf("cost %v", res.CostUSD)
	}
}
