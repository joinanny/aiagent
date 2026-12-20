package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"

	"github.com/hotkhwan/aiagent/internal/audit"
	"github.com/hotkhwan/aiagent/internal/world"
)

// recordsCmd runs `aiagent records` on the state directory. It needs no token:
// writing the state directory is the permission (world/records_cli.go).
func recordsCmd(args []string) {
	fs := flag.NewFlagSet("aiagent records", flag.ExitOnError)
	stateDir := stateDirFlag(fs)
	_ = fs.Parse(args)
	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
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
	if err := world.RunRecords(fs.Args(), os.Stdin, os.Stdout, dir, lg, actor); err != nil {
		fmt.Fprintf(os.Stderr, "aiagent: %v\n", err)
		lg.Close()
		os.Exit(1)
	}
}

// adoptCmd runs `aiagent adopt` on the state directory (world/adopt.go).
func adoptCmd(args []string) {
	fs := flag.NewFlagSet("aiagent adopt", flag.ExitOnError)
	stateDir := stateDirFlag(fs)
	_ = fs.Parse(args)
	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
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
	if err := world.RunAdopt(fs.Args(), os.Stdout, dir, lg, actor); err != nil {
		fmt.Fprintf(os.Stderr, "aiagent: %v\n", err)
		lg.Close()
		os.Exit(1)
	}
}
