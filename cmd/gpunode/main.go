// Command gpunode shares one GPU box with a small team over MCP.
//
//	gpunode init                     make the admin token (shown once)
//	gpunode admin rotate             replace the admin token (new one shown once)
//	gpunode user add <name>          make a gpu_ token (shown once)
//	gpunode user list
//	gpunode user revoke <id>
//	gpunode quota set [--gpu-min N] [--vram-mib N] [--images N] <id|name>
//	gpunode serve [--addr 127.0.0.1:8790] [--reserve-mib 3072] [--disk-path /mnt/c] [--dataset-root DIR]...
//	gpunode dataset convert-yolo --src DIR --dst DIR [--box-lines skip-image|rect|skip|no-mask] [--not-annotated CLASS=LIST]...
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
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/joinanny/aiagent/internal/gpunode"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gpunode:", err)
		os.Exit(1)
	}
}

const usage = "usage: gpunode init | admin rotate | user add <name> | user list | user revoke <id> | quota set [--gpu-min N] [--vram-mib N] [--images N] <user> | serve [--addr 127.0.0.1:8790] | dataset convert-yolo --src DIR --dst DIR"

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

// roots collects a repeatable --dataset-root flag.
type roots []string

func (r *roots) String() string     { return strings.Join(*r, ",") }
func (r *roots) Set(v string) error { *r = append(*r, v); return nil }

// classLists collects a repeatable --not-annotated CLASS=LIST flag.
type classLists map[string]string

func (c classLists) String() string { return "" }
func (c classLists) Set(v string) error {
	class, file, _ := strings.Cut(v, "=")
	if class == "" || file == "" {
		return fmt.Errorf("%q: want CLASS=LIST", v)
	}
	if _, dup := c[class]; dup {
		return fmt.Errorf("class %s given twice", class)
	}
	c[class] = file
	return nil
}

func openStore(dir string) (*gpunode.Store, error) {
	return gpunode.OpenStore(filepath.Join(dir, "tokens.json"))
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	if cmd == "user" || cmd == "quota" || cmd == "admin" || cmd == "dataset" {
		if len(rest) == 0 {
			return errors.New(usage)
		}
		cmd, rest = cmd+" "+rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("gpunode "+cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	state := fs.String("state", defaultStateDir(), "state directory")
	addr := fs.String("addr", "127.0.0.1:8790", "listen address (loopback only)")
	smi := fs.String("nvidia-smi", defaultSMI(), "path to nvidia-smi")
	gpuMin := fs.Int("gpu-min", -1, "quota: total GPU minutes")
	vramMiB := fs.Int("vram-mib", -1, "quota: VRAM cap in MiB")
	images := fs.Int("images", -1, "quota: prediction images")
	podman := fs.String("podman", "podman", "path to podman")
	reserve := fs.Int("reserve-mib", 3072, "VRAM kept for the box's own services")
	diskPath := fs.String("disk-path", "/mnt/c", "refuse uploads when this disk has less than --disk-min-gb free")
	diskMin := fs.Int("disk-min-gb", 50, "free space needed at --disk-path for uploads")
	memMiB := fs.Int("container-mem-mib", 12288, "RAM per container")
	cpus := fs.Int("container-cpus", 8, "CPUs per container")
	var dataRoots roots
	fs.Var(&dataRoots, "dataset-root", "directory under which the admin may register server datasets (repeatable)")
	srcDir := fs.String("src", "", "convert-yolo: YOLO dataset directory (data.yaml, images/, labels/)")
	dstDir := fs.String("dst", "", "convert-yolo: new COCO directory (must not exist or be empty)")
	boxLines := fs.String("box-lines", gpunode.BoxLinesSkipImage, "convert-yolo: box-only lines: skip-image, rect, skip or no-mask")
	notAnnotated := classLists{}
	fs.Var(notAnnotated, "not-annotated", "convert-yolo: CLASS=LIST, a file in --src naming the images where CLASS was not labelled (repeatable)")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if cmd == "dataset convert-yolo" {
		if fs.NArg() != 0 {
			return errors.New("usage: gpunode dataset convert-yolo --src DIR --dst DIR [--box-lines skip-image|rect|skip|no-mask] [--not-annotated CLASS=LIST]...")
		}
		rep, err := gpunode.ConvertYOLO(*srcDir, *dstDir, gpunode.YOLOOptions{BoxLines: *boxLines, NotAnnotated: notAnnotated})
		printYOLOReport(out, rep)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s\n", *dstDir)
		return nil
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
	case "admin rotate":
		if fs.NArg() != 0 {
			return errors.New("usage: gpunode admin rotate")
		}
		tok, err := st.RotateAdmin()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "new admin token (shown once; the old one no longer works):\n%s\n", tok)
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
		fmt.Fprintln(tw, "ID\tNAME\tCREATED\tREVOKED\tGPU-MIN\tVRAM-MIB\tIMAGES\tPAUSED")
		for _, u := range st.Users() {
			revoked := "-"
			if !u.RevokedAt.IsZero() {
				revoked = u.RevokedAt.Format(time.RFC3339)
			}
			q := u.Quota
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%d\t%d\t%v\n", u.ID, u.Name, u.CreatedAt.Format(time.RFC3339), revoked,
				q.GPUMinutes, q.VRAMMiB, q.Images, q.Paused)
		}
		return tw.Flush()
	case "user revoke":
		if fs.NArg() != 1 {
			return errors.New("usage: gpunode user revoke <id>")
		}
		return st.Revoke(fs.Arg(0))
	case "quota set":
		if fs.NArg() != 1 {
			return errors.New("usage: gpunode quota set [--gpu-min N] [--vram-mib N] [--images N] <id|name>")
		}
		var c gpunode.QuotaChange
		for _, f := range []struct {
			v   *int
			dst **int
		}{{gpuMin, &c.GPUMinutes}, {vramMiB, &c.VRAMMiB}, {images, &c.Images}} {
			if *f.v >= 0 {
				*f.dst = f.v
			}
		}
		u, err := st.SetQuota(fs.Arg(0), c)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s (%s): %d GPU minutes, %d MiB VRAM, %d images, paused %v\n",
			u.Name, u.ID, u.Quota.GPUMinutes, u.Quota.VRAMMiB, u.Quota.Images, u.Quota.Paused)
	case "serve":
		if err := checkLoopback(*addr); err != nil {
			return err
		}
		gpu := gpunode.NvidiaSMI{Path: *smi}
		cfg := gpunode.Config{
			WorkDir:      filepath.Join(*state, "work"),
			SockDir:      filepath.Join(*state, "sock"),
			StatePath:    filepath.Join(*state, "state.json"),
			ReserveMiB:   *reserve,
			GuardMiB:     256,
			MemoryMiB:    *memMiB,
			CPUs:         *cpus,
			DiskPath:     *diskPath,
			DiskMinBytes: uint64(*diskMin) << 30,
			DatasetRoots: dataRoots,
		}
		gpunode.DefaultLimits(&cfg)
		mgr, err := gpunode.NewManager(cfg, st, gpu, gpunode.Podman{Path: *podman})
		if err != nil {
			return err
		}
		s := gpunode.NewServer(st, gpu)
		s.SetManager(mgr)
		mctx, cancel := context.WithCancel(ctx)
		mgr.Start(mctx)
		err = serve(ctx, *addr, s, out)
		cancel()
		mgr.Wait()
		return err
	default:
		return errors.New(usage)
	}
	return nil
}

func printYOLOReport(out io.Writer, r gpunode.YOLOReport) {
	if r.Source == "" {
		return
	}
	fmt.Fprintf(out, "source %s\nclasses: %s\n", r.Source, strings.Join(r.Classes, ", "))
	for _, name := range []string{"train", "valid", "test"} {
		if sp, ok := r.Splits[name]; ok {
			fmt.Fprintf(out, "%s: %d images, %d annotations (%d without a mask), %d background, %d with a class not annotated\n",
				name, sp.Images, sp.Annotations, sp.NoMask, sp.Background, sp.NotExhaustive)
		}
	}
	fmt.Fprintf(out, "images linked %d, copied %d\n", r.Linked, r.Copied)
	fmt.Fprintf(out, "box-only lines %d (%s), images dropped for them %d\n", r.BoxLines, r.BoxLinesMode, r.DroppedImages)
	fmt.Fprintf(out, "bad lines %d, bad images %d, label files without image %d, listed names without image %d\n",
		r.BadLines, r.BadImages, r.MissingImages, r.UnknownListed)
	for _, p := range r.Problems {
		fmt.Fprintf(out, "  %s\n", p)
	}
}

func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("addr %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("addr %q: serve listens on loopback only; expose it with cloudflared", addr)
	}
	return nil
}

func serve(ctx context.Context, addr string, s *gpunode.Server, out io.Writer) error {
	if err := checkLoopback(addr); err != nil {
		return err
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
