package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const rootCredsJSON = `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-root-access","refreshToken":"sk-ant-ort01-root-refresh","expiresAt":1765230000000,"refreshTokenExpiresAt":1767790000000,"scopes":["user:inference","user:profile"],"subscriptionType":"max","rateLimitTier":"default_claude_max_20x","accountUuid":"a-1","organizationUuid":"o-1"},"mcpOAuth":{"plugin:x|1":{"accessToken":"root-mcp"}}}`

const roomOwnCreds = `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-anna-own","refreshToken":"sk-ant-ort01-anna-refresh","expiresAt":1765230000000,"subscriptionType":"pro"}}`

// A room gets root's access token and what Claude Code needs to use it, never
// root's refresh token (only root refreshes its login) nor root's MCP logins.
func TestRelayCarriesRootsAccessTokenButNeverItsRefreshToken(t *testing.T) {
	relay, err := RootClaudeRelay([]byte(rootCredsJSON))
	if err != nil {
		t.Fatal(err)
	}
	s := string(relay)
	for _, no := range []string{"sk-ant-ort01-root-refresh", "refreshToken", "root-mcp", "mcpOAuth"} {
		if strings.Contains(s, no) {
			t.Fatalf("relay carries %q: %s", no, s)
		}
	}
	var got struct {
		O struct {
			AccessToken      string   `json:"accessToken"`
			ExpiresAt        int64    `json:"expiresAt"`
			Scopes           []string `json:"scopes"`
			SubscriptionType string   `json:"subscriptionType"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(relay, &got); err != nil || got.O.AccessToken != "sk-ant-oat01-root-access" || got.O.ExpiresAt != 1765230000000 || got.O.SubscriptionType != "max" || len(got.O.Scopes) != 2 {
		t.Fatalf("relay = %s (%v)", s, err)
	}
	for _, bad := range []string{``, `{}`, `{"claudeAiOauth":{}}`, `not json`} {
		if _, err := RootClaudeRelay([]byte(bad)); err == nil {
			t.Fatalf("relay from %q accepted", bad)
		}
	}
}

func roomHome(t *testing.T) (home, cred, own string) {
	t.Helper()
	home = t.TempDir()
	return home, filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude", ".credentials.own.json")
}

func credsText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Switch off: the room's own sign-in is put aside and root's handed-down
// login takes its place; switch on: the room's own comes back.
func TestRoomClaudeInheritAndBack(t *testing.T) {
	home, cred, own := roomHome(t)
	writeFile(t, cred, roomOwnCreds)
	relay, _ := RootClaudeRelay([]byte(rootCredsJSON))

	if err := ApplyRoomClaude(home, true, relay); err != nil {
		t.Fatal(err)
	}
	if got := credsText(t, cred); !strings.Contains(got, "root-access") || strings.Contains(got, "refresh") {
		t.Fatalf("inheriting: credentials = %s", got)
	}
	if got := credsText(t, own); got != roomOwnCreds {
		t.Fatalf("the room's own sign-in was not kept aside: %s", got)
	}
	if fi, _ := os.Stat(cred); fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials mode %v", fi.Mode().Perm())
	}
	if !RoomInherits(home) {
		t.Fatal("not marked as inherited")
	}

	// the same relay again changes nothing (Claude Code rereads on a new mtime)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(cred, old, old)
	if err := ApplyRoomClaude(home, true, relay); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(cred); fi.ModTime().After(old.Add(time.Second)) {
		t.Fatal("an unchanged relay rewrote the file")
	}

	// what the room's Claude added (its own MCP sign-ins) stays; a new root
	// token replaces the old
	var m map[string]any
	_ = json.Unmarshal([]byte(credsText(t, cred)), &m)
	m["mcpOAuth"] = map[string]any{"room-mcp": map[string]any{"accessToken": "anna-mcp"}}
	b, _ := json.Marshal(m)
	writeFile(t, cred, string(b))
	relay2, _ := RootClaudeRelay([]byte(strings.Replace(rootCredsJSON, "root-access", "root-access-2", 1)))
	if err := ApplyRoomClaude(home, true, relay2); err != nil {
		t.Fatal(err)
	}
	if got := credsText(t, cred); !strings.Contains(got, "root-access-2") || !strings.Contains(got, "anna-mcp") {
		t.Fatalf("after root's refresh: %s", got)
	}

	// switch on: the room's own sign-in is back, nothing of root's is left
	if err := ApplyRoomClaude(home, false, nil); err != nil {
		t.Fatal(err)
	}
	if got := credsText(t, cred); got != roomOwnCreds {
		t.Fatalf("own again: credentials = %s", got)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatal("the kept-aside copy is still there")
	}
	if RoomInherits(home) {
		t.Fatal("still marked as inherited")
	}
}

// A sign-in the room makes while it inherits (it carries a refresh token, a
// handed-down login never does) is its own: kept aside, not overwritten.
func TestRoomSignInWhileInheritingIsKeptAside(t *testing.T) {
	home, cred, own := roomHome(t)
	relay, _ := RootClaudeRelay([]byte(rootCredsJSON))
	if err := ApplyRoomClaude(home, true, relay); err != nil {
		t.Fatal(err)
	}
	writeFile(t, cred, roomOwnCreds)
	if err := ApplyRoomClaude(home, true, relay); err != nil {
		t.Fatal(err)
	}
	if got := credsText(t, own); got != roomOwnCreds {
		t.Fatalf("own = %s", got)
	}
	if got := credsText(t, cred); !strings.Contains(got, "root-access") {
		t.Fatalf("credentials = %s", got)
	}
}

// Switch on with no sign-in of its own: nothing of root's stays behind.
// Switch off while root is not signed in: the room has no Claude login.
func TestRoomClaudeWithoutALoginToHandOn(t *testing.T) {
	home, cred, _ := roomHome(t)
	relay, _ := RootClaudeRelay([]byte(rootCredsJSON))
	if err := ApplyRoomClaude(home, true, relay); err != nil {
		t.Fatal(err)
	}
	if err := ApplyRoomClaude(home, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cred); !os.IsNotExist(err) {
		t.Fatal("root's login left in a room that uses its own")
	}
	writeFile(t, cred, roomOwnCreds)
	if err := ApplyRoomClaude(home, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cred); !os.IsNotExist(err) || !RoomInherits(home) {
		t.Fatal("with root signed out an inheriting room kept a login")
	}
}

// The sync: every room whose switch is off and whose Claude Business Mode
// does not give it its own, gets root's login; the others their own.
func TestSyncRoomClaudeFollowsTheSwitches(t *testing.T) {
	e, _, _, _, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	rootCreds := filepath.Join(t.TempDir(), ".credentials.json")
	writeFile(t, rootCreds, rootCredsJSON)
	if err := e.svc.setOwnAccounts("vibe", true); err != nil {
		t.Fatal(err)
	}
	type call struct {
		room    string
		inherit bool
		relay   string
	}
	var got []call
	errs := e.svc.SyncRoomClaude(rootCreds, func(room string, inherit bool, relay []byte) error {
		got = append(got, call{room, inherit, string(relay)})
		return nil
	})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	slices.SortFunc(got, func(a, b call) int { return strings.Compare(a.room, b.room) })
	if len(got) != 2 || got[0].room != "boss" || !got[0].inherit || !strings.Contains(got[0].relay, "root-access") || strings.Contains(got[0].relay, "refresh") ||
		got[1].room != "vibe" || got[1].inherit || got[1].relay != "" {
		t.Fatalf("sync = %+v", got)
	}
}

// Only root refreshes its login, and Claude Code does that only in the last
// five minutes of a token: the main service makes root's Claude do it then,
// while some room inherits it, so the rooms are handed the next token.
func TestRootClaudeIsKeptFreshWhileRoomsInheritIt(t *testing.T) {
	e, _, _, _, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	now := time.Now()
	creds := filepath.Join(e.home, ".claude", ".credentials.json")
	setExpiry := func(at time.Time) {
		writeFile(t, creds, strings.Replace(rootCredsJSON, "1765230000000", strconv.FormatInt(at.UnixMilli(), 10), 1))
	}
	pinged := func() bool {
		for _, c := range e.runner.callsTo("tmux") {
			if c[0] == "new-session" && slices.Contains(c, "-p") && slices.Contains(c, "--no-session-persistence") {
				return true
			}
		}
		return false
	}
	setExpiry(now.Add(2 * time.Hour))
	if e.svc.keepRootClaude(context.Background(), now) || pinged() {
		t.Fatal("refreshed a token with two hours left")
	}
	setExpiry(now.Add(3 * time.Minute))
	if !e.svc.keepRootClaude(context.Background(), now) || !pinged() {
		t.Fatal("root's token was left to run out")
	}
	// once is enough for a while
	e.runner.calls = nil
	if e.svc.keepRootClaude(context.Background(), now.Add(time.Minute)) || pinged() {
		t.Fatal("refreshed again a minute later")
	}
	// no room inherits: root's login is root's business
	for _, r := range []string{"boss", "vibe"} {
		if err := e.svc.setOwnAccounts(r, true); err != nil {
			t.Fatal(err)
		}
	}
	if e.svc.keepRootClaude(context.Background(), now.Add(10*time.Minute)) {
		t.Fatal("refreshed with no room inheriting")
	}
}
