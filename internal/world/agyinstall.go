// internal/world/agyinstall.go
//
// Installing the Antigravity CLI (agy) without a terminal. Google's own
// installer (https://antigravity.google/cli/install.sh) reads a manifest per
// platform from its updater, downloads the archive it names, checks its
// SHA-512 against the manifest and puts the binary in ~/.local/bin/agy; then
// it runs `agy install` to edit shell profiles. This does the same steps
// except the last: the service finds agy in ~/.local/bin by itself.
//
// The web's "Update all CLIs" runs `aiagent install-agy` through tmux
// (clis.go), because the service sees its home read-only.
//
// As root on Linux the binary goes to /usr/local/bin/agy (root-owned, 0755)
// instead, so the rooms — OS users of their own under ProtectSystem=strict,
// some with ProtectHome=tmpfs — find it on their PATH; root's old
// ~/.local/bin/agy becomes a link to it (v1.29.1).
package world

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SystemAgyPath is where root installs agy for every room.
const SystemAgyPath = "/usr/local/bin/agy"

// AgyTarget is where install-agy puts the binary for this user, and the path
// of root's own earlier copy to turn into a link to it ("" for none).
func AgyTarget(euid int, goos, home string) (dest, link string) {
	own := filepath.Join(home, ".local", "bin", "agy")
	if euid == 0 && goos == "linux" {
		return SystemAgyPath, own
	}
	return own, ""
}

// LinkAgy replaces a regular file at link (root's own earlier copy) with a
// symlink to dest, so the old path keeps working and runs the same version.
// No file there, or a symlink already, is left as it is.
func LinkAgy(link, dest string) error {
	fi, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	tmp := link + ".aiagent-link"
	_ = os.Remove(tmp)
	if err := os.Symlink(dest, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

// AgyManifestBase is Google's updater, the one its install.sh uses.
const AgyManifestBase = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"

const maxAgyDownload = 1 << 30

// AgyPlatform is the manifest name for this machine (linux_amd64,
// linux_arm64_musl, darwin_arm64, ...), as install.sh picks it.
func AgyPlatform() (string, error) {
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" || (runtime.GOOS != "linux" && runtime.GOOS != "darwin") {
		return "", fmt.Errorf("Antigravity CLI has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	p := runtime.GOOS + "_" + arch
	if runtime.GOOS == "linux" && (fileExists("/lib/libc.musl-x86_64.so.1") || fileExists("/lib/libc.musl-aarch64.so.1")) {
		p += "_musl"
	}
	return p, nil
}

// InstallAgy installs the platform's current agy at dest and returns its
// version. Nothing is written unless the archive matches the manifest's
// SHA-512.
func InstallAgy(ctx context.Context, client *http.Client, base, platform, dest string) (string, error) {
	var m struct {
		Version string `json:"version"`
		URL     string `json:"url"`
		SHA512  string `json:"sha512"`
	}
	b, err := httpGet(ctx, client, base+platform+".json", 64<<10)
	if err != nil {
		return "", fmt.Errorf("manifest: %w", err)
	}
	if err := json.Unmarshal(b, &m); err != nil || m.URL == "" || len(m.SHA512) != 128 {
		return "", errors.New("manifest: not the expected JSON")
	}
	bu, _ := url.Parse(base)
	du, err := url.Parse(m.URL)
	if err != nil || bu == nil || du.Scheme != bu.Scheme {
		return "", errors.New("manifest: the download is not over " + bu.Scheme)
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	arch, err := os.CreateTemp(dir, ".agy-download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(arch.Name())
	defer arch.Close()
	req, err := http.NewRequestWithContext(ctx, "GET", m.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: %s", resp.Status)
	}
	h := sha512.New()
	n, err := io.Copy(io.MultiWriter(arch, h), io.LimitReader(resp.Body, maxAgyDownload+1))
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	if n > maxAgyDownload {
		return "", errors.New("download: too large")
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(m.SHA512) {
		return "", errors.New("the download does not match the manifest's SHA-512; nothing installed")
	}
	if _, err := arch.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var bin io.Reader = arch
	if strings.Contains(du.Path, ".tar.gz") {
		gz, err := gzip.NewReader(arch)
		if err != nil {
			return "", err
		}
		tr := tar.NewReader(gz)
		for {
			hd, err := tr.Next()
			if err != nil {
				return "", errors.New("the archive has no antigravity binary")
			}
			if hd.Name == "antigravity" && hd.Typeflag == tar.TypeReg {
				bin = io.LimitReader(tr, maxAgyDownload)
				break
			}
		}
	}
	out, err := os.CreateTemp(dir, ".agy-new-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(out.Name())
	if _, err := io.Copy(out, bin); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Chmod(0o755); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(out.Name(), dest); err != nil {
		return "", err
	}
	return m.Version, nil
}

func httpGet(ctx context.Context, client *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}
