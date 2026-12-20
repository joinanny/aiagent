package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ownAccountsListed is what a room reads: the rooms that use their own AI
// accounts, one per line.
func ownAccountsListed(t *testing.T, e *env) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.svc.OSUsers.ModelDir, "own-accounts"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

func ownAccountsCall(t *testing.T, e *env, token, body string) (int, map[string]any, string) {
	t.Helper()
	next(e)
	return e.do(t, "POST", apiPrefix+"/accounts/own", token, body)
}

// A room inherits the root admin's AI accounts until its switch is on. The
// room's own user flips its own switch; another room's only an admin may.
func TestOwnAccountsSwitchIsPerRoom(t *testing.T) {
	e, root, boss, dev, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	e.svc.StartRooms(context.Background())
	if got := ownAccountsListed(t, e); len(got) != 0 {
		t.Fatalf("by default every room inherits; listed %q", got)
	}

	code, m, raw := ownAccountsCall(t, e, dev, `{"on":true}`)
	if code != 200 {
		t.Fatalf("dev turns its own switch on: %d %s", code, raw)
	}
	d := m["details"].(map[string]any)
	if d["room"] != "vibe" || d["ownAccounts"] != true || d["roomRestart"] != true {
		t.Fatalf("details = %v", d)
	}
	if got := ownAccountsListed(t, e); !slices.Equal(got, []string{"vibe"}) {
		t.Fatalf("listed %q, want vibe", got)
	}
	// the room's home is switched now, not at the next minute's sync
	if calls := e.svc.OSUsers.Runner.(*unitRunner).calls; !slices.Contains(calls, "systemctl start --no-block aiagent-room-env.service") {
		t.Fatalf("the rooms' sync was not started: %q", calls)
	}

	if code, _, raw := ownAccountsCall(t, e, dev, `{"on":true,"room":"boss"}`); code != 403 {
		t.Fatalf("dev flips boss's switch: %d %s", code, raw)
	}
	if code, _, raw := ownAccountsCall(t, e, root, `{"on":true}`); code != 400 {
		t.Fatalf("root admin with no room named: %d %s", code, raw)
	}
	if code, _, raw := ownAccountsCall(t, e, root, `{"on":true,"room":"ghost"}`); code != 404 {
		t.Fatalf("a room that does not exist: %d %s", code, raw)
	}
	if code, _, raw := ownAccountsCall(t, e, root, `{"on":true,"room":"boss"}`); code != 200 {
		t.Fatalf("root admin flips boss's switch: %d %s", code, raw)
	}
	if got := ownAccountsListed(t, e); !slices.Equal(got, []string{"boss", "vibe"}) {
		t.Fatalf("listed %q, want boss and vibe", got)
	}
	// an admin-duty account names no room: its home room
	if code, _, raw := ownAccountsCall(t, e, boss, `{"on":false}`); code != 200 {
		t.Fatalf("boss turns its own switch off: %d %s", code, raw)
	}
	// and may flip another room's, as the admin does
	if code, _, raw := ownAccountsCall(t, e, boss, `{"on":false,"room":"vibe"}`); code != 200 {
		t.Fatalf("boss turns vibe's switch off: %d %s", code, raw)
	}
	if got := ownAccountsListed(t, e); len(got) != 0 {
		t.Fatalf("listed %q, want none", got)
	}

	// kept across a restart of the service (the published file is in /run)
	if code, _, _ := ownAccountsCall(t, e, dev, `{"on":true}`); code != 200 {
		t.Fatal("dev on again")
	}
	_ = os.Remove(filepath.Join(e.svc.OSUsers.ModelDir, "own-accounts"))
	e.svc.StartRooms(context.Background())
	if got := ownAccountsListed(t, e); !slices.Equal(got, []string{"vibe"}) {
		t.Fatalf("after a restart listed %q, want vibe", got)
	}
	if b, _ := os.ReadFile(e.auditFP); !strings.Contains(string(b), "aiagent.ownAccounts") {
		t.Fatal("the switch is not in the audit log")
	}
}

// The phone app gets the same switch for its own room.
func TestOwnAccountsSwitchFromAPhone(t *testing.T) {
	e, _, _, dev, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	who, _ := e.store.Identify(dev)
	_, phone, err := e.store.AddDevice(who, DeviceInfo{Name: "VibePhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, raw := ownAccountsCall(t, e, phone, `{"on":true}`); code != 200 {
		t.Fatalf("phone: %d %s", code, raw)
	}
	if code, _, raw := ownAccountsCall(t, e, phone, `{"on":true,"room":"boss"}`); code != 403 {
		t.Fatalf("phone flips another room: %d %s", code, raw)
	}
	if got := ownAccountsListed(t, e); !slices.Equal(got, []string{"vibe"}) {
		t.Fatalf("listed %q", got)
	}
}

// roomWithSwitch is a room's instance (anna) that reads the switch from file.
func roomWithSwitch(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	e.col.IsUserRoom = true
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Workspaces = []workspaceEntry{{name: "w", session: "w", dir: t.TempDir(), provider: "claude"}}
	file := filepath.Join(t.TempDir(), "own-accounts")
	e.col.RoomName, e.col.OwnAccountsPath = "anna", file
	return e, file
}

func accountOf(accs []Account, p string) Account {
	for _, a := range accs {
		if a.Provider == p {
			return a
		}
	}
	return Account{}
}

// Switch off (the default): the room's Accounts page says it runs on the
// root admin's Claude once that is handed down, and that Codex and
// Antigravity cannot be. Switch on: every card is the room's own.
func TestRoomAccountsFollowTheOwnAccountsSwitch(t *testing.T) {
	e, file := roomWithSwitch(t)
	accs := e.col.Accounts(context.Background())
	if a := accountOf(accs, "claude"); a.Shared || a.Inherit != InheritWaiting {
		t.Fatalf("nothing handed down yet: claude = %+v, want waiting", a)
	}
	relay, _ := RootClaudeRelay([]byte(rootCredsJSON))
	if err := ApplyRoomClaude(e.home, true, relay); err != nil {
		t.Fatal(err)
	}
	accs = e.col.Accounts(context.Background())
	if a := accountOf(accs, "claude"); !a.Shared || a.Inherit != InheritRoot {
		t.Fatalf("switch off: claude = %+v, want root's account", a)
	}
	if a := accountOf(accs, "codex"); a.Shared || a.Inherit != InheritWaiting {
		t.Fatalf("no key from root yet: codex = %+v, want waiting", a)
	}
	if err := ApplyRoomCodex(e.home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	accs = e.col.Accounts(context.Background())
	if a := accountOf(accs, "codex"); !a.Shared || a.Inherit != InheritRoot {
		t.Fatalf("switch off: codex = %+v, want root's API key", a)
	}
	if a := accountOf(accs, "agy"); a.Inherit != InheritUnavailable || a.InheritNote == "" {
		t.Fatalf("switch off: agy = %+v, want inherit unavailable with a reason", a)
	}
	if e.col.OwnAccounts() {
		t.Fatal("switch off read as on")
	}
	writeFile(t, file, "bob\nanna\n")
	if !e.col.OwnAccounts() {
		t.Fatal("switch on not read")
	}
	for _, p := range []string{"claude", "codex", "agy"} {
		if a := accountOf(e.col.Accounts(context.Background()), p); a.Shared || a.Inherit != "" {
			t.Fatalf("switch on: %s = %+v, want the room's own", p, a)
		}
	}
}

// A token left in a room's environment (/etc/aiagent/claude.env from before
// v1.25.0) is never what the room runs on: Claude Code would put it first.
func TestRoomIgnoresALeftoverSharedToken(t *testing.T) {
	e, _ := roomWithSwitch(t)
	e.col.ClaudeEnv = func(k string) string {
		if k == "CLAUDE_CODE_OAUTH_TOKEN" {
			return "sk-ant-oat01-old-shared"
		}
		return ""
	}
	if argv := strings.Join(spawnedClaude(t, e), " "); !strings.HasPrefix(argv, dropShared+"claude ") {
		t.Fatalf("started with the leftover token: %s", argv)
	}
	e.col.IsUserRoom = false // the main service keeps its own environment
	e.runner.calls = nil
	if argv := strings.Join(spawnedClaude(t, e), " "); strings.HasPrefix(argv, "env ") {
		t.Fatalf("main service: %s", argv)
	}
}

// What a room's Accounts page answers never carries root's token, and a
// room's user cannot ask the main service for root's secrets.
func TestRoomAccountsNeverCarryRootsToken(t *testing.T) {
	e, _ := roomWithSwitch(t)
	relay, _ := RootClaudeRelay([]byte(rootCredsJSON))
	if err := ApplyRoomClaude(e.home, true, relay); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(e.col.Accounts(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyRoomCodex(e.home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	b, err = json.Marshal(e.col.Accounts(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "root-access") || strings.Contains(string(b), "root-refresh") || strings.Contains(string(b), "ROOTKEY") {
		t.Fatalf("accounts carry root's token: %s", b)
	}
	e2, _, _, dev, _, _ := roomAdminEnv(t)
	for _, p := range []string{"/claude-token", "/vault", "/accounts/claude/token"} {
		if code, _, raw := e2.do(t, "GET", apiPrefix+p, dev, ""); code == 200 || strings.Contains(raw, "sk-ant") {
			t.Fatalf("dev GET %s = %d %s", p, code, raw)
		}
	}
}

// GET /accounts in a room says whether the switch is on, for the web and the
// phone app alike.
func TestRoomAccountsSayWhetherTheSwitchIsOn(t *testing.T) {
	e, file := roomWithSwitch(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any {
		t.Helper()
		code, m, raw := e.do(t, "GET", apiPrefix+"/accounts", admin, "")
		if code != 200 {
			t.Fatalf("GET /accounts = %d %s", code, raw)
		}
		return m["details"].(map[string]any)
	}
	if d := read(); d["ownAccounts"] != false || d["room"] != "anna" {
		t.Fatalf("details = %v", d)
	}
	writeFile(t, file, "anna\n")
	if d := read(); d["ownAccounts"] != true {
		t.Fatalf("details = %v", d)
	}
}
