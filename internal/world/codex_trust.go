// internal/world/codex_trust.go
//
// Codex CLI asks whether to trust a folder the first time it runs there, and
// a session spawned from the web sitting on that question looks to the owner
// like a session that never started. Codex records the answer in the service
// user's ~/.codex/config.toml as
//
//	[projects."<folder>"]
//	trust_level = "trusted"
//
// so before a codex session is spawned in a folder under a trusted root (the
// same roots and the same rule as Claude Code, trust.go) that section is added.
//
// config.toml is the owner's file, so it is only ever appended to, and only
// when that is certainly safe: a folder the file already names in any form
// (an explicit "untrusted" included) is left as it is, and so is a file with
// an inline `projects = { … }` table, which a [projects."…"] section after it
// would make invalid TOML and stop codex from starting at all.
package world

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var inlineProjectsRE = regexp.MustCompile(`(?m)^\s*projects\s*=`)

// tomlQuote returns s as a TOML basic string.
func tomlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// EnsureCodexTrusted marks dir trusted for Codex in home/.codex/config.toml
// when it is under one of roots. It returns the paths it added (empty when
// nothing needed or could safely be added), or ErrNotUnderRoot.
func EnsureCodexTrusted(home, dir string, roots []string) ([]string, error) {
	return ensureCodexTrusted(home, dir, roots, writeFileAtomic)
}

func ensureCodexTrusted(home, dir string, roots []string, write func(string, []byte, os.FileMode) error) ([]string, error) {
	forms, ok := trustForms(dir, roots)
	if !ok {
		return nil, ErrNotUnderRoot
	}
	path := filepath.Join(home, ".codex", "config.toml")
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for attempt := 0; attempt < 2; attempt++ {
		orig, err := os.ReadFile(path)
		mode := os.FileMode(0o600)
		switch {
		case err == nil:
			if fi, err := os.Stat(path); err == nil {
				mode = fi.Mode().Perm()
			}
		case errors.Is(err, os.ErrNotExist):
			orig = nil
		default:
			return nil, err
		}
		if inlineProjectsRE.Match(orig) {
			return nil, nil
		}
		// named already in any form, in a basic or a literal string: that
		// answer stands, for the symlinked form as well
		for _, f := range forms {
			if bytes.Contains(orig, []byte(tomlQuote(f))) || bytes.Contains(orig, []byte("'"+f+"'")) {
				return nil, nil
			}
		}
		add := forms
		out := append([]byte(nil), orig...)
		if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		for _, f := range add {
			if len(out) > 0 {
				out = append(out, '\n')
			}
			out = append(out, "[projects."+tomlQuote(f)+"]\ntrust_level = \"trusted\"\n"...)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		// codex may have saved the file while we worked: start again, once
		now, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if !bytes.Equal(now, orig) {
			continue
		}
		if err := write(path, out, mode); err != nil {
			return nil, err
		}
		return add, nil
	}
	return nil, fmt.Errorf("%s kept changing while it was being edited; try again", path)
}

// trustCodexFolder is trustFolder for Codex: under a configured root only,
// and every attempt is recorded through OnTrust like Claude's.
func (c *Collector) trustCodexFolder(dir string) {
	if c.TrustedRoots == nil || dir == "" {
		return
	}
	roots := c.TrustedRoots()
	if len(roots) == 0 {
		return
	}
	got, err := ensureCodexTrusted(c.serviceHome(), dir, roots, c.writeOutsideSandbox)
	if err != nil && !errors.Is(err, ErrNotUnderRoot) {
		err = fmt.Errorf("บันทึกการเชื่อถือโฟลเดอร์ของ Codex ไม่ได้: %w", err)
	}
	if errors.Is(err, ErrNotUnderRoot) {
		return
	}
	if c.OnTrust != nil && (err != nil || len(got) > 0) {
		c.OnTrust(dir, got, err)
	}
}

// writeOutsideSandbox writes a file of the user's agent config (~/.codex). The
// service's unit sees those folders read-only (packaging/aiagent@.service),
// so when it cannot write the file itself it stages the new content in its
// own state dir and has the user's tmux server, which runs outside that
// sandbox, copy it next to the file and rename it over, as logout does.
func (c *Collector) writeOutsideSandbox(path string, data []byte, mode os.FileMode) error {
	err := writeFileAtomic(path, data, mode)
	if err == nil || !(errors.Is(err, os.ErrPermission) || isReadOnlyFS(err)) || c.Runner == nil || c.TmuxPath == "" {
		return err
	}
	dir := filepath.Join(c.stateDir(), "staged")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "file-*")
	if err != nil {
		return err
	}
	staged := f.Name()
	defer os.Remove(staged)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	tmp := path + ".aiagent-tmp"
	cmd := fmt.Sprintf("umask 077; cp -- %s %s && chmod %o %s && mv -f -- %s %s || { rm -f -- %s; exit 1; }",
		shellQuote(staged), shellQuote(tmp), mode.Perm(), shellQuote(tmp), shellQuote(tmp), shellQuote(path), shellQuote(tmp))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, rerr := c.Runner.Run(ctx, c.TmuxPath, "run-shell", cmd); rerr != nil {
		why := truncateRunes(Redact(strings.TrimSpace(string(out))), 200)
		return fmt.Errorf("%v; through tmux: %v %s", err, rerr, why)
	}
	return nil
}
