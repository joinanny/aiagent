// internal/world/command_ledger.go
//
// The command ledger: one JSON line per command a person sent to a session,
// with the channel it came from (the web page, the phone app on iOS or
// Android, or anything else with a token). Counters only: never the text of
// a message, a prompt or a path, and it never leaves the machine. The
// Dashboard reads it (dashboard.go).
//
// A prompt typed into the CLI in its own terminal is not here. The
// transcript records it exactly like one aiagent typed into the same pane,
// so it cannot be told apart without guessing, and the Dashboard shows the
// terminal as Unknown.
package world

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	commandLedgerFile  = "command-ledger.jsonl"
	commandLedgerSince = "command-ledger.since"

	// ClientHeader names the client a request came from: "web" from the web
	// page, "ios/<version>" or "android/<version>" from the app. It only
	// labels a count; the token decides what a request may do.
	ClientHeader = "X-Aiagent-Client"
	// forwardedHeader marks a request the main service sent on to a room's
	// instance (osusers.go). The main service counted that command already.
	forwardedHeader = "X-Aiagent-Forwarded"

	chWeb     = "web"
	chIOS     = "ios"
	chAndroid = "android"
	chApp     = "app" // the app, from a release older than ClientHeader
	chAPI     = "api" // a token used by a script or another client
)

// commandChannels is every channel a command is counted under.
var commandChannels = []string{chWeb, chIOS, chAndroid, chApp, chAPI}

// commandRecord is one ledger line.
type commandRecord struct {
	T   string `json:"t"`
	SID string `json:"sid"`
	Ch  string `json:"ch"`
	// Room is the OS-user room the command was sent on to ("" = this
	// service's own session).
	Room string `json:"room,omitempty"`
}

func commandLedgerPath(stateDir string) string {
	return filepath.Join(stateDir, commandLedgerFile)
}

// commandLedger appends behind the send path, so a send never waits for the
// disk. A nil *commandLedger records nothing.
type commandLedger struct {
	path  string
	since time.Time
	mu    sync.Mutex
	wg    sync.WaitGroup
}

// newCommandLedger opens the ledger and the date counting began, which is
// written the first time and kept.
func newCommandLedger(stateDir string, now time.Time) *commandLedger {
	l := &commandLedger{path: commandLedgerPath(stateDir)}
	sincePath := filepath.Join(stateDir, commandLedgerSince)
	if b, err := os.ReadFile(sincePath); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil {
			l.since = t
			return l
		}
	}
	l.since = now.UTC().Truncate(time.Second)
	if err := writeAtomicFile(sincePath, []byte(l.since.Format(time.RFC3339)+"\n")); err != nil {
		log.Printf("command ledger: %v", err)
	}
	return l
}

// add records one command in the background.
func (l *commandLedger) add(r commandRecord) {
	if l == nil || r.SID == "" {
		return
	}
	// the id may point into fiber's request buffer
	r.SID, r.Room = strings.Clone(r.SID), strings.Clone(r.Room)
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.mu.Lock()
		defer l.mu.Unlock()
		if err := appendCommandRecord(l.path, r); err != nil {
			log.Printf("command ledger: %v", err)
		}
	}()
}

// wait blocks until every pending write is done. Tests use it.
func (l *commandLedger) wait() {
	if l != nil {
		l.wg.Wait()
	}
}

// read returns every line that parses.
func (l *commandLedger) read() []commandRecord {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return readCommandLedger(l.path)
}

// prune drops lines older than usageLedgerDays.
func (l *commandLedger) prune(now time.Time) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := os.Stat(l.path); os.IsNotExist(err) {
		return nil
	}
	cutoff := now.Add(-usageLedgerDays * 24 * time.Hour)
	var keep []commandRecord
	for _, r := range readCommandLedger(l.path) {
		if at, err := time.Parse(time.RFC3339, r.T); err == nil && !at.Before(cutoff) {
			keep = append(keep, r)
		}
	}
	return rewriteCommandLedger(l.path, keep)
}

// commands is the service's ledger, opened on first use; nil without a store.
func (s *Service) commands() *commandLedger {
	s.cmdsOnce.Do(func() {
		if s.Store != nil {
			s.cmds = newCommandLedger(s.Store.dir, usageNow())
		}
	})
	return s.cmds
}

// sendChannel names the channel of a request that sends a command. A paired
// phone is the app whatever its header says (its platform comes from the
// header); a browser a phone signed in is the web; any other token is the
// web only when the page says so, else "api".
func (s *Service) sendChannel(c fiber.Ctx) string {
	who := identity(c)
	client := strings.ToLower(c.Get(ClientHeader))
	if who.DeviceID != "" {
		if s.signedInBrowser(who.DeviceID) {
			return chWeb
		}
		switch {
		case strings.HasPrefix(client, "ios"):
			return chIOS
		case strings.HasPrefix(client, "android"):
			return chAndroid
		}
		return chApp
	}
	if client == chWeb {
		return chWeb
	}
	return chAPI
}

// signedInBrowser reports whether a device token is a browser a phone signed
// in (loginqr.go), not a phone.
func (s *Service) signedInBrowser(id string) bool {
	st, err := s.Store.Load()
	if err != nil {
		return false
	}
	for _, d := range st.Devices {
		if d.ID == id {
			return d.ParentID != ""
		}
	}
	return false
}

// countCommand records one command a person sent to session sid from this
// request. A request the main service forwarded here was counted there.
func (s *Service) countCommand(c fiber.Ctx, sid string) {
	who := identity(c)
	if c.Get(forwardedHeader) != "" && who.Role == RoleAdmin && who.DeviceID == "" {
		return
	}
	s.commands().add(commandRecord{T: usageNow().UTC().Format(time.RFC3339), SID: sid, Ch: s.sendChannel(c)})
}

// countForwarded records a command the main service sent on to a room, once
// the room answered 200. sid is the session's id from the path or the answer.
func (s *Service) countForwarded(c fiber.Ctx, room, sid string) {
	if sid == "" {
		return
	}
	s.commands().add(commandRecord{T: usageNow().UTC().Format(time.RFC3339), SID: sid, Ch: s.sendChannel(c), Room: room})
}

// appendCommandRecord appends one line to the 0600 ledger.
func appendCommandRecord(path string, r commandRecord) error {
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode command record: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("command ledger dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open command ledger: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write command ledger: %w", err)
	}
	return f.Close()
}

// readCommandLedger returns every line that parses; a corrupt line is skipped.
func readCommandLedger(path string) []commandRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var recs []commandRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var r commandRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			recs = append(recs, r)
		}
	}
	return recs
}

// rewriteCommandLedger replaces the file atomically (writeAtomicFile).
func rewriteCommandLedger(path string, recs []commandRecord) error {
	var b []byte
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			return fmt.Errorf("encode command record: %w", err)
		}
		b = append(append(b, line...), '\n')
	}
	return writeAtomicFile(path, b)
}

var sendMessagePathRE = regexp.MustCompile(`^/sessions/([A-Za-z0-9-]+)/message$`)

// commandSidRE is what a counted command may name: a session id, or a job's
// run id when no session is known for it.
var commandSidRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// commandSent counts one command a person sent to sid from this request and
// names it in the answer as commandSid, so a main service that forwarded the
// request here counts it there (forwardedSend). out may be nil.
func (s *Service) commandSent(c fiber.Ctx, out fiber.Map, sid string) {
	if sid == "" {
		return
	}
	s.countCommand(c, sid)
	if out != nil {
		out["commandSid"] = sid
	}
}

// forwardedSend is the session a forwarded request sent a command to: the
// room's answer names it as commandSid. A room older than commandSid is read
// from the path, or, for POST /messages, from sessionId. A replayed answer
// was counted the first time. "" for anything that sent no command.
func forwardedSend(path string, answer []byte) string {
	var env struct {
		Details struct {
			SessionID  string `json:"sessionId"`
			CommandSID string `json:"commandSid"`
			Replayed   bool   `json:"replayed"`
		} `json:"details"`
	}
	parsed := json.Unmarshal(answer, &env) == nil
	if parsed && env.Details.Replayed {
		return ""
	}
	if parsed && env.Details.CommandSID != "" {
		if !commandSidRE.MatchString(env.Details.CommandSID) {
			return ""
		}
		return env.Details.CommandSID
	}
	if m := sendMessagePathRE.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	if path != "/messages" || !parsed || env.Details.SessionID == "" || !sessionIDRE.MatchString(env.Details.SessionID) {
		return ""
	}
	return env.Details.SessionID
}
