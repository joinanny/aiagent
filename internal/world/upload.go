// internal/aiagent/upload.go
//
// Attachments for messages. The browser uploads the raw file; this service
// stores it under the feature's state dir with a random name and returns the
// local path, which the message then references — exactly what dragging a
// file into a Claude Code / Codex terminal does (both CLIs read from a local
// path).
//
// Three kinds are taken: a picture, a zip archive and a text file (Markdown or
// plain text). The archive is checked to be one and then stored byte for byte.
// A text file is checked to be UTF-8 with no control character beyond tab,
// newline and carriage return, and stored under a fixed .md or .txt name. This
// service never unpacks an archive, never reads a name out of it into a path,
// never opens or executes a text file, and never serves either back to a
// browser; what happens to their contents is the agent's decision, in the
// agent's own sandbox.
package world

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxUploadBytes = 3_500_000
	maxZipBytes    = 50 << 20
	// maxTextBytes is the largest Markdown or plain-text file taken.
	maxTextBytes = 1 << 20
	// MaxUploadBody is the request body the HTTP server must allow for an
	// upload to reach SaveUpload, which applies the limit of each kind.
	MaxUploadBody = maxZipBytes + 1<<20
	uploadTTL     = 7 * 24 * time.Hour
	uploadsPerMin = 30
	// maxUploadFiles and maxUploadTotal cap the whole uploads folder, not one
	// upload: a leaked token that keeps uploading must not fill the disk. Files
	// older than uploadTTL are pruned first; a new file over either cap is
	// refused, and newer files are never deleted to make room. The 1 GiB total
	// is what protects the disk; the count is a backstop, sized for an owner who
	// sends several photos per message for a week (300 filled in a few days).
	maxUploadFiles = 3000
	maxUploadTotal = 1 << 30
	// uploadPruneEvery is how often the background prune runs without uploads.
	uploadPruneEvery = time.Hour
	// UploadHintHeader carries the web's hint for a text file: "md" for a
	// Markdown file, anything else is stored as .txt.
	UploadHintHeader = "X-Upload-Hint"
)

// uploadFolderMu serialises saves into the uploads folder (quota and write).
var uploadFolderMu sync.Mutex

var imageMagic = []struct {
	ext   string
	magic []byte
	at    int
}{
	{".png", []byte("\x89PNG\r\n\x1a\n"), 0},
	{".jpg", []byte("\xff\xd8\xff"), 0},
	{".gif", []byte("GIF8"), 0},
	{".webp", []byte("WEBP"), 8},
}

func sniffImage(b []byte) string {
	for _, m := range imageMagic {
		if len(b) >= m.at+len(m.magic) && bytes.Equal(b[m.at:m.at+len(m.magic)], m.magic) {
			if m.ext == ".webp" && !bytes.Equal(b[:4], []byte("RIFF")) {
				continue
			}
			return m.ext
		}
	}
	return ""
}

type uploadLimiter struct {
	mu    sync.Mutex
	times []time.Time
}

func (l *uploadLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.times[:0]
	for _, t := range l.times {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	l.times = kept
	if len(kept) >= uploadsPerMin {
		return false
	}
	l.times = append(l.times, now)
	return true
}

const (
	maxZipEntries  = 5000
	maxZipUnpacked = 500 << 20
	maxZipRatio    = 200
	zipRatioFloor  = 1 << 20 // below this much unpacked data the ratio is not judged
)

// isZip reports whether b is a readable archive that is safe to hand to an
// agent: at least one entry, a bounded entry count and unpacked size, no
// absurd compression ratio, and no entry that is a symlink, an absolute path
// or climbs out with "..". Nothing is extracted here; the declared sizes are
// only read from the directory.
func isZip(b []byte) bool {
	if len(b) < 4 || !bytes.Equal(b[:4], []byte("PK\x03\x04")) {
		return false
	}
	r, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(r.File) == 0 || len(r.File) > maxZipEntries {
		return false
	}
	var total uint64
	seen := make(map[string]bool, len(r.File))
	for _, f := range r.File {
		if f.Mode()&os.ModeSymlink != 0 || !safeZipName(f.Name) {
			return false
		}
		// Only a regular file or a folder may be unpacked; a pipe, a device
		// or a socket is refused whatever its name.
		if t := f.Mode() & os.ModeType; t != 0 && t != os.ModeDir {
			return false
		}
		// Compare before adding: the declared sizes are attacker-chosen and
		// a Zip64 value near 2^64 would wrap the sum past the limit.
		if f.UncompressedSize64 > maxZipUnpacked-total {
			return false
		}
		total += f.UncompressedSize64
		// Two names that clean to the same path, or differ only in case, would
		// overwrite each other on a case-folding disk.
		key := strings.ToLower(path.Clean(strings.TrimSuffix(f.Name, "/")))
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return total <= zipRatioFloor || total/uint64(len(b)) <= maxZipRatio
}

func safeZipName(n string) bool {
	if n == "" || strings.ContainsRune(n, 0) || strings.Contains(n, `\`) || strings.HasPrefix(n, "/") {
		return false
	}
	if len(n) >= 2 && n[1] == ':' {
		return false
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." || part == "." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// isText reports whether b is valid UTF-8 with no C0 control character other
// than tab, newline and carriage return. That refuses NUL, ESC and the rest of
// a binary. A script or an HTML page is plain text and passes; it is stored as
// an inert .txt or .md file (SaveUploadWithHint) and nothing ever runs it.
func isText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// uploadKind names the stored extension of an accepted upload, or says why
// the bytes are refused. The kind is decided from the content only; hint only
// chooses between the two text extensions.
func uploadKind(b []byte, hint string) (string, error) {
	if len(b) == 0 {
		return "", ErrBadRequest("ไฟล์ที่ส่งมาว่างเปล่า")
	}
	if ext := sniffImage(b); ext != "" {
		if len(b) > maxUploadBytes {
			return "", ErrBadRequest("รูปใหญ่เกิน 3.5 MB")
		}
		return ext, nil
	}
	if len(b) > maxZipBytes {
		return "", ErrBadRequest("ไฟล์ใหญ่เกิน 50 MB")
	}
	if isZip(b) {
		return ".zip", nil
	}
	if isText(b) {
		if len(b) > maxTextBytes {
			return "", ErrBadRequest("ไฟล์ข้อความใหญ่เกิน 1 MB")
		}
		if hint == "md" {
			return ".md", nil
		}
		return ".txt", nil
	}
	return "", ErrBadRequest("รับเฉพาะรูป PNG, JPEG, GIF, WebP, ไฟล์ zip และไฟล์ข้อความ .md / .txt")
}

// SaveUpload validates and stores one image, zip archive or text file; it
// returns the absolute path.
func SaveUpload(dir string, b []byte, now time.Time) (string, error) {
	return SaveUploadWithHint(dir, b, "", now)
}

// SaveUploadWithHint is SaveUpload with the web's text hint ("md" or "txt").
// The folder is kept private (0700), refused when it is a symlink, pruned of
// files older than uploadTTL, and capped at maxUploadFiles and maxUploadTotal.
func SaveUploadWithHint(dir string, b []byte, hint string, now time.Time) (string, error) {
	ext, err := uploadKind(b, hint)
	if err != nil {
		return "", err
	}
	// The quota check and the write must not interleave with another upload,
	// or two requests could both pass the cap.
	uploadFolderMu.Lock()
	defer uploadFolderMu.Unlock()
	if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("the uploads folder is a symlink; refusing to write through it")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// MkdirAll does not correct the mode of a folder that already exists.
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	pruneUploads(dir, now)
	files, total, err := uploadUsage(dir)
	if err != nil {
		return "", err
	}
	if files+1 > maxUploadFiles || total+int64(len(b)) > maxUploadTotal {
		return "", &APIError{507, "AIAGENT_UPLOAD_FULL", "ที่เก็บไฟล์แนบเต็ม ลองใหม่หลังไฟล์เก่าถูกลบ"}
	}
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return "", err
	}
	p := filepath.Join(dir, now.UTC().Format("20060102-150405")+"-"+hex.EncodeToString(rnd)+ext)
	if err := writeUploadFile(p, b); err != nil {
		return "", err
	}
	return p, nil
}

// writeUploadFile creates p exclusively with mode 0600. An existing name, or a
// symlink planted at it, is an error and is never written through.
func writeUploadFile(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		_ = os.Remove(p)
		return err
	}
	return f.Close()
}

// uploadUsage counts every entry of the folder and their total size.
func uploadUsage(dir string) (int, int64, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	for _, e := range ents {
		if fi, err := e.Info(); err == nil {
			total += fi.Size()
		}
	}
	return len(ents), total, nil
}

// pruneUploads removes the regular files older than uploadTTL. It does nothing
// when dir is a symlink, and it skips every entry that is not a regular file,
// so a symlink is never followed out of the folder. Errors are ignored: the
// next run tries again.
func pruneUploads(dir string, now time.Time) {
	if fi, err := os.Lstat(dir); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > uploadTTL {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// startUploadPrune runs pruneUploads every `every` until ctx is done, so old
// files go even when nobody uploads. It never blocks a request.
func startUploadPrune(ctx context.Context, dir string, every time.Duration, now func() time.Time) {
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pruneUploads(dir, now())
			}
		}
	}()
}

// StartUploadPrune starts the hourly prune of this service's uploads folder.
func (s *Service) StartUploadPrune(ctx context.Context) {
	if s.Store == nil {
		return
	}
	startUploadPrune(ctx, filepath.Join(s.Store.dir, "uploads"), uploadPruneEvery, time.Now)
}
