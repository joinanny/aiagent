package world

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// agyRelease serves a manifest and a tar.gz holding "antigravity", the way
// Google's updater does; sum overrides the manifest's checksum.
func agyRelease(t *testing.T, body []byte, sum string) *httptest.Server {
	t.Helper()
	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "antigravity", Mode: 0o755, Size: int64(len(body))})
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = gz.Close()
	if sum == "" {
		s := sha512.Sum512(tgz.Bytes())
		sum = hex.EncodeToString(s[:])
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifests/linux_amd64.json":
			fmt.Fprintf(w, `{"version":"1.5.26","url":%q,"sha512":%q}`, srv.URL+"/cli_linux_x64.tar.gz", sum)
		case "/cli_linux_x64.tar.gz":
			_, _ = w.Write(tgz.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The Antigravity CLI is installed as Google's own installer does it: the
// platform's manifest, the archive it names, its SHA-512 checked, and only
// the binary written to ~/.local/bin/agy (no shell profile edits).
func TestInstallAgyChecksTheManifestChecksum(t *testing.T) {
	srv := agyRelease(t, []byte("#!agy 1.5.26\n"), "")
	dest := filepath.Join(t.TempDir(), ".local", "bin", "agy")
	v, err := InstallAgy(context.Background(), srv.Client(), srv.URL+"/manifests/", "linux_amd64", dest)
	if err != nil || v != "1.5.26" {
		t.Fatalf("install: %q %v", v, err)
	}
	b, err := os.ReadFile(dest)
	if err != nil || string(b) != "#!agy 1.5.26\n" {
		t.Fatalf("agy = %q %v", b, err)
	}
	if fi, _ := os.Stat(dest); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}

	bad := agyRelease(t, []byte("#!evil\n"), strings.Repeat("0", 128))
	dest2 := filepath.Join(t.TempDir(), "agy")
	if _, err := InstallAgy(context.Background(), bad.Client(), bad.URL+"/manifests/", "linux_amd64", dest2); err == nil {
		t.Fatal("a checksum that does not match was installed")
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Fatal("something was written after a bad checksum")
	}
}

// "Update all CLIs" on the web installs Antigravity when it is missing:
// `aiagent install-agy` through tmux, outside the service's read-only view
// of its home, with no shell string built from anything but this binary's
// path.
func TestUpdateCLIsInstallsAMissingAgy(t *testing.T) {
	bin := installedCLIs(t)
	f := &fakeCLI{versions: map[string]string{"claude": "2.1.318", "codex": "0.166.0"}}
	c := &Collector{Runner: f, ClaudePath: filepath.Join(bin, "claude"), TmuxPath: "tmux", InstallAgy: true}
	c.runCLIUpdates(context.Background())
	var agy *CLIUpdate
	for i, r := range c.CLIUpdateStatus().Results {
		if r.Name == "agy" {
			agy = &c.CLIUpdateStatus().Results[i]
		}
	}
	if agy == nil || agy.Method != "install" {
		t.Fatalf("results = %+v", c.CLIUpdateStatus().Results)
	}
	want := "tmux run-shell " + shellQuote(reviewBin()) + " install-agy"
	found := false
	for _, l := range f.calls {
		found = found || l == want
	}
	if !found {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}

	// off (macOS, or a room): nothing is installed
	f.calls = nil
	c.InstallAgy = false
	c.runCLIUpdates(context.Background())
	for _, l := range f.calls {
		if strings.Contains(l, "install-agy") {
			t.Fatalf("installed while off: %q", f.calls)
		}
	}
}

// Rooms are OS users of their own and cannot run root's ~/.local/bin/agy
// (owner, 2026-12-09: "this CLI is not installed on this machine" in every
// room). As root on Linux the CLI goes to /usr/local/bin/agy, on every room's
// PATH and visible under ProtectSystem=strict and ProtectHome=tmpfs; root's
// old path becomes a link to it. Anyone else keeps ~/.local/bin/agy.
func TestAgyTargetIsSystemWideForRoot(t *testing.T) {
	for _, c := range []struct {
		euid       int
		goos       string
		dest, link string
	}{
		{0, "linux", SystemAgyPath, "/root/.local/bin/agy"},
		{700005, "linux", "/root/.local/bin/agy", ""},
		{0, "darwin", "/root/.local/bin/agy", ""},
	} {
		dest, link := AgyTarget(c.euid, c.goos, "/root")
		if dest != c.dest || link != c.link {
			t.Errorf("AgyTarget(%d, %s) = %q %q, want %q %q", c.euid, c.goos, dest, link, c.dest, c.link)
		}
	}
	if SystemAgyPath != "/usr/local/bin/agy" {
		t.Fatalf("SystemAgyPath = %q", SystemAgyPath)
	}
}

// Root's own copy is replaced by a link to the system one, so root keeps
// working from the same path and runs the same version as the rooms.
func TestLinkAgyKeepsRootsPath(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "usr", "agy")
	link := filepath.Join(dir, "home", ".local", "bin", "agy")
	for _, p := range []string{dest, link} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
	}
	_ = os.WriteFile(dest, []byte("new"), 0o755)
	_ = os.WriteFile(link, []byte("old"), 0o755)
	if err := LinkAgy(link, dest); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(link); err != nil || to != dest {
		t.Fatalf("link = %q %v", to, err)
	}
	if b, _ := os.ReadFile(link); string(b) != "new" {
		t.Fatalf("root's path runs %q", b)
	}
	// again: nothing to do
	if err := LinkAgy(link, dest); err != nil {
		t.Fatal(err)
	}
	// no copy of root's own: nothing is made
	none := filepath.Join(dir, "none", "agy")
	if err := LinkAgy(none, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(none); err == nil {
		t.Fatal("a link was made where root had none")
	}
}

// Root with agy only in its own ~/.local/bin: "Update all CLIs" still
// installs the system-wide copy; once it is there, the button updates it
// with the same checked install.
func TestUpdateCLIsInstallsSystemAgyForRoot(t *testing.T) {
	bin := installedCLIs(t)
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sys := filepath.Join(t.TempDir(), "agy")
	f := &fakeCLI{versions: map[string]string{"claude": "2.1.318", "codex": "0.166.0"}}
	c := &Collector{Runner: f, ClaudePath: filepath.Join(bin, "claude"), TmuxPath: "tmux", InstallAgy: true, SystemAgy: sys}
	want := "tmux run-shell " + shellQuote(reviewBin()) + " install-agy"
	count := func() int {
		n := 0
		for _, l := range f.calls {
			if l == want {
				n++
			}
		}
		return n
	}
	c.runCLIUpdates(context.Background())
	if count() != 1 {
		t.Fatalf("missing system agy: calls = %q", f.calls)
	}
	// the system copy is there (root's path links to it)
	_ = os.WriteFile(sys, []byte("#!/bin/sh\n"), 0o755)
	_ = os.Remove(filepath.Join(bin, "agy"))
	_ = os.Symlink(sys, filepath.Join(bin, "agy"))
	f.calls, c.cli.results = nil, nil
	c.runCLIUpdates(context.Background())
	if count() != 1 {
		t.Fatalf("system agy not updated once: calls = %q", f.calls)
	}
	for _, r := range c.CLIUpdateStatus().Results {
		if r.Name == "agy" && r.Error != "" {
			t.Fatalf("agy result = %+v", r)
		}
	}
}
