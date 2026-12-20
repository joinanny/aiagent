package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// postUpload sends one raw body to the upload endpoint. hint "" sends no hint
// header at all. It returns the status and, on success, the stored path.
func postUpload(t *testing.T, e *env, tok, hint string, body []byte) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/aiagent/api/uploads", bytes.NewReader(body))
	req.Header.Set(TokenHeader, tok)
	req.Header.Set("Content-Type", "application/octet-stream")
	if hint != "" {
		req.Header.Set(UploadHintHeader, hint)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatalf("upload request: %v", err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StatusCode != 200 {
		return resp.StatusCode, ""
	}
	return resp.StatusCode, m["details"].(map[string]any)["path"].(string)
}

// A Markdown or plain-text file is attached like a zip: stored whole under a
// random name with the extension the web hint names, readable by the owner
// only, and never served back.
func TestUploadAcceptsTextByHint(t *testing.T) {
	tests := []struct {
		hint    string
		wantExt string
	}{
		{"md", ".md"},
		{"txt", ".txt"},
		{"", ".txt"},
		{"MD", ".txt"},
		{"../../etc/passwd", ".txt"},
		{"md.sh", ".txt"},
	}
	body := []byte("# Hello\n\nแมวกินนม\r\n\tindented line\n")
	for _, tt := range tests {
		t.Run(tt.hint, func(t *testing.T) {
			e := newEnv(t)
			tok, _ := e.store.Enable("test")
			code, p := postUpload(t, e, tok, tt.hint, body)
			if code != 200 {
				t.Fatalf("text upload refused: %d", code)
			}
			if filepath.Ext(p) != tt.wantExt || !strings.HasPrefix(p, filepath.Join(e.store.dir, "uploads")) {
				t.Fatalf("stored %q, want extension %s inside uploads", p, tt.wantExt)
			}
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("stored text mode %v (%v), want 0600", fi, err)
			}
			stored, err := os.ReadFile(p)
			if err != nil || !bytes.Equal(stored, body) {
				t.Fatalf("the text must be stored byte for byte: %v", err)
			}
			get := httptest.NewRequest("GET", "/aiagent/api/uploads/"+filepath.Base(p), nil)
			get.Header.Set(TokenHeader, tok)
			if resp, _ := e.app.Test(get); resp.StatusCode != 404 {
				t.Fatalf("a stored text file must not be served back: %d", resp.StatusCode)
			}
		})
	}
}

// Only valid UTF-8 text without NUL or other C0 control characters (except
// tab, LF and CR) is taken. ESC, BEL, NUL, broken UTF-8, a binary and a zip
// header that is not an archive are all refused, and nothing is written.
func TestSaveUploadRefusesNonText(t *testing.T) {
	bad := map[string][]byte{
		"invalid utf-8":      []byte("ok \xff\xfe broken"),
		"nul byte":           []byte("a\x00b"),
		"escape sequence":    []byte("\x1b[31mred\x1b[0m"),
		"bell":               []byte("ding\x07"),
		"vertical tab":       []byte("a\x0bb"),
		"elf binary":         []byte("\x7fELF\x02\x01\x01\x00\x00\x00"),
		"zip magic only":     []byte("PK\x03\x04garbage garbage"),
		"only control bytes": []byte("\x01\x02\x03"),
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "uploads")
			p, err := SaveUploadWithHint(dir, body, "md", time.Now())
			if err == nil {
				t.Fatalf("accepted as %q", p)
			}
			if ents, _ := os.ReadDir(dir); len(ents) != 0 {
				t.Fatalf("a refused upload left %d file(s)", len(ents))
			}
		})
	}
}

// The text limit is 1 MB exactly: the size itself is allowed, one byte more is
// refused.
func TestSaveUploadTextSizeLimit(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	ok := bytes.Repeat([]byte("a"), maxTextBytes)
	if p, err := SaveUploadWithHint(t.TempDir(), ok, "txt", now); err != nil || filepath.Ext(p) != ".txt" {
		t.Fatalf("a text of exactly the limit must be taken: %q %v", p, err)
	}
	over := bytes.Repeat([]byte("a"), maxTextBytes+1)
	if p, err := SaveUploadWithHint(t.TempDir(), over, "txt", now); err == nil {
		t.Fatalf("a text over 1 MB was accepted as %q", p)
	}
	if maxTextBytes != 1<<20 {
		t.Fatalf("maxTextBytes = %d, want 1 MB", maxTextBytes)
	}
}

// A shell script saved as text is inert: stored with the text extension, no
// execute bit, and never served by the GET route.
func TestTextShellScriptIsStoredInert(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	script := []byte("#!/bin/sh\nrm -rf $HOME\n")
	code, p := postUpload(t, e, tok, "", script)
	if code != 200 {
		t.Fatalf("the script as text is a valid UTF-8 file and was refused: %d", code)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm()&0o111 != 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("a text upload must be 0600 with no exec bit: %v %v", fi, err)
	}
	if filepath.Ext(p) != ".txt" {
		t.Fatalf("a script must get the text extension, got %q", p)
	}
	get := httptest.NewRequest("GET", "/aiagent/api/uploads/"+filepath.Base(p), nil)
	get.Header.Set(TokenHeader, tok)
	if resp, _ := e.app.Test(get); resp.StatusCode != 404 {
		t.Fatalf("a stored script must not be served: %d", resp.StatusCode)
	}
}

// An unknown binary is refused whatever its bytes look like to a sniffer.
func TestSaveUploadRefusesUnknownBinary(t *testing.T) {
	bin := append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte{0x00, 0xfe}, 64)...)
	if p, err := SaveUploadWithHint(t.TempDir(), bin, "md", time.Now()); err == nil {
		t.Fatalf("an unknown binary was accepted as %q", p)
	}
}

// The uploads folder is private even when it already exists with a looser
// mode: the next upload corrects it to 0700.
func TestUploadsDirIsCorrectedTo0700(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveUploadWithHint(dir, []byte("hello"), "txt", time.Now()); err != nil {
		t.Fatalf("upload: %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("uploads dir mode %v (%v), want 0700", fi.Mode().Perm(), err)
	}
}

// When the uploads path is itself a symlink the upload is refused and the
// link target stays untouched.
func TestUploadsPathSymlinkIsRefused(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "uploads")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if p, err := SaveUploadWithHint(link, []byte("hello"), "txt", time.Now()); err == nil {
		t.Fatalf("an upload through a symlinked folder was accepted as %q", p)
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Fatalf("the symlink target received %d file(s)", len(ents))
	}
}

// A file is created exclusively: an existing name is never overwritten, and a
// symlink planted at the name is never followed.
func TestWriteUploadFileNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeUploadFile(existing, []byte("new")); err == nil {
		t.Fatal("an existing upload name was overwritten")
	}
	if b, _ := os.ReadFile(existing); string(b) != "keep" {
		t.Fatalf("the existing file changed to %q", b)
	}

	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(dir, "b.txt")
	if err := os.Symlink(victim, planted); err != nil {
		t.Fatal(err)
	}
	if err := writeUploadFile(planted, []byte("new")); err == nil {
		t.Fatal("a symlink planted at the upload name was followed")
	}
	if b, _ := os.ReadFile(victim); string(b) != "victim" {
		t.Fatalf("the symlink target changed to %q", b)
	}
}

// fillUploads makes n files of the given size and modification time.
func fillUploads(t *testing.T, dir string, n int, size int64, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		f, err := os.CreateTemp(dir, "f*.txt")
		if err != nil {
			t.Fatal(err)
		}
		p := f.Name()
		if size > 0 {
			if err := f.Truncate(size); err != nil {
				t.Fatal(err)
			}
		}
		f.Close()
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func isUploadFull(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 507 && ae.Code == "AIAGENT_UPLOAD_FULL"
}

// 300 recent attachments (an owner who sends 9 photos at a time for a few
// days) are well under the byte cap and must not stop the next upload: the
// count cap is a backstop, the 1 GiB total is what protects the disk.
func TestThreeHundredRecentUploadsDoNotFillTheFolder(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, 300, 1, now.Add(-time.Hour))
	if _, err := SaveUploadWithHint(dir, []byte("hello"), "txt", now); err != nil {
		t.Fatalf("the 301st recent attachment was refused: %v", err)
	}
}

// The folder holds at most maxUploadFiles files: a new file over that is
// refused, and the newer files are never deleted to make room.
func TestUploadQuotaByFileCountRefusesAndKeepsNewer(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, maxUploadFiles, 1, now.Add(-time.Hour))
	_, err := SaveUploadWithHint(dir, []byte("hello"), "txt", now)
	if !isUploadFull(err) {
		t.Fatalf("a 301st file was not refused with AIAGENT_UPLOAD_FULL: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != maxUploadFiles {
		t.Fatalf("the folder now holds %d files, want %d untouched", len(ents), maxUploadFiles)
	}
}

// The folder holds at most 1 GiB in total: a new file that would pass that is
// refused, and the newer data is kept.
func TestUploadQuotaByBytesRefuses(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, 1, maxUploadTotal, now.Add(-time.Hour))
	if _, err := SaveUploadWithHint(dir, []byte("hello"), "txt", now); !isUploadFull(err) {
		t.Fatalf("an upload over 1 GiB was not refused: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("the newer data was deleted: %d file(s) left", len(ents))
	}
}

// Files older than 7 days are pruned before the quota is judged, so a full
// folder of old files makes room by itself.
func TestUploadQuotaPrunesOldFilesToMakeRoom(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, maxUploadFiles, 1, now.Add(-8*24*time.Hour))
	if _, err := SaveUploadWithHint(dir, []byte("hello"), "txt", now); err != nil {
		t.Fatalf("old files should have been pruned to make room: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("old files left behind: %d entries", len(ents))
	}

	dir2 := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir2, 1, maxUploadTotal, now.Add(-8*24*time.Hour))
	if _, err := SaveUploadWithHint(dir2, []byte("hello"), "txt", now); err != nil {
		t.Fatalf("an old 1 GiB file should have been pruned to make room: %v", err)
	}
}

// The background prune removes old files, leaves new ones alone, and never
// follows a symlink out of the folder.
func TestPruneUploadsRemovesOnlyOldRegularFiles(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, 2, 1, now.Add(-8*24*time.Hour))
	fillUploads(t, dir, 1, 1, now)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(outside, now.Add(-8*24*time.Hour), now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	pruneUploads(dir, now)
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Fatalf("after prune %d entries, want the new file and the symlink", len(ents))
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("a symlink target outside the folder was removed: %v", err)
	}
}

// The hourly ticker runs the same prune without any upload arriving.
func TestUploadPruneTickerRunsWithoutUploads(t *testing.T) {
	now := time.Now()
	dir := filepath.Join(t.TempDir(), "uploads")
	fillUploads(t, dir, 1, 1, now.Add(-8*24*time.Hour))
	fillUploads(t, dir, 1, 1, now)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startUploadPrune(ctx, dir, 5*time.Millisecond, func() time.Time { return now })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ents, _ := os.ReadDir(dir); len(ents) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the ticker did not prune the old file")
}
