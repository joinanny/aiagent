package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"

	"github.com/joinanny/aiagent/internal/audit"
	"github.com/joinanny/aiagent/internal/world"
)

// adminActionCmd runs `aiagent admin-action` on the state directory
// (world/admin_actions_cli.go). It never creates one: a report goes to the
// records the service already keeps.
func adminActionCmd(args []string) {
	fs := flag.NewFlagSet("aiagent admin-action", flag.ExitOnError)
	stateDir := stateDirFlag(fs)
	_ = fs.Parse(args)
	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
	}
	if _, err := os.Stat(dir); err != nil {
		fmt.Fprintf(os.Stderr, "aiagent: state dir: %v\n", err)
		os.Exit(1)
	}
	lg, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "aiagent: audit log: %v\n", err)
		os.Exit(1)
	}
	defer lg.Close()
	actor := "cli"
	if u, err := user.Current(); err == nil {
		actor = "cli:" + u.Username
	}
	if err := world.RunAdminAction(fs.Args(), os.Stdout, dir, lg, actor); err != nil {
		fmt.Fprintf(os.Stderr, "aiagent: %v\n", err)
		lg.Close()
		os.Exit(1)
	}
}
