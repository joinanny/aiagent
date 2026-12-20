package main

import (
	"context"
	"flag"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hotkhwan/aiagent/internal/world"
)

// mcpCmd is the MCP server aiagent puts into every session it starts
// (world/agentmcp.go): Claude Code and Codex spawn it on stdio. stdout carries
// MCP only; notes go to stderr. No credential is taken on the command line.
func mcpCmd(args []string) {
	fs := flag.NewFlagSet("aiagent mcp", flag.ExitOnError)
	stateDir := stateDirFlag(fs)
	base := fs.String("url", envOr("AIAGENT_URL", "http://127.0.0.1:8890"), "the local aiagent service (loopback only)")
	_ = fs.Parse(args)
	if err := world.CheckChannelURL(*base); err != nil {
		os.Stderr.WriteString("aiagent mcp: " + err.Error() + "\n")
		os.Exit(2)
	}
	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
	}
	home, _ := os.UserHomeDir()
	tools := &world.AgentToolsHTTP{
		BaseURL:  *base,
		StateDir: dir,
		Pid:      os.Getpid(),
		// longer than get_result's longest wait
		Client: &http.Client{Timeout: 90 * time.Second},
		File: func(title, summary, sid, runtime, cwd string, page []byte) (string, error) {
			// a room's sandboxed agent cannot write here, but rooms do not
			// get these tools (their instance is not on loopback)
			r, err := world.FileReview(home, title, summary, sid, runtime, cwd, nil, page, time.Now())
			if err != nil {
				return "", err
			}
			return r.ID, nil
		},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := world.RunAgentMCP(ctx, os.Stdin, os.Stdout, os.Stderr, tools); err != nil {
		os.Stderr.WriteString("aiagent mcp: " + err.Error() + "\n")
		os.Exit(1)
	}
}
