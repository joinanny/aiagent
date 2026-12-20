// internal/world/handback.go
//
// Hand-back: the files a worker gives back to the session that ordered a
// task (ADR 0002). A path in the worker's text is not a delivery: it may sit
// in another OS user's home. The worker names a file; the service copies it
// into <state>/handback/<taskId>/, hashes it and writes manifest.json; the
// orderer is given only files the service verifies again when it asks.
package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	handbackMaxFiles = 50
	handbackMaxBytes = 100 << 20
	handbackTTL      = 24 * time.Hour
	manifestFile     = "manifest.json"
)

// HandbackFile is one entry of manifest.json.
type HandbackFile struct {
	AssetID string    `json:"assetId"`
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	AddedAt time.Time `json:"addedAt"`
}

// Manifest is manifest.json of one task.
type Manifest struct {
	TaskID  string         `json:"taskId"`
	Created time.Time      `json:"createdAt"`
	Files   []HandbackFile `json:"files"`
}

// Delivered is a verified file with the path the orderer can open.
type Delivered struct {
	HandbackFile
	Path string `json:"path"`
}

// NotDelivered is a manifest entry that failed verification.
type NotDelivered struct {
	AssetID string `json:"assetId"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
}

// HandbackList is what the orderer gets: nothing outside Delivered counts as
// delivered.
type HandbackList struct {
	TaskID       string         `json:"taskId"`
	Delivered    []Delivered    `json:"delivered"`
	NotDelivered []NotDelivered `json:"notDelivered"`
}

// Exchange is the root-owned broker folder.
type Exchange struct {
	Root string
	Now  func() time.Time
	// Grant gives the named OS users read access to path (an ACL on
	// --os-users hosts); nil when everyone is one user.
	Grant func(path string, users []string, perm string) error
	// uidOf is the owner of a file; replaced in tests.
	uidOf func(os.FileInfo) (int, bool)
	mu    sync.Mutex
}

var handbackTaskRE = regexp.MustCompile(`^t[0-9a-f]{12}$`)
var handbackNameBad = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func (x *Exchange) now() time.Time {
	if x.Now != nil {
		return x.Now()
	}
	return time.Now()
}

func fileUID(fi os.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

func (x *Exchange) uid(fi os.FileInfo) (int, bool) {
	if x.uidOf != nil {
		return x.uidOf(fi)
	}
	return fileUID(fi)
}

func (x *Exchange) dir(taskID string) (string, error) {
	if !handbackTaskRE.MatchString(taskID) {
		return "", ErrBadRequest("bad task id")
	}
	return filepath.Join(x.Root, taskID), nil
}

// safeName keeps a file's base name to plain characters.
func safeName(p string) string {
	n := handbackNameBad.ReplaceAllString(filepath.Base(p), "_")
	n = strings.TrimLeft(n, ".")
	if n == "" {
		n = "file"
	}
	if len(n) > 80 {
		n = n[:80]
	}
	return n
}

func (x *Exchange) load(dir string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

// Add copies src into the exchange of taskID. src must lie inside one of
// roots (lexically), with no symlink on the way, be a regular file owned by
// the owner of that root, and fit the caps. users are the OS users that may
// read the exchange (the two parties) on a host with rooms.
func (x *Exchange) Add(taskID, src string, roots []string, users []string) (HandbackFile, error) {
	var hf HandbackFile
	dir, err := x.dir(taskID)
	if err != nil {
		return hf, err
	}
	if !filepath.IsAbs(src) || strings.ContainsAny(src, "\x00\n\r") {
		return hf, ErrBadRequest("the file is an absolute path")
	}
	src = filepath.Clean(src)
	f, rootUID, err := openInside(src, roots, x)
	if err != nil {
		return hf, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return hf, ErrBadRequest("cannot read that file")
	}
	if !fi.Mode().IsRegular() {
		return hf, ErrBadRequest("only a plain file can be handed back (no folder, link or device)")
	}
	if u, ok := x.uid(fi); !ok || u != rootUID {
		return hf, ErrBadRequest("that file does not belong to the worker's own user")
	}
	if fi.Size() > handbackMaxBytes {
		return hf, ErrBadRequest("that file is over the 100 MB cap")
	}

	x.mu.Lock()
	defer x.mu.Unlock()
	if err := os.MkdirAll(x.Root, 0o711); err != nil {
		return hf, err
	}
	_ = os.Chmod(x.Root, 0o711)
	m, merr := x.load(dir)
	if merr != nil {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return hf, err
		}
		m = Manifest{TaskID: taskID, Created: x.now().UTC()}
		if x.Grant != nil && len(users) > 0 {
			if err := x.Grant(dir, users, "rx"); err != nil {
				return hf, err
			}
		}
	}
	if len(m.Files) >= handbackMaxFiles {
		return hf, ErrConflict("50 files at most in one hand-back")
	}
	var total int64
	for _, e := range m.Files {
		total += e.Size
	}
	if total+fi.Size() > handbackMaxBytes {
		return hf, ErrConflict("100 MB at most in one hand-back")
	}
	id, _ := randomHex(4)
	hf = HandbackFile{AssetID: "a" + id, Name: safeName(src), AddedAt: x.now().UTC()}
	dst := filepath.Join(dir, hf.AssetID+"-"+hf.Name)
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return HandbackFile{}, err
	}
	h := sha256.New()
	n, cerr := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, handbackMaxBytes+1))
	if cerr == nil && n > handbackMaxBytes {
		cerr = errors.New("file grew past the cap")
	}
	if e := out.Close(); cerr == nil {
		cerr = e
	}
	if cerr != nil {
		_ = os.Remove(dst)
		return HandbackFile{}, cerr
	}
	hf.Size, hf.SHA256 = n, hex.EncodeToString(h.Sum(nil))
	if x.Grant != nil && len(users) > 0 {
		if err := x.Grant(dst, users, "r"); err != nil {
			_ = os.Remove(dst)
			return HandbackFile{}, err
		}
	}
	m.Files = append(m.Files, hf)
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := writeFileAtomic(filepath.Join(dir, manifestFile), b, 0o600); err != nil {
		_ = os.Remove(dst)
		return HandbackFile{}, err
	}
	if x.Grant != nil && len(users) > 0 {
		_ = x.Grant(filepath.Join(dir, manifestFile), users, "r")
	}
	return hf, nil
}

// openInside opens src without following a link, if it is inside a root.
// It returns the file and the uid of the root folder.
func openInside(src string, roots []string, x *Exchange) (*os.File, int, error) {
	for _, root := range roots {
		root = filepath.Clean(root)
		if !filepath.IsAbs(root) || root == "/" {
			continue
		}
		rel, err := filepath.Rel(root, src)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(src)
		if err != nil {
			return nil, 0, ErrNotFound("that file does not exist for the service (a path only the worker can see is not delivered)")
		}
		if real != filepath.Join(realRoot, rel) {
			return nil, 0, ErrBadRequest("a link on the way to that file is not followed")
		}
		rfi, err := os.Stat(realRoot)
		if err != nil {
			continue
		}
		ru, ok := x.uid(rfi)
		if !ok {
			continue
		}
		f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, 0, ErrBadRequest("cannot open that file without following a link")
		}
		return f, ru, nil
	}
	return nil, 0, ErrBadRequest("the file must be inside this session's own folder")
}

// List re-verifies every file of the manifest.
func (x *Exchange) List(taskID string) (HandbackList, error) {
	out := HandbackList{Delivered: []Delivered{}, NotDelivered: []NotDelivered{}}
	dir, err := x.dir(taskID)
	if err != nil {
		return out, err
	}
	out.TaskID = taskID
	x.mu.Lock()
	defer x.mu.Unlock()
	m, err := x.load(dir)
	if err != nil {
		return out, nil // nothing handed back
	}
	if x.now().Sub(m.Created) > handbackTTL {
		return out, nil
	}
	for _, e := range m.Files {
		p := filepath.Join(dir, e.AssetID+"-"+e.Name)
		if reason := verifyFile(p, e); reason != "" {
			out.NotDelivered = append(out.NotDelivered, NotDelivered{AssetID: e.AssetID, Name: e.Name, Reason: reason})
			continue
		}
		out.Delivered = append(out.Delivered, Delivered{HandbackFile: e, Path: p})
	}
	return out, nil
}

func verifyFile(p string, e HandbackFile) string {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "missing or not a plain file"
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != e.Size {
		return fmt.Sprintf("size is not %d bytes as listed", e.Size)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return "sha256 does not match the manifest"
	}
	return ""
}

// Sweep removes exchanges older than the TTL.
func (x *Exchange) Sweep() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	ents, _ := os.ReadDir(x.Root)
	n := 0
	for _, e := range ents {
		if !e.IsDir() || !handbackTaskRE.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(x.Root, e.Name())
		created := time.Time{}
		if m, err := x.load(dir); err == nil {
			created = m.Created
		} else if fi, err := e.Info(); err == nil {
			created = fi.ModTime()
		}
		if x.now().Sub(created) > handbackTTL && os.RemoveAll(dir) == nil {
			n++
		}
	}
	return n
}

// names of the delivered files, sorted, for a message.
func (l HandbackList) summary() string {
	var b strings.Builder
	for _, d := range l.Delivered {
		fmt.Fprintf(&b, "\n  delivered: %s (%d bytes, sha256 %s…)", d.Path, d.Size, d.SHA256[:12])
	}
	nd := append([]NotDelivered(nil), l.NotDelivered...)
	sort.Slice(nd, func(i, j int) bool { return nd[i].AssetID < nd[j].AssetID })
	for _, d := range nd {
		fmt.Fprintf(&b, "\n  NOT delivered: %s (%s)", d.Name, d.Reason)
	}
	return b.String()
}

// ---------- service side ----------

func (s *Service) handback() *Exchange {
	s.hbOnce.Do(func() {
		x := &Exchange{Root: filepath.Join(s.Store.dir, "handback")}
		if s.OSUsers != nil {
			x.Grant = func(path string, users []string, perm string) error {
				for _, u := range users {
					if !osUserRE.MatchString(u) {
						return ErrBadRequest("bad OS user name")
					}
					if _, err := s.OSUsers.Runner.Run(context.Background(), "setfacl", "-m", "u:"+u+":"+perm, path); err != nil {
						return &APIError{statusShown, "AIAGENT_HANDBACK_ACL", "could not give " + u + " read access to the hand-back"}
					}
				}
				return nil
			}
		}
		s.hb = x
	})
	return s.hb
}

// partyUsers are the OS users of the two parties, other than the service's own.
func (s *Service) partyUsers(ctx context.Context, d Delegation) []string {
	if s.OSUsers == nil {
		return nil
	}
	snap := s.Collector.Snapshot(ctx)
	seen := map[string]bool{}
	var out []string
	for _, ss := range snap.Sessions {
		if (ss.SessionID == d.From || ss.SessionID == d.To || (d.FromPid > 1 && ss.Pid == d.FromPid) || (d.ToPid > 1 && ss.Pid == d.ToPid)) &&
			ss.Owner != "" && ss.Owner != s.ownRoom() && osUserRE.MatchString(ss.Owner) && !seen[ss.Owner] {
			seen[ss.Owner] = true
			out = append(out, ss.Owner)
		}
	}
	return out
}

func (s *Service) handleMCPHandbackAdd(c fiber.Ctx, caller *Session) error {
	var b struct {
		TaskID string `json:"taskId"`
		Path   string `json:"path"`
	}
	if err := c.Bind().Body(&b); err != nil || !delegationIDRE.MatchString(b.TaskID) || b.Path == "" {
		return s.fail(c, ErrBadRequest(`expected {"taskId", "path"}`))
	}
	d, _, ok := s.delegation(b.TaskID)
	if !ok || !d.isWorker(caller) {
		return s.fail(c, ErrNotFound("no such task handed to this session"))
	}
	if d.Status == "failed" {
		return s.fail(c, ErrConflict("that task has failed"))
	}
	roots := []string{caller.Cwd}
	if caller.home != "" {
		roots = append(roots, caller.home)
	}
	var hf HandbackFile
	err := s.mcpAudited(caller, "aiagent.mcpHandbackAdd", []string{b.TaskID, b.Path}, func() error {
		s.handback().Sweep()
		var aerr error
		hf, aerr = s.handback().Add(b.TaskID, b.Path, roots, s.partyUsers(c.Context(), d))
		return aerr
	})
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(hf))
}

func (s *Service) handleMCPHandbackList(c fiber.Ctx, caller *Session) error {
	var b struct {
		TaskID string `json:"taskId"`
	}
	if err := c.Bind().Body(&b); err != nil || !delegationIDRE.MatchString(b.TaskID) {
		return s.fail(c, ErrBadRequest(`expected {"taskId"}`))
	}
	d, _, ok := s.delegation(b.TaskID)
	if !ok || (!d.isAsker(caller) && !d.isWorker(caller)) {
		return s.fail(c, ErrNotFound("no such task of this session"))
	}
	l, err := s.handback().List(b.TaskID)
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(l))
}
