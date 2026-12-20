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

	"github.com/hotkhwan/aiagent/internal/apijob"
	"github.com/hotkhwan/aiagent/internal/audit"
	"github.com/hotkhwan/aiagent/internal/world"
)

const researchUsage = `usage: aiagent research --dir DIR --prompt-file FILE [--model opus|sonnet|haiku] [--budget USD] [--no-web] [--provider anthropic|openai|google|deepseek] [--key-id ID] [--state-dir DIR]
A one-shot, read-only research or review job run as "claude -p" in DIR, which must be inside a
workspace of this service. It uses the active API key of the provider (default anthropic; or the one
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
		return errors.New("--dir is not inside a workspace of this service")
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
