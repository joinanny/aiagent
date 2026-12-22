// internal/world/admin_actions_bundle.go
//
// How an approved commit travels from a room to the admin: as a git bundle.
// The room's own instance, running as the room's user, makes it; the main
// service (root on an --os-users host) never runs git inside a room's
// checkout, whose configuration and hooks the room writes. It only reads the
// bundle's header, in an empty repository of its own, and keeps the file when
// its one tip is the recorded commit. A commit id names its content, so the
// admin session that pushes that id pushes the reviewed work or nothing.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	adminBundleDir = "admin-bundles"
	bundleTimeout  = 50 * time.Second
)

// adminBundleMax bounds a bundle (a variable so tests can lower it).
var adminBundleMax int64 = 20 << 20

var errBundleTooBig = &APIError{413, "AIAGENT_BUNDLE_TOO_BIG", "bundle ใหญ่เกิน 20 MB"}

// gitCommand is git with no hooks and a fixed argv; extraEnv adds to the
// process environment.
func gitCommand(ctx context.Context, dir string, extraEnv []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.WaitDelay = time.Second
	return cmd
}

// makeBundle bundles base..branch of the checkout repo, refusing when the
// branch is no longer at commit. It stops reading at adminBundleMax.
func makeBundle(ctx context.Context, repo, branch, base, commit string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, bundleTimeout)
	defer cancel()
	ref := "refs/heads/" + branch
	head, err := gitCommand(ctx, repo, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
	if err != nil || strings.TrimSpace(string(head)) != commit {
		return nil, ErrConflict("branch ไม่ได้อยู่ที่ commit ที่ตรวจแล้ว ให้ยื่น review ใหม่")
	}
	rev := ref
	if base != "" {
		rev = base + ".." + ref
	}
	cmd := gitCommand(ctx, repo, nil, "bundle", "create", "-q", "-", rev)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(out, adminBundleMax+1))
	if int64(len(b)) > adminBundleMax {
		cancel() // stop git rather than read the rest
		_ = cmd.Wait()
		return nil, errBundleTooBig
	}
	if werr := cmd.Wait(); werr != nil || rerr != nil {
		return nil, ErrConflict("สร้าง git bundle ไม่สำเร็จ")
	}
	return b, nil
}

// handleAdminActionBundle answers the main service from a room's instance.
func (s *Service) handleAdminActionBundle(c fiber.Ctx) error {
	if !s.Collector.IsUserRoom || identity(c).Role != RoleAdmin {
		return s.fail(c, errActionNotFound)
	}
	var body struct {
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
		Base   string `json:"base"`
		Commit string `json:"commit"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badActionBody(c)
	}
	if !insideHome(s.Collector.serviceHome(), body.Repo) || !validBranch(body.Branch) || !actionCommitRE.MatchString(body.Commit) ||
		(body.Base != "" && !actionCommitRE.MatchString(body.Base)) {
		return s.fail(c, ErrBadRequest("ข้อมูล repo ของหน้าตรวจไม่ถูกต้อง"))
	}
	b, err := makeBundle(c.Context(), filepath.Clean(body.Repo), body.Branch, body.Base, body.Commit)
	if err != nil {
		return s.fail(c, err)
	}
	c.Set("Content-Type", "application/octet-stream")
	return c.Send(b)
}

// downloadBundle asks a room's instance for a bundle and writes it to w,
// reading no more than adminBundleMax.
func (o *OSUsers) downloadBundle(ctx context.Context, name string, body []byte, w io.Writer) error {
	if !osUserRE.MatchString(name) {
		return errors.New("bad room name")
	}
	tok, err := os.ReadFile(filepath.Join(o.TokenDir, name+".token"))
	if err != nil {
		return errors.New("ห้องของผู้ใช้นี้ยังตั้งค่าไม่เสร็จ")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://instance"+apiPrefix+"/admin-actions/bundle", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(TokenHeader, strings.TrimSpace(string(tok)))
	req.Header.Set(forwardedHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client(name).Do(req)
	if err != nil {
		return errors.New("ห้องของผู้ใช้นี้ไม่ตอบ")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var env struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&env)
		return errors.New("ห้องสร้าง bundle ไม่ได้ (" + resp.Status + ") " + truncateRunes(Redact(env.Message), 200))
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, adminBundleMax+1))
	if err != nil {
		return errors.New("ห้องของผู้ใช้นี้ไม่ตอบ")
	}
	if n > adminBundleMax {
		return errors.New(errBundleTooBig.Msg)
	}
	return nil
}

// bundleTip reads path's header in a fresh empty bare repository under dir,
// with no system or global configuration and no hooks, and reports whether
// its only ref is branch at commit.
func bundleTip(ctx context.Context, dir, path, branch, commit string) error {
	repo, err := os.MkdirTemp(dir, "verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(repo)
	env := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=" + repo, "XDG_CONFIG_HOME=" + repo}
	if err := gitCommand(ctx, repo, env, "init", "-q", "--bare", "--template=").Run(); err != nil {
		return errors.New("ตรวจ bundle ไม่ได้")
	}
	out, err := gitCommand(ctx, repo, env, "bundle", "list-heads", path).Output()
	if err != nil || string(out) != commit+" refs/heads/"+branch+"\n" {
		return errors.New("bundle จากห้องไม่ตรงกับ commit ที่อนุมัติ")
	}
	return nil
}

// fetchBundle returns the path of a's verified bundle, asking the room for it
// the first time.
func (s *Service) fetchBundle(ctx context.Context, a AdminAction) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, bundleTimeout)
	defer cancel()
	dir, err := filepath.Abs(filepath.Join(s.Store.dir, adminBundleDir))
	if err != nil || !adminActionIDRE.MatchString(a.ID) || s.OSUsers == nil {
		return "", errors.New("ตรวจ bundle ไม่ได้")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	final := filepath.Join(dir, a.ID+".bundle")
	if _, err := os.Stat(final); err == nil {
		return final, bundleTip(ctx, dir, final, a.Branch, a.Commit)
	}
	tmp, err := os.CreateTemp(dir, "part-*") // 0600
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	body, _ := json.Marshal(map[string]string{"repo": a.Repo, "branch": a.Branch, "base": a.Base, "commit": a.Commit})
	err = s.OSUsers.downloadBundle(ctx, a.Room, body, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if err := bundleTip(ctx, dir, tmp.Name(), a.Branch, a.Commit); err != nil {
		return "", err
	}
	return final, os.Rename(tmp.Name(), final)
}
