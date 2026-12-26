package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/joinanny/aiagent/internal/apijob"
	"github.com/joinanny/aiagent/internal/audit"
	"github.com/joinanny/aiagent/internal/world"
)

const researchUsage = `usage: aiagent research --dir DIR --prompt-file FILE [--model opus|sonnet|haiku] [--budget USD] [--no-web] [--provider anthropic|openai|google|deepseek] [--key-id ID] [--state-dir DIR]
A one-shot, read-only research or review job run as "claude -p" in DIR. The job may read the
workspace of this service that holds DIR; outside a workspace, the git repository DIR is in, or DIR
itself. A folder that is too wide or holds credentials (/, the home folder, .ssh ...) is refused. It uses the active API key of the provider (default anthropic; or the one
named by --key-id), or the login subscription when none is set. Only anthropic has a runner;
the other providers' keys are stored and the command says so and stops. It waits, then prints the job id, the result path and the cost.
Only sessions served by the admin service can run it; a room's session is refused.`

// researchCmd is `aiagent research`. Like `aiagent records` it needs no token:
// who can use the state directory (0700) is who may run a job, and the key
// is read only by the claude process through apiKeyHelper, never by the caller.
func researchCmd(args []string) {
	if err := runResearch(args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "aiagent research: %v\n", err)
		os.Exit(1)
	}
}

func runResearch(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("aiagent research", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	stateDir := stateDirFlag(fs)
	dir := fs.String("dir", "", "folder to work in")
	pf := fs.String("prompt-file", "", "file holding the prompt")
	model := fs.String("model", "", "opus, sonnet or haiku (default: the admin's setting)")
	budget := fs.Float64("budget", 0, "USD cap for this job (default: the admin's setting)")
	noWeb := fs.Bool("no-web", false, "no WebFetch or WebSearch (use for private code)")
	provider := fs.String("provider", apijob.ProviderAnthropic, "anthropic, openai, google or deepseek")
	keyID := fs.String("key-id", "", "use this stored key instead of the provider's active one")
	wsFile := fs.String("workspaces", "", "workspace list (default <state-dir>/workspaces.json)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *dir == "" || *pf == "" {
		return errors.New(researchUsage)
	}
	sd := *stateDir
	if sd == "" {
		sd = world.DefaultStateDir()
	}
	store, err := apijob.Open(sd, false)
	if err != nil {
		return err
	}
	prompt, err := readCapped(*pf, apijob.MaxPromptBytes)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if *wsFile == "" {
		*wsFile = filepath.Join(sd, "workspaces.json")
	}
	list, err := world.LoadWorkspaceList(*wsFile)
	if err != nil {
		return err
	}
	root := ""
	for _, w := range list {
		if _, err := apijob.ResolveDir(w.Dir, abs); err == nil {
			root = w.Dir
			break
		}
	}
	if root == "" {
		// no workspace holds it: the folder's own repository, or the folder
		if root, err = openRoot(abs, sd); err != nil {
			return err
		}
	}
	home, _ := os.UserHomeDir()
	actor := "cli"
	if u, err := user.Current(); err == nil {
		actor = "cli:" + u.Username
	}
	lg, err := audit.Open(filepath.Join(sd, "audit.jsonl"))
	if err != nil {
		return fmt.Errorf("audit log unavailable, nothing run: %w", err)
	}
	defer lg.Close()

	r := &apijob.Runner{Store: store, Home: home}
	p, err := r.Prepare(apijob.Job{Root: root, Dir: abs, Prompt: string(prompt), Model: *model, BudgetUSD: *budget, Web: !*noWeb, Provider: *provider, KeyID: *keyID})
	if err != nil {
		return err
	}
	ph := fmt.Sprintf("%x", len(prompt)) // never the text
	if err := lg.Write(audit.Record{Event: "intent", RPC: "aiagent.apiJobStart", AdminSub: actor, ParamsHash: ph, JobID: p.ID}); err != nil {
		p.Run(cancelled()) // gives the slot back
		return fmt.Errorf("audit log unavailable, nothing run: %w", err)
	}
	fmt.Fprintf(stdout, "job %s\n", p.ID)
	res := p.Run(context.Background())
	rec := audit.Record{Event: "result", RPC: "aiagent.apiJobStart", AdminSub: actor, ParamsHash: ph, JobID: p.ID, Result: res.Status}
	_ = lg.Write(rec)
	if res.ResultPath != "" {
		fmt.Fprintf(stdout, "result %s\n", res.ResultPath)
	}
	fmt.Fprintf(stdout, "provider %s\n", res.Provider)
	fmt.Fprintf(stdout, "cost $%.4f (billed to %s) status %s\n", res.CostUSD, res.Billed, res.Status)
	if res.Status != "done" {
		return fmt.Errorf("job %s: %s", res.Status, res.Err)
	}
	return nil
}

// openRoot is what a job may read when DIR is in no workspace: the git
// repository that holds it, else the folder itself. The whole root is readable
// by the job, so one that holds everything or holds secrets is refused: /, the
// home folder and what is above it, the service's state, a credential folder.
func openRoot(dir, stateDir string) (string, error) {
	refused := errors.New("--dir is too wide or holds credentials: name a project folder (or add a workspace for it)")
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	root := real(dir)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return "", errors.New("--dir is not a folder")
	}
	for d := root; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			root = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	within := func(p, base string) bool {
		rel, err := filepath.Rel(base, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if filepath.Dir(root) == root {
		return "", refused
	}
	for _, part := range strings.Split(root, string(filepath.Separator)) {
		switch part {
		case ".ssh", ".aws", ".gnupg", "joinanny-keys":
			return "", refused
		}
	}
	if st := real(stateDir); within(st, root) || within(root, st) {
		return "", refused
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		h = real(h)
		if within(h, root) {
			return "", refused
		}
		for _, d := range []string{".claude", filepath.Join(".config", "gcloud"), filepath.Join(".config", "aiagent")} {
			if within(root, filepath.Join(h, d)) {
				return "", refused
			}
		}
	}
	return root, nil
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func readCapped(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("prompt file: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > max {
		return nil, errors.New("the prompt file is larger than 200 KB")
	}
	return b, nil
}
