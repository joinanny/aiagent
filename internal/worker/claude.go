package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/joinanny/aiagent/internal/sandbox"
)

// ErrMissingCLI means the worker CLI is not on PATH. The orchestrator turns it
// into blocked{missingCli}, not into a crash.
var ErrMissingCLI = errors.New("worker CLI not installed")

// WorkerEnvAllow names the only variables a worker inherits. The subscription
// token from `claude setup-token` is the one credential that crosses over, so
// the worker never needs the keychain. API keys and GitHub or cloud credentials
// stay out on purpose.
var WorkerEnvAllow = []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TERM", "TMPDIR", "SHELL", "CLAUDE_CODE_OAUTH_TOKEN"}

// gitNoMaintenance turns off the background `git maintenance run --auto` that
// every commit starts. Its gc would prune the shared repository from inside a
// worker, and it cannot run under the sandbox anyway.
var gitNoMaintenance = []string{
	"GIT_CONFIG_COUNT=2",
	"GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false",
	"GIT_CONFIG_KEY_1=gc.auto", "GIT_CONFIG_VALUE_1=0",
}

// gitIdentity lets the worker commit without touching the operator's git
// config. It is not a person's identity.
var gitIdentity = []string{
	"GIT_AUTHOR_NAME=aiagent-worker",
	"GIT_AUTHOR_EMAIL=worker@aiagent.invalid",
	"GIT_COMMITTER_NAME=aiagent-worker",
	"GIT_COMMITTER_EMAIL=worker@aiagent.invalid",
}

// Tools is what a worker may call. Claude's -p mode cannot ask, so anything
// not allowed is refused; disallowed is listed too so it stays refused if the
// allow list grows.
type Tools struct {
	Allowed    []string
	Disallowed []string
}

// DefaultTools is the profile every attempt runs with: edit and inspect the
// worktree, commit on the attempt's branch. Go commands are not allowed: the
// worker process holds the subscription token, and the orchestrator runs the
// tests on the commit outside the worker. Pushing, merging, rebasing,
// resetting and changing remotes are refused.
var DefaultTools = Tools{
	Allowed: []string{
		"Read", "Edit", "Write",
		"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)",
		"Bash(git add:*)", "Bash(git commit:*)", "Bash(git switch:*)",
	},
	Disallowed: []string{
		"Bash(git push:*)", "Bash(git merge:*)", "Bash(git rebase:*)",
		"Bash(git reset:*)", "Bash(git checkout:*)", "Bash(git remote:*)",
		"Bash(git worktree:*)", "Bash(git config:*)",
	},
}

// ClaudeArgs is the argv after the binary. The prompt is not here: it is read
// from stdin so it never shows in ps or in the argv of a crash report.
func ClaudeArgs(t Tools) []string {
	return []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--allowedTools", strings.Join(t.Allowed, ","),
		"--disallowedTools", strings.Join(t.Disallowed, ","),
	}
}

// workerEnv is the environment a worker process starts with.
func workerEnv(parent []string, tmpDir string) []string {
	env := FilterEnv(parent, WorkerEnvAllow)
	if tmpDir != "" {
		env = withEnv(env, "TMPDIR", tmpDir)
		env = withEnv(env, "CLAUDE_CODE_TMPDIR", tmpDir)
	}
	env = append(env, gitIdentity...)
	return append(env, gitNoMaintenance...)
}

// withEnv replaces name in env, or adds it.
func withEnv(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != name {
			out = append(out, kv)
		}
	}
	return append(out, name+"="+value)
}

// FilterEnv keeps the entries of parent whose names are in allow.
func FilterEnv(parent, allow []string) []string {
	var out []string
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		for _, a := range allow {
			if name == a {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}

// Claude runs the claude CLI headless for one attempt.
type Claude struct {
	// Bin is the CLI to run. Empty means look up "claude" on PATH.
	Bin     string
	Tools   Tools
	Sandbox sandbox.Policy
	// TmpDir is the worker's scratch directory (TMPDIR and CLAUDE_CODE_TMPDIR).
	// It must be one of Sandbox.Writable: the CLI's shell tool writes there,
	// not in the shared /tmp.
	TmpDir string
	// Parent is the environment to filter. Nil means this process's.
	Parent []string
	// Extra is added to the filtered environment (NAME=value), after it:
	// the sub-agent model the operator's policy sets.
	Extra []string
}

// Run executes one attempt in dir with prompt on stdin, inside the sandbox.
// onEvent gets each stream-json event as it arrives.
func (c Claude) Run(ctx context.Context, dir, prompt string, onEvent func(Event)) (Outcome, error) {
	if len(c.Sandbox.Writable) == 0 {
		return Outcome{}, errors.New("worker: refusing to run without a sandbox policy")
	}
	bin := c.Bin
	if bin == "" {
		p, err := exec.LookPath("claude")
		if err != nil {
			return Outcome{}, ErrMissingCLI
		}
		bin = p
	}
	tools := c.Tools
	if len(tools.Allowed) == 0 && len(tools.Disallowed) == 0 {
		tools = DefaultTools
	}
	argv, err := sandbox.Wrap(c.Sandbox, append([]string{bin}, ClaudeArgs(tools)...)...)
	if err != nil {
		return Outcome{}, fmt.Errorf("worker sandbox: %w", err)
	}
	parent := c.Parent
	if parent == nil {
		parent = os.Environ()
	}
	return Run(ctx, Process{
		Argv:    argv,
		Dir:     dir,
		Env:     append(workerEnv(parent, c.TmpDir), c.Extra...),
		Stdin:   prompt,
		OnEvent: onEvent,
	})
}
