// internal/world/branchcleanup.go
//
// After a merge request or pull request is merged (an admin merges it on the
// forge; the forge's own "delete source branch" setting is the first line, see
// docs/CONTEXT_STANDARD.md), the review that carried its repo and branch is
// still in the list and the room still holds a worktree and a branch for it.
// With the admin's policy flag deleteMergedBranches on (off by default, no
// screen: policy.json or POST /policy/delete-merged-branches) this service:
//
//   - removes the room's local worktree and branch, and
//   - deletes the remote source branch, only if the forge's API allows it with
//     a vault token that fits the repo (the instance's own vault: a room's, or
//     the admin's).
//
// Safety, in the order it is checked:
//
//   - never main, master, develop, release/*, the repo's default branch;
//   - the branch must be proven merged: the forge says its MR/PR is merged
//     and the branch tip is exactly the sha that was merged (nothing pushed
//     after), or the tip is already contained in the default branch locally.
//     A branch with commits that were not merged is left alone, locally and
//     remotely;
//   - never forced: `git worktree remove` without --force (a dirty worktree
//     stays), a worktree a live session works in stays, the remote branch is
//     deleted by the forge's API (never `git push --delete`, never --force) and
//     the forge's own branch protection still applies;
//   - no token, no remote call; a refusal is audited and not retried;
//   - every step is audited with an intent before it and a result after
//     (aiagent.branchCleanup); a token is never put in a URL, a log or a record.
package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hotkhwan/aiagent/internal/audit"
)

const (
	branchCleanupTick    = 2 * time.Minute
	branchCleanupRecheck = 10 * time.Minute
	branchCleanupRetry   = time.Hour
	branchCleanupKeep    = 30 * 24 * time.Hour
	branchCleanupBatch   = 5
	branchCleanupFile    = "branch-cleanup.json"
)

// forgeAPI holds the API base of each forge; the zero value is the real ones.
type forgeAPI struct{ github, gitlab string }

func (f forgeAPI) base(prov string) string {
	switch {
	case prov == "github" && f.github != "":
		return f.github
	case prov == "github":
		return "https://api.github.com"
	case f.gitlab != "":
		return f.gitlab
	}
	return "https://gitlab.com/api/v4"
}

type branchCleanupState struct {
	mu   sync.Mutex
	next map[string]time.Time
}

var forgePathRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*){1,5}$`)

// parseForgeRemote names the forge and the project path of a remote URL; both
// are empty for any host but github.com and gitlab.com (the hosts a vault
// token may go to), and a login in the URL is dropped.
func parseForgeRemote(raw string) (prov, path string) {
	raw = strings.TrimSpace(raw)
	var host, p string
	switch {
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil {
			return "", ""
		}
		host, p = strings.ToLower(u.Hostname()), strings.TrimPrefix(u.Path, "/")
	case strings.Contains(raw, "@") && strings.Contains(raw, ":"):
		rest := raw[strings.Index(raw, "@")+1:]
		i := strings.Index(rest, ":")
		host, p = strings.ToLower(rest[:i]), rest[i+1:]
	default:
		return "", ""
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	if !forgePathRE.MatchString(p) || strings.Contains(p, "..") {
		return "", ""
	}
	switch host {
	case "github.com":
		return "github", p
	case "gitlab.com":
		return "gitlab", p
	}
	return "", ""
}

func protectedBranch(b, def string) bool {
	switch b {
	case "main", "master", "develop", "development", "dev", "trunk", "HEAD", "staging", "production", "prod":
		return true
	}
	return b == def || strings.HasPrefix(b, "release/")
}

// StartBranchCleanup looks for merged review branches while the service is up.
func (s *Service) StartBranchCleanup(ctx context.Context) {
	if s.Collector == nil {
		return
	}
	go func() {
		t := time.NewTicker(branchCleanupTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Store.Enabled() {
					s.cleanMergedBranches(ctx)
				}
			}
		}
	}()
}

type cleanupDone struct {
	Done map[string]time.Time `json:"done"`
}

func (s *Service) cleanupPath() string {
	return filepath.Join(s.Collector.stateDir(), branchCleanupFile)
}

func (s *Service) loadCleanupDone() cleanupDone {
	d := cleanupDone{}
	if b, err := os.ReadFile(s.cleanupPath()); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	if d.Done == nil {
		d.Done = map[string]time.Time{}
	}
	return d
}

func (s *Service) saveCleanupDone(d cleanupDone, now time.Time) {
	for k, at := range d.Done {
		if now.Sub(at) > branchCleanupKeep {
			delete(d.Done, k)
		}
	}
	if b, err := json.MarshalIndent(d, "", "  "); err == nil {
		_ = os.MkdirAll(s.Collector.stateDir(), 0o700)
		_ = writeFileAtomic(s.cleanupPath(), b, 0o600)
	}
}

// cleanMergedBranches is one pass over the reviews' branches.
func (s *Service) cleanMergedBranches(ctx context.Context) {
	c := s.Collector
	if c == nil || !s.LoadPolicy().DeleteMergedBranches {
		return
	}
	cs := &s.cleanup
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.next == nil {
		cs.next = map[string]time.Time{}
	}
	now := c.now()
	done := s.loadCleanupDone()
	changed, handled := false, 0
	sessions := c.Snapshot(ctx).Sessions
	for _, r := range c.Reviews() {
		if r.Code == nil || !insideHome(r.home, r.Code.Repo) || r.Code.Branch == "" || r.Code.Repo == "" || now.Sub(r.CreatedAt) > branchCleanupKeep || handled >= branchCleanupBatch {
			continue
		}
		key := r.Code.Repo + "|" + r.Code.Branch
		if _, ok := done.Done[key]; ok || now.Before(cs.next[key]) {
			continue
		}
		handled++
		finished, wait := s.cleanOne(ctx, r.Code.Repo, r.Code.Branch, sessions)
		if finished {
			done.Done[key], changed = now, true
			delete(cs.next, key)
		} else {
			cs.next[key] = now.Add(wait)
		}
	}
	if changed {
		s.saveCleanupDone(done, now)
	}
}

func (s *Service) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := s.Collector.Runner.Run(ctx, "git", append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(string(out)), err
}

type worktreeInfo struct{ path, branch string }

// worktrees lists the repo's worktrees; the first is the main one.
func (s *Service) worktrees(ctx context.Context, dir string) []worktreeInfo {
	out, err := s.git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	var list []worktreeInfo
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			list = append(list, worktreeInfo{path: strings.TrimPrefix(line, "worktree ")})
		case strings.HasPrefix(line, "branch refs/heads/") && len(list) > 0:
			list[len(list)-1].branch = strings.TrimPrefix(line, "branch refs/heads/")
		}
	}
	return list
}

// cleanOne deals with one branch. finished: nothing more to look at; else look
// again after wait.
func (s *Service) cleanOne(ctx context.Context, dir, branch string, sessions []Session) (finished bool, wait time.Duration) {
	if !filepath.IsAbs(dir) || !validBranch(branch) {
		return true, 0
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return true, 0 // the checkout is gone
	}
	wts := s.worktrees(ctx, dir)
	if len(wts) == 0 {
		return true, 0 // not a git checkout
	}
	primary := wts[0].path
	def := "main"
	if ref, err := s.git(ctx, primary, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		def = strings.TrimPrefix(ref, "origin/")
	}
	if protectedBranch(branch, def) {
		return true, 0
	}
	localTip, _ := s.git(ctx, primary, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	contained := false
	if localTip != "" {
		_, err := s.git(ctx, primary, "merge-base", "--is-ancestor", localTip, "refs/remotes/origin/"+def)
		contained = err == nil
	}

	remoteURL, _ := s.git(ctx, primary, "config", "--get", "remote.origin.url")
	prov, project := parseForgeRemote(remoteURL)
	token := ""
	if prov != "" {
		token = s.forgeToken(prov, project)
	}
	var mr mergedInfo
	remoteTip := ""
	if token != "" {
		var err error
		if mr, err = s.forge.mergedFor(ctx, prov, project, branch, token); err != nil {
			return false, branchCleanupRecheck
		}
		if mr.merged {
			if remoteTip, err = s.forge.branchTip(ctx, prov, project, branch, token); err != nil {
				return false, branchCleanupRecheck
			}
		}
	}
	if mr.merged && remoteTip != "" && remoteTip != mr.sha {
		return false, branchCleanupRetry // commits were pushed after the merge: not ours to remove
	}
	if !mr.merged && !contained {
		return false, branchCleanupRecheck // not merged (yet)
	}
	key := project + "|" + branch
	if key == "|"+branch {
		key = dir + "|" + branch
	}
	retry := false

	if localTip != "" && ((mr.merged && localTip == mr.sha) || contained) {
		for _, w := range wts[1:] {
			if w.branch != branch {
				continue
			}
			if busyIn(sessions, w.path) {
				retry = true
				continue
			}
			if err := s.auditCleanup("worktree-remove", key, func() error {
				_, err := s.git(ctx, primary, "worktree", "remove", w.path) // never --force
				return err
			}); err != nil {
				retry = true
			}
		}
		still := false
		for _, w := range s.worktrees(ctx, primary) {
			still = still || w.branch == branch
		}
		if !still {
			if err := s.auditCleanup("branch-delete", key, func() error {
				_, err := s.git(ctx, primary, "branch", "-D", branch)
				return err
			}); err != nil {
				retry = true
			}
		}
	}
	if token != "" && mr.merged && remoteTip != "" && remoteTip == mr.sha {
		_ = s.auditCleanup("remote-delete", key, func() error {
			return s.forge.deleteBranch(ctx, prov, project, branch, token)
		})
	}
	s.Collector.invalidate()
	if retry {
		return false, branchCleanupRetry
	}
	return true, 0
}

func busyIn(sessions []Session, path string) bool {
	for i := range sessions {
		cwd := sessions[i].Cwd
		if sessions[i].Live && cwd != "" && (cwd == path || strings.HasPrefix(cwd, path+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

// auditCleanup writes the intent, runs do, then the result. No intent, no step.
func (s *Service) auditCleanup(step, key string, do func() error) error {
	const rpc = "aiagent.branchCleanup"
	ph := paramsHash(step, key)
	if s.Auditor != nil {
		if err := s.Auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: "branch-cleanup", ParamsHash: ph}); err != nil {
			return err
		}
	}
	err := do()
	if s.Auditor != nil {
		rec := audit.Record{Event: "result", RPC: rpc, AdminSub: "branch-cleanup", ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", trimErr(err.Error())
		}
		_ = s.Auditor.Write(rec)
	}
	return err
}

// forgeToken is the value of a vault token of the provider that fits the
// project (a purpose that names a group or organisation URL limits it).
func (s *Service) forgeToken(prov, project string) string {
	list, err := s.Vault()
	if err != nil {
		return ""
	}
	host := map[string]string{"gitlab": "gitlab.com", "github": "github.com"}[prov]
	for _, e := range list {
		if e.Provider != prov {
			continue
		}
		fits := true
		for _, f := range strings.Fields(e.Purpose) {
			if g, ok := strings.CutPrefix(strings.TrimRight(f, "/"), "https://"+host+"/"); ok && g != "" {
				if !strings.HasPrefix(strings.ToLower(project)+"/", strings.ToLower(g)+"/") {
					fits = false
				}
			}
		}
		if !fits {
			continue
		}
		if v, err := s.VaultValue(e.Name); err == nil && v != "" {
			return v
		}
	}
	return ""
}

// ---------- the forge ----------

type mergedInfo struct {
	merged bool
	sha    string // the branch tip that was merged
}

func (f forgeAPI) do(ctx context.Context, method, u, prov, token string, v any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, errors.New("bad request")
	}
	if prov == "github" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("PRIVATE-TOKEN", token)
		req.Header.Set("Accept", "application/json")
	}
	cl := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := cl.Do(req)
	if err != nil {
		return 0, errors.New(prov + " did not answer")
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if v != nil && res.StatusCode == 200 && json.Unmarshal(body, v) != nil {
		return res.StatusCode, errors.New(prov + " sent something that is not the expected JSON")
	}
	return res.StatusCode, nil
}

func escSegments(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (f forgeAPI) mergedFor(ctx context.Context, prov, project, branch, token string) (mergedInfo, error) {
	if prov == "github" {
		owner := strings.SplitN(project, "/", 2)[0]
		q := url.Values{"head": {owner + ":" + branch}, "state": {"closed"}, "per_page": {"5"}}
		var prs []struct {
			MergedAt *string `json:"merged_at"`
			Head     struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		code, err := f.do(ctx, "GET", f.base(prov)+"/repos/"+project+"/pulls?"+q.Encode(), prov, token, &prs)
		if err != nil || code != 200 {
			return mergedInfo{}, fmt.Errorf("github answered %d %v", code, err)
		}
		for _, p := range prs {
			if p.MergedAt != nil && p.Head.SHA != "" {
				return mergedInfo{true, p.Head.SHA}, nil
			}
		}
		return mergedInfo{}, nil
	}
	q := url.Values{"source_branch": {branch}, "state": {"merged"}, "per_page": {"1"}}
	var mrs []struct {
		State string `json:"state"`
		SHA   string `json:"sha"`
	}
	code, err := f.do(ctx, "GET", f.base(prov)+"/projects/"+url.PathEscape(project)+"/merge_requests?"+q.Encode(), prov, token, &mrs)
	if err != nil || code != 200 {
		return mergedInfo{}, fmt.Errorf("gitlab answered %d %v", code, err)
	}
	for _, m := range mrs {
		if m.State == "merged" && m.SHA != "" {
			return mergedInfo{true, m.SHA}, nil
		}
	}
	return mergedInfo{}, nil
}

// branchTip is the remote branch's tip; "" when it is already gone.
func (f forgeAPI) branchTip(ctx context.Context, prov, project, branch, token string) (string, error) {
	if prov == "github" {
		var ref struct {
			Object struct {
				SHA string `json:"sha"`
			} `json:"object"`
		}
		code, err := f.do(ctx, "GET", f.base(prov)+"/repos/"+project+"/git/ref/heads/"+escSegments(branch), prov, token, &ref)
		switch {
		case err != nil:
			return "", err
		case code == 404:
			return "", nil
		case code != 200:
			return "", fmt.Errorf("github answered %d", code)
		}
		return ref.Object.SHA, nil
	}
	var br struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	code, err := f.do(ctx, "GET", f.base(prov)+"/projects/"+url.PathEscape(project)+"/repository/branches/"+url.PathEscape(branch), prov, token, &br)
	switch {
	case err != nil:
		return "", err
	case code == 404:
		return "", nil
	case code != 200:
		return "", fmt.Errorf("gitlab answered %d", code)
	}
	return br.Commit.ID, nil
}

// deleteBranch asks the forge to delete the source branch. The forge decides:
// a protected branch or a token without the right is refused (403, 422).
func (f forgeAPI) deleteBranch(ctx context.Context, prov, project, branch, token string) error {
	u := f.base(prov) + "/projects/" + url.PathEscape(project) + "/repository/branches/" + url.PathEscape(branch)
	if prov == "github" {
		u = f.base(prov) + "/repos/" + project + "/git/refs/heads/" + escSegments(branch)
	}
	code, err := f.do(ctx, "DELETE", u, prov, token, nil)
	switch {
	case err != nil:
		return err
	case code == 200 || code == 204 || code == 404:
		return nil
	}
	return fmt.Errorf("%s refused the delete (%d)", prov, code)
}
