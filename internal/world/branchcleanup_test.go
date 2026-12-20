package world

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Owner, 2026-12-10: once a review's branch is merged, the room's local
// worktree and branch go, and the remote source branch too when the forge
// allows it. Off by default (policy deleteMergedBranches).

type cleanupRig struct {
	e        *env
	work, wt string
	tip      string
	srv      *httptest.Server
	mu       sync.Mutex
	calls    []string
	mrState  string
	mrSHA    string
	remote   string // the sha the forge reports for the branch ("" = 404)
	delCode  int
}

func (r *cleanupRig) called(prefix string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newCleanupRig: a project at gitlab.com/g/p with main and a feature branch
// checked out in a linked worktree, a review for it, and a fake GitLab.
func newCleanupRig(t *testing.T, branch string) *cleanupRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	e.col.Runner = ExecRunner{}
	r := &cleanupRig{e: e, mrState: "merged", delCode: 204}
	r.work = filepath.Join(e.home, "work", "proj")
	if err := os.MkdirAll(r.work, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, r.work, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(r.work, "a.txt"), "a\n")
	git(t, r.work, "add", ".")
	git(t, r.work, "commit", "-q", "-m", "first")
	git(t, r.work, "config", "remote.origin.url", "https://gitlab.com/g/p.git")
	git(t, r.work, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, r.work, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	r.wt = filepath.Join(e.home, "work", "wt")
	git(t, r.work, "worktree", "add", "-q", "-b", branch, r.wt)
	writeFile(t, filepath.Join(r.wt, "f.txt"), "f\n")
	git(t, r.wt, "add", ".")
	git(t, r.wt, "commit", "-q", "-m", "feature")
	r.tip = git(t, r.wt, "rev-parse", "HEAD")
	r.mrSHA, r.remote = r.tip, r.tip

	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.calls = append(r.calls, q.Method+" "+q.URL.EscapedPath()+"?"+q.URL.RawQuery)
		tok := q.Header.Get("PRIVATE-TOKEN")
		r.mu.Unlock()
		if tok != "glpat-test-0123456789abcdef" {
			w.WriteHeader(401)
			return
		}
		switch {
		case q.Method == "GET" && strings.HasSuffix(q.URL.Path, "/merge_requests"):
			_, _ = w.Write([]byte(`[{"iid":4,"state":"` + r.mrState + `","sha":"` + r.mrSHA + `","target_branch":"main"}]`))
		case q.Method == "GET" && strings.Contains(q.URL.EscapedPath(), "/repository/branches/"):
			if r.remote == "" {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write([]byte(`{"commit":{"id":"` + r.remote + `"}}`))
		case q.Method == "DELETE":
			w.WriteHeader(r.delCode)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(r.srv.Close)
	e.svc.forge = forgeAPI{gitlab: r.srv.URL, github: r.srv.URL}
	if _, err := e.svc.AddVault("gl", "gitlab", "https://gitlab.com/g", "glpat-test-0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := FileReview(e.home, "งาน", "", "dddd4444-0000-4000-8000-000000000000", "claudeCode", r.wt,
		&ReviewCode{Repo: r.wt, Branch: branch, Commit: r.tip, Base: r.tip}, []byte("<p>x</p>"), e.now); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *cleanupRig) setFlag(t *testing.T, on bool) {
	t.Helper()
	if _, err := r.e.svc.SetDeleteMergedBranches(on); err != nil {
		t.Fatal(err)
	}
}

func (r *cleanupRig) branchExists(t *testing.T, b string) bool {
	return exec.Command("git", "-C", r.work, "rev-parse", "--verify", "--quiet", "refs/heads/"+b).Run() == nil
}

func (r *cleanupRig) auditCount(t *testing.T) int {
	log, _ := os.ReadFile(r.e.auditFP)
	return strings.Count(string(log), "aiagent.branchCleanup")
}

func TestMergedBranchIsOffByDefault(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	if defaultPolicy().DeleteMergedBranches {
		t.Fatal("deleteMergedBranches must default to off")
	}
	r.e.svc.cleanMergedBranches(t.Context())
	if len(r.calls) != 0 || !r.branchExists(t, "feat/x") {
		t.Fatalf("flag off but something happened: %v", r.calls)
	}
}

func TestMergedBranchIsRemovedLocallyAndOnTheForge(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if n := r.called("DELETE /projects/g%2Fp/repository/branches/feat%2Fx"); n != 1 {
		t.Fatalf("remote delete calls = %d (%v)", n, r.calls)
	}
	if r.branchExists(t, "feat/x") {
		t.Fatal("local branch is still there")
	}
	if _, err := os.Stat(r.wt); err == nil {
		t.Fatal("worktree is still there")
	}
	if n := r.auditCount(t); n < 4 {
		t.Fatalf("every step is audited (intent + result); found %d records", n)
	}
	n := len(r.calls)
	r.e.svc.cleanMergedBranches(t.Context())
	if len(r.calls) != n {
		t.Fatalf("a second pass called the forge again: %v", r.calls[n:])
	}
}

func TestMergedBranchNeverTouchesProtectedBranches(t *testing.T) {
	for _, b := range []string{"main", "develop", "release/1.2"} {
		r := newCleanupRigOnProtected(t, b)
		r.setFlag(t, true)
		r.e.svc.cleanMergedBranches(t.Context())
		if r.called("DELETE") != 0 || !r.branchExists(t, b) {
			t.Errorf("%s: deleted (%v)", b, r.calls)
		}
	}
}

// the review names a protected branch; the rig builds the worktree on another
func newCleanupRigOnProtected(t *testing.T, name string) *cleanupRig {
	r := newCleanupRig(t, "feat/tmp")
	if name != "main" {
		git(t, r.work, "branch", name)
	}
	for _, rv := range r.e.col.Reviews() {
		_ = os.Remove(reviewPath(rv.home, rv.ID, ".json"))
	}
	if _, err := FileReview(r.e.home, "p", "", "dddd4444-0000-4000-8000-000000000000", "claudeCode", r.wt,
		&ReviewCode{Repo: r.work, Branch: name, Commit: r.tip, Base: r.tip}, []byte("<p>x</p>"), r.e.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMergedBranchWithNewCommitsIsKept(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	r.remote = strings.Repeat("a", 40) // someone pushed after the merge
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if r.called("DELETE") != 0 || !r.branchExists(t, "feat/x") {
		t.Fatalf("unmerged commits: %v", r.calls)
	}
	if _, err := os.Stat(r.wt); err != nil {
		t.Fatal("worktree removed under unmerged commits")
	}
}

func TestMergeRequestNotMergedIsKept(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	r.mrState = "opened"
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if r.called("DELETE") != 0 || !r.branchExists(t, "feat/x") {
		t.Fatalf("not merged but removed: %v", r.calls)
	}
}

func TestForgeRefusalLeavesTheRemoteBranchAndIsAudited(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	r.delCode = 403
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if r.called("DELETE") != 1 {
		t.Fatalf("calls %v", r.calls)
	}
	log, _ := os.ReadFile(r.e.auditFP)
	if !strings.Contains(string(log), `"error"`) {
		t.Fatalf("a refusal is audited as an error:\n%s", log)
	}
	// not retried every pass
	r.e.svc.cleanMergedBranches(t.Context())
	if r.called("DELETE") != 1 {
		t.Fatal("the refused delete was retried")
	}
}

func TestADirtyWorktreeIsNeverForcedAway(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	writeFile(t, filepath.Join(r.wt, "wip.txt"), "unsaved\n")
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if _, err := os.Stat(filepath.Join(r.wt, "wip.txt")); err != nil {
		t.Fatal("uncommitted work was removed")
	}
	if !r.branchExists(t, "feat/x") {
		t.Fatal("branch deleted under a worktree that is still there")
	}
}

func TestNoTokenMeansNoRemoteCall(t *testing.T) {
	r := newCleanupRig(t, "feat/x")
	list, _ := r.e.svc.Vault()
	_ = r.e.svc.RemoveVault(list[0].ID)
	r.setFlag(t, true)
	r.e.svc.cleanMergedBranches(t.Context())
	if len(r.calls) != 0 {
		t.Fatalf("called the forge without a token: %v", r.calls)
	}
}

func TestRemoteURLParsing(t *testing.T) {
	for in, want := range map[string]string{
		"https://gitlab.com/g/p.git":              "gitlab g/p",
		"https://oauth2:tok@gitlab.com/g/sub/p":   "gitlab g/sub/p",
		"git@github.com:o/r.git":                  "github o/r",
		"ssh://git@github.com/o/r.git":            "github o/r",
		"https://evil.example/g/p.git":            "",
		"https://gitlab.com.evil.example/g/p.git": "",
		"/srv/git/p.git":                          "",
	} {
		prov, path := parseForgeRemote(in)
		got := strings.TrimSpace(prov + " " + path)
		if got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}
