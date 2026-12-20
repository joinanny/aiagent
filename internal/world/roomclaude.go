// internal/world/roomclaude.go
//
// A room inherits the root admin's own Claude sign-in (ownaccounts.go).
//
// Root's sign-in (/root/.claude/.credentials.json) is an access token that
// lasts 8 hours and a refresh token. Only root may ever refresh it: a refresh
// can replace the refresh token, and two holders refreshing the same login
// sign each other out. So a room is handed root's access token and what
// Claude Code needs to use it, never the refresh token, and never root's MCP
// sign-ins. Claude Code reads its credentials file again whenever the file's
// mtime changes (2.1.325), so a room picks up root's next token without a
// restart: `aiagent room-env-sync` (root, every minute) hands it on, and the
// main service makes root's Claude refresh before the token runs out
// (StartRootClaudeKeeper).
//
// In the room the handed-down login takes the place of the room's own
// ~/.claude/.credentials.json; the room's own sign-in, if it has one, is kept
// aside in ~/.claude/.credentials.own.json and put back when the room turns
// "use my own AI accounts" on. ~/.claude/.aiagent-inherited marks a home that
// inherits; packaging/agent-loop.sh watches it to restart the room's main
// session on a switch. All of this is written by `aiagent room-claude-write`
// running as the room's own user, never by root.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"
)

const (
	claudeCredsName   = ".credentials.json"
	claudeOwnName     = ".credentials.own.json"
	claudeInheritMark = ".aiagent-inherited"
	maxClaudeCreds    = 1 << 20
)

// RootClaudeRelay is what a room is handed from root's credentials file:
// the access token, its expiry, scopes and plan. Never the refresh token.
func RootClaudeRelay(rootCreds []byte) ([]byte, error) {
	var in struct {
		O struct {
			AccessToken      string   `json:"accessToken"`
			ExpiresAt        int64    `json:"expiresAt"`
			Scopes           []string `json:"scopes"`
			SubscriptionType string   `json:"subscriptionType,omitempty"`
			RateLimitTier    string   `json:"rateLimitTier,omitempty"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(rootCreds, &in); err != nil || in.O.AccessToken == "" {
		return nil, errors.New("root has no Claude sign-in to hand on")
	}
	return json.Marshal(map[string]any{"claudeAiOauth": in.O})
}

// RoomInherits reports that home holds a login handed down from root (or
// waits for one).
func RoomInherits(home string) bool {
	_, err := os.Lstat(filepath.Join(home, ".claude", claudeInheritMark))
	return err == nil
}

// hasRefresh: a login with a refresh token is a sign-in of the room's own; a
// handed-down one never has it.
func hasRefresh(b []byte) bool {
	var c struct {
		O struct {
			RefreshToken string `json:"refreshToken"`
		} `json:"claudeAiOauth"`
	}
	return json.Unmarshal(b, &c) == nil && c.O.RefreshToken != ""
}

// ApplyRoomClaude makes the room's home inherit root's login (relay; nil when
// root is not signed in) or use its own again. It runs as the room's user.
func ApplyRoomClaude(home string, inherit bool, relay []byte) error {
	dir := filepath.Join(home, ".claude")
	cred, own, mark := filepath.Join(dir, claudeCredsName), filepath.Join(dir, claudeOwnName), filepath.Join(dir, claudeInheritMark)
	cur, err := os.ReadFile(cred)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := err == nil
	marked := RoomInherits(home)
	if !inherit {
		if !marked {
			return nil
		}
		if have && hasRefresh(cur) {
			// signed in itself while it inherited: that is its own now
			_ = os.Remove(own)
		} else if err := os.Remove(cred); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Stat(own); err == nil {
			if err := os.Rename(own, cred); err != nil {
				return err
			}
		}
		return os.Remove(mark)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// the room's own sign-in is kept aside, never overwritten
	if have && (!marked || hasRefresh(cur)) {
		if err := os.Rename(cred, own); err != nil {
			return err
		}
		have, cur = false, nil
	}
	if !marked {
		if err := writeEnvFile(mark, []byte("root\n")); err != nil {
			return err
		}
	}
	if relay == nil {
		if err := os.Remove(cred); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	next, err := mergeRelay(cur, relay)
	if err != nil {
		return err
	}
	if have && bytes.Equal(cur, next) {
		return nil // an unchanged mtime: Claude Code keeps what it has
	}
	return writeEnvFile(cred, next)
}

// mergeRelay puts root's login into the handed-down file, keeping what the
// room's Claude added beside it (its own MCP sign-ins).
func mergeRelay(cur, relay []byte) ([]byte, error) {
	m := map[string]json.RawMessage{}
	if len(cur) > 0 {
		_ = json.Unmarshal(cur, &m)
	}
	var r map[string]json.RawMessage
	if err := json.Unmarshal(relay, &r); err != nil || r["claudeAiOauth"] == nil {
		return nil, errors.New("not a handed-down Claude login")
	}
	m["claudeAiOauth"] = r["claudeAiOauth"]
	return json.Marshal(m)
}

// RoomClaudeDeliver applies one room's plan; the real one runs
// `aiagent room-claude-write` as the room's user (cmd/aiagent/roomenv.go).
type RoomClaudeDeliver func(room string, inherit bool, relay []byte) error

// roomInheritsClaude: the room's switch is off and Business Mode does not
// give rooms their own Claude.
func (s *Service) roomInheritsClaude(room string, own []string) bool {
	return !slices.Contains(own, room) && !s.loadRoomPolicy().Business.Allows("claude")
}

// SyncRoomClaude hands root's login (read from rootCreds) to every room that
// inherits it and gives the others their own back. One error per room that
// failed; a failed room does not stop the others.
func (s *Service) SyncRoomClaude(rootCreds string, deliver RoomClaudeDeliver) []error {
	var relay []byte
	if b, err := readSmall(rootCreds); err == nil {
		relay, _ = RootClaudeRelay(b)
	}
	own := s.ownAccountRooms()
	rooms := s.roomNames()
	sort.Strings(rooms)
	var errs []error
	for _, r := range rooms {
		inherit := s.roomInheritsClaude(r, own)
		var give []byte
		if inherit {
			give = relay
		}
		if err := deliver(r, inherit, give); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r, err))
		}
	}
	return errs
}

func readSmall(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxClaudeCreds {
		return nil, errors.New("too large")
	}
	return os.ReadFile(path)
}

// rootClaudeSession is the tmux session root's Claude refreshes in.
const rootClaudeSession = "aiagent-root-claude-refresh"

// rootClaudeExpiry is when root's access token runs out. Only the time is
// read.
func rootClaudeExpiry(path string) (time.Time, bool) {
	b, err := readSmall(path)
	if err != nil {
		return time.Time{}, false
	}
	var c struct {
		O struct {
			ExpiresAt int64 `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(b, &c) != nil || c.O.ExpiresAt == 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(c.O.ExpiresAt), true
}

// keepRootClaude makes root's Claude refresh its login when the token has
// less than 4.5 minutes left (Claude Code refreshes only in the last five)
// and some room inherits it: one short `claude -p` that keeps no session, in
// tmux, outside this service's read-only view of root's home. It reports
// whether it did. The rooms get the next token from the next sync.
func (s *Service) keepRootClaude(ctx context.Context, now time.Time) bool {
	if s.OSUsers == nil || s.Collector == nil {
		return false
	}
	own := s.ownAccountRooms()
	inherits := false
	for _, r := range s.roomNames() {
		inherits = inherits || s.roomInheritsClaude(r, own)
	}
	at, ok := rootClaudeExpiry(filepath.Join(s.Collector.serviceHome(), ".claude", claudeCredsName))
	if !inherits || !ok || at.Sub(now) > 270*time.Second {
		return false
	}
	ownAccountsMu.Lock()
	if !s.rootClaudeAt.IsZero() && now.Sub(s.rootClaudeAt) < 3*time.Minute {
		ownAccountsMu.Unlock()
		return false
	}
	s.rootClaudeAt = now
	ownAccountsMu.Unlock()
	c := s.Collector
	argv := []string{"new-session", "-d", "-s", rootClaudeSession, "-c", c.serviceHome()}
	argv = append(argv, c.subagentTmuxArgs()...)
	argv = append(argv, c.ClaudeBin(), "-p", "--no-session-persistence", "--model", DefaultClaudeSmallModel, "Reply with OK.")
	_, _ = c.tmux(ctx, "kill-session", "-t", "="+rootClaudeSession)
	if out, err := c.tmux(ctx, argv...); err != nil {
		log.Printf("root claude refresh: %v %s", err, truncateRunes(Redact(out), 200))
	}
	return true
}

// StartRootClaudeKeeper checks root's Claude every minute (keepRootClaude).
func (s *Service) StartRootClaudeKeeper(ctx context.Context) {
	if s.OSUsers == nil {
		return
	}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s.keepRootClaude(ctx, now)
			}
		}
	}()
}
