// Command gpunode shares one GPU box with a small team over MCP.
//
//	gpunode init                     make the admin token (shown once)
//	gpunode user add <name>          make a gpu_ token (shown once)
//	gpunode user list
//	gpunode user revoke <id>
//	gpunode serve [--addr 127.0.0.1:8790]
//
// serve listens on loopback only; the team reaches it through cloudflared.
// See docs/GPUNODE.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hotkhwan/aiagent/internal/gpunode"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gpunode:", err)
		os.Exit(1)
	}
}

const usage = "usage: gpunode init | user add <name> | user list | user revoke <id> | serve [--addr 127.0.0.1:8790]"

func defaultStateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "gpunode")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gpunode")
}

func defaultSMI() string {
	const wsl = "/usr/lib/wsl/lib/nvidia-smi"
	if _, err := os.Stat(wsl); err == nil {
		return wsl
	}
	return "nvidia-smi"
}

func openStore(dir string) (*gpunode.Store, error) {
	return gpunode.OpenStore(filepath.Join(dir, "tokens.json"))
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	if cmd == "user" {
		if len(rest) == 0 {
			return errors.New(usage)
		}
		cmd, rest = "user "+rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("gpunode "+cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	state := fs.String("state", defaultStateDir(), "state directory")
	addr := fs.String("addr", "127.0.0.1:8790", "listen address (loopback only)")
	smi := fs.String("nvidia-smi", defaultSMI(), "path to nvidia-smi")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	st, err := openStore(*state)
	if err != nil {
		return err
	}

	switch cmd {
	case "init":
		tok, err := st.InitAdmin()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "admin token (shown once, only its SHA-256 is stored):\n%s\n", tok)
	case "user add":
		if fs.NArg() != 1 {
			return errors.New("usage: gpunode user add <name>")
		}
		tok, u, err := st.AddUser(fs.Arg(0))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s (%s) token (shown once):\n%s\n", u.Name, u.ID, tok)
	case "user list":
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tCREATED\tREVOKED")
		for _, u := range st.Users() {
			revoked := "-"
			if !u.RevokedAt.IsZero() {
				revoked = u.RevokedAt.Format(time.RFC3339)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", u.ID, u.Name, u.CreatedAt.Format(time.RFC3339), revoked)
		}
		return tw.Flush()
	case "user revoke":
		if fs.NArg() != 1 {
			return errors.New("usage: gpunode user revoke <id>")
		}
		return st.Revoke(fs.Arg(0))
	case "serve":
		return serve(ctx, *addr, gpunode.NewServer(st, gpunode.NvidiaSMI{Path: *smi}), out)
	default:
		return errors.New(usage)
	}
	return nil
}

func serve(ctx context.Context, addr string, s *gpunode.Server, out io.Writer) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("addr %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("addr %q: serve listens on loopback only; expose it with cloudflared", addr)
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	fmt.Fprintf(out, "gpunode %s: MCP at http://%s/mcp\n", gpunode.Version, addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shut)
	}
}
