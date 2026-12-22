package world

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// featureRepo is a checkout at dir with main and feat/x one commit ahead.
func featureRepo(t *testing.T, dir string) (base, tip string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", name)
		gitIn(t, dir, "commit", "-qm", name)
	}
	write("a", "one")
	base = gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-qb", "feat/x")
	write("b", "two")
	return base, gitIn(t, dir, "rev-parse", "HEAD")
}

func realBundle(t *testing.T) (bundle []byte, tip string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	base, tip := featureRepo(t, dir)
	out := filepath.Join(t.TempDir(), "x.bundle")
	gitIn(t, dir, "bundle", "create", "-q", out, base+"..refs/heads/feat/x")
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b, tip
}

func lowBundleMax(t *testing.T, n int64) {
	old := adminBundleMax
	adminBundleMax = n
	t.Cleanup(func() { adminBundleMax = old })
}

// The room's own instance makes the bundle of the reviewed commit, and only
// while its branch is still there.
func TestARoomBundlesTheReviewedCommit(t *testing.T) {
	e := newEnv(t)
	tok, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(e.home, "work", "aiagent")
	base, tip := featureRepo(t, repo)
	outside := filepath.Join(t.TempDir(), "aiagent")
	featureRepo(t, outside)
	ask := func(repo, branch, base, commit string) (int, string) {
		t.Helper()
		code, _, raw := e.do(t, "POST", apiPrefix+"/admin-actions/bundle", tok, `{"repo":"`+repo+`","branch":"`+branch+`","base":"`+base+`","commit":"`+commit+`"}`)
		return code, raw
	}
	// the main service is not a room: it never runs git in a checkout for this
	if code, raw := ask(repo, "feat/x", base, tip); code != 404 {
		t.Fatalf("not a room = %d %s", code, raw)
	}
	e.col.IsUserRoom = true
	code, raw := ask(repo, "feat/x", base, tip)
	if code != 200 || !strings.HasPrefix(raw, "# v") || !strings.Contains(raw, tip+" refs/heads/feat/x\n") {
		t.Fatalf("bundle = %d %.200q", code, raw)
	}
	for name, c := range map[string]struct {
		repo, branch, base, commit string
		want                       int
	}{
		"branch moved":     {repo, "feat/x", "", base, 409},
		"no such branch":   {repo, "feat/none", base, tip, 409},
		"outside the home": {outside, "feat/x", base, tip, 400},
		"option branch":    {repo, "--all", base, tip, 400},
		"bad base":         {repo, "feat/x", "HEAD", tip, 400},
	} {
		if code, raw := ask(c.repo, c.branch, c.base, c.commit); code != c.want {
			t.Errorf("%s = %d %s, want %d", name, code, raw, c.want)
		}
	}
	lowBundleMax(t, 100)
	if code, raw := ask(repo, "feat/x", base, tip); code != 413 {
		t.Fatalf("over the limit = %d %s", code, raw)
	}
}

// The main service keeps a bundle only when its one tip is the recorded
// commit.
func TestMainKeepsOnlyTheBundleOfTheRecordedCommit(t *testing.T) {
	e, _, o := osUserEnv(t)
	bundle, tip := realBundle(t)
	var body []byte
	status, asked := 200, 0
	instance(t, o, "room-a", func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	a := AdminAction{ID: "aa20261222-100000-0000000a", Room: "room-a", Repo: "/home/room-a/work/aiagent", Branch: "feat/x", Commit: tip}
	final := filepath.Join(e.store.dir, adminBundleDir, a.ID+".bundle")
	lines := strings.SplitN(string(bundle), "\n\n", 2)
	extra := []byte(strings.Replace(string(bundle), "\n\n", "\n"+tip+" refs/heads/main\n\n", 1))
	for name, c := range map[string]struct {
		body   []byte
		status int
		commit string
		branch string
	}{
		"another commit": {bundle, 200, strings.Repeat("b", 40), "feat/x"},
		"another branch": {bundle, 200, tip, "feat/y"},
		"a second ref":   {extra, 200, tip, "feat/x"},
		"not a bundle":   {[]byte("<html>"), 200, tip, "feat/x"},
		"room refuses":   {[]byte(`{"code":"AIAGENT_CONFLICT","message":"moved"}`), 409, tip, "feat/x"},
		"header only":    {[]byte(lines[0]), 500, tip, "feat/x"},
	} {
		body, status = c.body, c.status
		bad := a
		bad.Commit, bad.Branch = c.commit, c.branch
		if path, err := e.svc.fetchBundle(context.Background(), bad); err == nil {
			t.Errorf("%s: kept %s", name, path)
		}
		if _, err := os.Stat(final); !os.IsNotExist(err) {
			t.Fatalf("%s: a file was left: %v", name, err)
		}
	}
	body, status = bundle, 200
	func() {
		old := adminBundleMax
		defer func() { adminBundleMax = old }()
		adminBundleMax = int64(len(bundle)) - 1
		if _, err := e.svc.fetchBundle(context.Background(), a); err == nil {
			t.Error("kept a bundle over the limit")
		}
	}()
	path, err := e.svc.fetchBundle(context.Background(), a)
	if err != nil || path != final {
		t.Fatalf("fetch = %q %v", path, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file = %v %v", fi, err)
	}
	// a kept bundle is not asked for again: the branch may have moved since
	n := asked
	if _, err := e.svc.fetchBundle(context.Background(), a); err != nil || asked != n {
		t.Fatalf("asked again: %d %v", asked-n, err)
	}
	// no temporary files stay behind
	left, _ := filepath.Glob(filepath.Join(e.store.dir, adminBundleDir, "*"))
	if len(left) != 1 {
		t.Fatalf("left %v", left)
	}
}
