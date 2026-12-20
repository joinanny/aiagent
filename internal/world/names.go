// internal/world/names.go
//
// Operator-chosen names for sessions.
//
// A session's name comes from the agent CLI — Claude Code derives one from the
// first prompt, so you end up with "audit exampleapp repo" on something that
// has long since moved on.
//
// Renaming from the web asks the CLI to rename itself first, by typing
// /rename into the session (Collector.RenameInCLI). That is the only outcome
// where the two agree, and when it works no alias is stored at all.
//
// What is here is the fallback, for a session the web cannot type into: a
// local alias that changes what this service calls the session and nothing
// else. It records the CLI name it was chosen over and steps aside the moment
// that changes, because a later `/rename` in the CLI is a newer statement of
// what the session is called, and having the web silently ignore it is worse
// than losing an alias nobody is attached to. Clearing the alias by hand also
// works, and shows the CLI name again.
//
// An alias set on a Claude Code session that will take /rename later — one
// that has finished and can be resumed, or one busy right now — is marked
// Pending, and names_deferred.go types it in once the session is back, idle,
// and in a pane this service may type into.
package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	namesFile    = "names.json"
	maxNameRunes = 60
)

var namesMu sync.Mutex

// nameAlias is what the operator typed, plus the CLI name it replaced.
type nameAlias struct {
	Alias string `json:"alias"`
	// Over is the CLI's own name when the alias was set. Empty means the
	// entry predates this field, and such an alias keeps overriding — there
	// is nothing to compare against, and dropping it would throw away a name
	// the operator chose on no evidence at all.
	Over string `json:"over,omitempty"`
	// Pending: the CLI has not been told yet. The alias was set while nothing
	// could type /rename into the session, and it is typed in once the session
	// can safely take it (names_deferred.go). Cleared when that is done.
	Pending bool `json:"pending,omitempty"`
	// Settled: the CLI rename is decided — typed in, given up for a newer
	// CLI name, or set web-only on purpose. An entry with neither Pending nor
	// Settled predates 1.15.0 and may still be typed in once (legacyRename).
	Settled bool `json:"settled,omitempty"`
	// Job is the background job's short id when the alias names one. A job
	// keeps that id when its conversation moves to a new session id
	// (jobsession.go), so the alias is found by it after every move.
	Job string `json:"job,omitempty"`
}

// nameAliases maps sessionId → alias.
type nameAliases map[string]nameAlias

// jobOf is the job a background session belongs to, "" for any other session.
func jobOf(ss *Session) string {
	if ss == nil || ss.Kind != "bg" {
		return ""
	}
	if j := strings.ToLower(ss.jobShort()); shortIDPattern.MatchString(j) {
		return j
	}
	return ""
}

// ofJob: the entry under key names the job — by its Job field, or, for an
// entry written before that field, by a key that is the job's first session
// id (whose first eight characters are the job id).
func (a nameAlias) ofJob(key, job string) bool {
	if job == "" {
		return false
	}
	if a.Job != "" {
		return a.Job == job
	}
	return strings.HasPrefix(strings.ToLower(key), job+"-")
}

// lookup finds the alias for a session: under its own id, or else under the
// job it belongs to, whichever session id the job wrote when it was named.
// It returns the entry's key, for writing it back.
func (n nameAliases) lookup(ss *Session) (string, nameAlias, bool) {
	if a, ok := n[ss.SessionID]; ok && a.Alias != "" {
		return ss.SessionID, a, true
	}
	job := jobOf(ss)
	if job == "" {
		return "", nameAlias{}, false
	}
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if a := n[k]; a.Alias != "" && a.ofJob(k, job) {
			return k, a, true
		}
	}
	return "", nameAlias{}, false
}

// UnmarshalJSON reads both shapes: the current object, and the bare string
// this file used to hold.
func (n *nameAliases) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := nameAliases{}
	for k, v := range raw {
		var obj nameAlias
		if err := json.Unmarshal(v, &obj); err == nil && obj.Alias != "" {
			out[k] = obj
			continue
		}
		var str string
		if err := json.Unmarshal(v, &str); err == nil && str != "" {
			out[k] = nameAlias{Alias: str}
		}
	}
	*n = out
	return nil
}

func (s *Service) namesPath() string { return filepath.Join(s.Store.dir, namesFile) }

func (s *Service) loadNames() nameAliases {
	out := nameAliases{}
	b, err := os.ReadFile(s.namesPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

// cleanSessionName makes a name safe to put in a heading and to type after
// "/rename " — one line, no control characters, so it cannot carry a second
// command.
func cleanSessionName(name string) (string, error) {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r < 0x20 {
			return ' '
		}
		return r
	}, name))
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", ErrBadRequest("ชื่อยาวเกินไป")
	}
	if !utf8.ValidString(name) {
		return "", ErrBadRequest("ชื่อต้องเป็น UTF-8 ที่ถูกต้อง")
	}
	return name, nil
}

// SetSessionName records (or, with an empty name, clears) an alias. `over` is
// the CLI's own name for that session right now; it is what lets a later CLI
// rename take the name back. It returns the name now in effect.
//
// The id is not validated against live sessions on purpose: an alias set on a
// session that later comes back should still apply, and a stale entry costs a
// few bytes and shows up nowhere.
func (s *Service) SetSessionName(sessionID, name, over string) (string, error) {
	return s.setSessionName(sessionID, name, over, false, "")
}

// setSessionName is SetSessionName, and with pending the alias also waits to
// be typed into the CLI (names_deferred.go). job is the background job the
// session belongs to (jobOf), "" for none: the alias is then kept for the
// job, and any older entry for the same job, under an earlier session id, is
// replaced, so one job has one name.
func (s *Service) setSessionName(sessionID, name, over string, pending bool, job string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", ErrBadRequest("ต้องใส่รหัส session")
	}
	name, err := cleanSessionName(name)
	if err != nil {
		return "", err
	}

	namesMu.Lock()
	defer namesMu.Unlock()
	names := s.loadNames()
	delete(names, sessionID)
	for k, a := range names {
		if a.ofJob(k, job) {
			delete(names, k)
		}
	}
	if name != "" {
		names[sessionID] = nameAlias{Alias: name, Over: over, Pending: pending, Settled: !pending, Job: job}
	}
	if err := s.saveNames(names); err != nil {
		return "", err
	}
	s.Collector.invalidate()
	return name, nil
}

// saveNames writes names.json whole. The caller holds namesMu.
func (s *Service) saveNames(names nameAliases) error {
	if err := os.MkdirAll(s.Store.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.namesPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.namesPath())
}

// cliName is the CLI's own name for a session, ignoring any alias.
func (s *Service) cliName(sessions []Session, id string) string {
	for i := range sessions {
		if sessions[i].SessionID == id {
			return sessions[i].DisplayName
		}
	}
	return ""
}

// applyNames overwrites DisplayName where the operator has chosen one, and
// records the CLI's own name so the UI can offer to put it back.
//
// An alias whose Over no longer matches the CLI name is skipped: the session
// has been renamed in the CLI since, and that is the more recent intent.
func (s *Service) applyNames(sessions []Session) []Session {
	names := s.loadNames()
	if len(names) == 0 {
		return sessions
	}
	for i := range sessions {
		_, a, ok := names.lookup(&sessions[i])
		if !ok {
			continue
		}
		if a.Over != "" && a.Over != sessions[i].DisplayName {
			continue // renamed in the CLI since; the CLI name wins
		}
		sessions[i].OriginalName = sessions[i].DisplayName
		sessions[i].DisplayName = a.Alias
	}
	return sessions
}
