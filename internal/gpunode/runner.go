package gpunode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// Mount binds a host path into a container, read-only unless RW.
type Mount struct {
	Host, Container string
	RW              bool
}

// RunSpec is one container. Every field is set by gpunode, never copied from a
// user, apart from values that recipe validation has already checked.
type RunSpec struct {
	Name       string
	Image      string
	Entrypoint string
	Args       []string
	Mounts     []Mount
	Env        map[string]string
	GPU        bool
	MemoryMiB  int
	CPUs       int
}

// Runner runs containers. Run blocks until the container ends; when ctx ends
// first, Run must stop the container before it returns.
type Runner interface {
	Run(ctx context.Context, spec RunSpec, log io.Writer) error
	// Remove force-removes a container left over from an earlier gpunode process.
	Remove(ctx context.Context, name string) error
}

// podmanArgs builds the argv for `podman run`. No shell is involved; each
// element reaches podman as is.
func podmanArgs(s RunSpec) []string {
	a := []string{"run", "--rm", "--name", s.Name, "--label", "gpunode=1",
		"--network=none", "--cap-drop=all", "--security-opt=no-new-privileges",
		"--pids-limit=2048",
		"--memory=" + strconv.Itoa(s.MemoryMiB) + "m", "--memory-swap=" + strconv.Itoa(s.MemoryMiB) + "m",
		"--cpus=" + strconv.Itoa(s.CPUs), "--shm-size=2g"}
	if s.GPU {
		a = append(a, "--device", "nvidia.com/gpu=all")
	}
	for _, m := range s.Mounts {
		mode := "ro"
		if m.RW {
			mode = "rw"
		}
		a = append(a, "-v", m.Host+":"+m.Container+":"+mode)
	}
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		a = append(a, "-e", k+"="+s.Env[k])
	}
	if s.Entrypoint != "" {
		a = append(a, "--entrypoint", s.Entrypoint)
	}
	a = append(a, s.Image)
	return append(a, s.Args...)
}

// Podman runs containers with rootless podman at Path.
type Podman struct{ Path string }

func (p Podman) Run(ctx context.Context, s RunSpec, log io.Writer) error {
	// not CommandContext: killing the podman client would leave the container
	// running, so a cancel goes through `podman stop` instead.
	cmd := exec.Command(p.Path, podmanArgs(s)...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("podman run: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return exitErr(err)
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_ = exec.CommandContext(stop, p.Path, "stop", "-t", "10", s.Name).Run()
		select {
		case <-done:
		case <-stop.Done():
			_ = cmd.Process.Kill()
			<-done
		}
		return ctx.Err()
	}
}

func exitErr(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Errorf("container exited with code %d", ee.ExitCode())
	}
	return err
}

func (p Podman) Remove(ctx context.Context, name string) error {
	return exec.CommandContext(ctx, p.Path, "rm", "-f", "--ignore", name).Run()
}
