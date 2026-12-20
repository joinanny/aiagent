package world

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An external room never inherits root's AI accounts: no Claude token, no
// Codex key, even if its switch record says off or the file is edited by
// hand; its switch shows on and cannot be turned off; only an admin moving
// the room off "external" unlocks it (the switch then stays on).
func TestExternalRoomNeverReceivesRootCredentials(t *testing.T) {
	e, root, _, vibe, _, vibeID := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	rootCreds := filepath.Join(t.TempDir(), ".credentials.json")
	writeFile(t, rootCreds, rootCredsJSON)
	if err := e.svc.setCodexAPIKey(rootCodexKey); err != nil {
		t.Fatal(err)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/duty", root, `{"duty":"external"}`); code != 200 {
		t.Fatalf("set external = %d %s", code, body)
	}
	check := func() {
		t.Helper()
		e.svc.SyncRoomClaude(rootCreds, func(room string, inherit bool, relay []byte) error {
			if room == "vibe" && (inherit || len(relay) > 0) {
				t.Fatalf("external room got root's Claude: %v %q", inherit, relay)
			}
			return nil
		})
		e.svc.SyncRoomCodex(func(room string, inherit bool, key string) error {
			if room == "vibe" && (inherit || key != "") {
				t.Fatalf("external room got root's Codex key: %v", inherit)
			}
			return nil
		})
		b, _ := os.ReadFile(filepath.Join(e.svc.OSUsers.ModelDir, ownAccountsFile))
		if !strings.Contains(string(b), "vibe\n") {
			t.Fatalf("published own-accounts %q", b)
		}
	}
	check()
	// the switch is locked: not by the user, not by an admin
	for _, tok := range []string{vibe, root} {
		next(e)
		if code, _, body := e.do(t, "POST", apiPrefix+"/accounts/own", tok, `{"on":false,"room":"vibe"}`); code != 409 || errCode(t, body) != "AIAGENT_EXTERNAL_OWN_ACCOUNTS" {
			t.Fatalf("turn off external switch = %d %s", code, body)
		}
	}
	// the room was told to drop what it inherited
	if r := e.svc.OSUsers.Runner.(*unitRunner); !strings.Contains(strings.Join(r.calls, "\n"), roomEnvUnit) {
		t.Fatalf("room-env not started: %v", r.calls)
	}
	// moving it off external keeps its own accounts until an admin says otherwise
	next(e)
	e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/duty", root, `{"duty":"tester"}`)
	if !contains(e.svc.ownAccountRooms(), "vibe") {
		t.Fatalf("switch dropped on leaving external: %v", e.svc.ownAccountRooms())
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/accounts/own", root, `{"on":false,"room":"vibe"}`); code != 200 {
		t.Fatalf("unlocked switch = %d %s", code, body)
	}
	// external again, with the switch record cleared by hand: still never
	next(e)
	e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/duty", root, `{"duty":"external"}`)
	if err := os.WriteFile(filepath.Join(e.store.dir, ownAccountsState), []byte(`{"rooms":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.publishOwnAccounts(e.svc.ownAccountRooms()); err != nil {
		t.Fatal(err)
	}
	check()
}

// A new token made external starts with its own accounts.
func TestNewExternalTokenStartsOnOwnAccounts(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/tokens", root, `{"name":"guest","duty":"external"}`); code != 200 {
		t.Fatalf("create = %d %s", code, body)
	}
	if !contains(e.svc.ownAccountRooms(), "guest") {
		t.Fatalf("own rooms %v", e.svc.ownAccountRooms())
	}
}

// The room's Accounts answer says the switch is locked, so the web and the
// app show it on and not changeable.
func TestExternalRoomAccountsSayLocked(t *testing.T) {
	e, root, _, vibe, _, vibeID := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	for _, room := range []string{"boss", "vibe"} {
		instance(t, e.svc.OSUsers, room, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"room":"` + room + `","ownAccounts":false,"accounts":[]}}`))
		})
	}
	if _, _, body := e.do(t, "GET", apiPrefix+"/accounts", vibe, ""); strings.Contains(body, "ownAccountsLocked") {
		t.Fatalf("not external yet: %s", body)
	}
	next(e)
	e.do(t, "POST", apiPrefix+"/tokens/"+vibeID+"/duty", root, `{"duty":"external"}`)
	for _, tok := range []string{vibe, root} {
		hdr := map[string]string{}
		if tok == root {
			hdr[AsHeader] = "vibe"
		}
		if _, body := e.doAs(t, "GET", apiPrefix+"/accounts", tok, "", hdr); !strings.Contains(body, `"ownAccountsLocked":true`) || !strings.Contains(body, `"ownAccounts":true`) {
			t.Fatalf("external accounts: %s", body)
		}
	}
}
