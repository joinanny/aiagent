package world

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	rootCodexKey  = "sk-proj-ROOTKEYabcdefghijklmnop0123456789"
	roomOwnCodex  = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"refresh_token":"room-own-refresh"}}`
	otherCodexKey = "sk-proj-NEXTKEYabcdefghijklmnop0123456789"
)

func codexHome(t *testing.T) (home, auth, own string) {
	t.Helper()
	home = t.TempDir()
	return home, filepath.Join(home, ".codex", "auth.json"), filepath.Join(home, ".codex", "auth.own.json")
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// Switch off: the room's own Codex login is put aside and Codex is given
// root's API key, in the file `codex login --with-api-key` itself writes;
// switch on: the room's own comes back.
func TestRoomCodexInheritsRootsKeyAndBack(t *testing.T) {
	home, auth, own := codexHome(t)
	writeFile(t, auth, roomOwnCodex)

	if err := ApplyRoomCodex(home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Mode string `json:"auth_mode"`
		Key  string `json:"OPENAI_API_KEY"`
	}
	if err := json.Unmarshal([]byte(credsText(t, auth)), &got); err != nil || got.Mode != "apikey" || got.Key != rootCodexKey {
		t.Fatalf("inheriting: auth.json = %s", credsText(t, auth))
	}
	if m := modeOf(t, auth); m != 0o600 {
		t.Fatalf("auth.json mode %o, want 600", m)
	}
	if credsText(t, own) != roomOwnCodex {
		t.Fatal("the room's own login was not kept aside")
	}
	if !RoomInheritsCodex(home) {
		t.Fatal("not marked as inheriting")
	}
	// unchanged: nothing is rewritten
	if err := ApplyRoomCodex(home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	if credsText(t, own) != roomOwnCodex {
		t.Fatal("a second sync put root's key aside as the room's own")
	}
	// root's new key replaces the old one
	if err := ApplyRoomCodex(home, true, otherCodexKey); err != nil {
		t.Fatal(err)
	}
	if got := credsText(t, auth); !strings.Contains(got, otherCodexKey) || credsText(t, own) != roomOwnCodex {
		t.Fatalf("new key: auth.json = %s", got)
	}

	if err := ApplyRoomCodex(home, false, ""); err != nil {
		t.Fatal(err)
	}
	if credsText(t, auth) != roomOwnCodex {
		t.Fatal("switch on: the room's own login is not back")
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatal("the aside copy is still there")
	}
	if RoomInheritsCodex(home) {
		t.Fatal("still marked as inheriting")
	}
}

// A room that signs Codex in itself while it inherits keeps that login: it
// is put aside, never overwritten, and is the room's own when the switch
// goes on.
func TestRoomCodexSignInWhileInheritingIsKept(t *testing.T) {
	home, auth, own := codexHome(t)
	if err := ApplyRoomCodex(home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	writeFile(t, auth, roomOwnCodex) // `codex login` in the room
	if err := ApplyRoomCodex(home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	if credsText(t, own) != roomOwnCodex || !strings.Contains(credsText(t, auth), rootCodexKey) {
		t.Fatal("the room's new login was not kept aside")
	}
	// signed in again, then the switch goes on: the newest is the room's
	writeFile(t, auth, strings.Replace(roomOwnCodex, "room-own", "room-newer", 1))
	if err := ApplyRoomCodex(home, false, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(credsText(t, auth), "room-newer") {
		t.Fatalf("switch on: %s", credsText(t, auth))
	}
}

// Root has no key (or removed it): an inheriting room is left with no Codex
// login from root, and its own stays aside.
func TestRoomCodexWithoutAKeyToHandOn(t *testing.T) {
	home, auth, own := codexHome(t)
	writeFile(t, auth, roomOwnCodex)
	if err := ApplyRoomCodex(home, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(auth); !os.IsNotExist(err) {
		t.Fatal("auth.json left in place with no key from root")
	}
	if credsText(t, own) != roomOwnCodex || !RoomInheritsCodex(home) {
		t.Fatal("own login not kept aside, or not marked")
	}
	if err := ApplyRoomCodex(home, true, rootCodexKey); err != nil {
		t.Fatal(err)
	}
	if err := ApplyRoomCodex(home, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(auth); !os.IsNotExist(err) {
		t.Fatal("root's removed key is still in the room")
	}
	if credsText(t, own) != roomOwnCodex {
		t.Fatal("own login lost")
	}
}

func codexKeyCall(t *testing.T, e *env, token, body string) (int, map[string]any, string) {
	t.Helper()
	next(e)
	return e.do(t, "POST", apiPrefix+"/accounts/codex/api-key", token, body)
}

// The admin gives the rooms an OpenAI API key from the web: posted once,
// kept 0600 in the main service's state folder, and never answered back,
// audited or shown again, only whether one is set.
func TestAdminSetsTheRoomsCodexKeyAndNeverSeesItAgain(t *testing.T) {
	e, root, boss, dev, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	keyFile := filepath.Join(e.svc.Store.dir, "codex-api-key")

	code, m, raw := codexKeyCall(t, e, root, `{"key":" `+rootCodexKey+`\n"}`)
	if code != 200 || strings.Contains(raw, "ROOTKEY") {
		t.Fatalf("root sets the key: %d %s", code, raw)
	}
	if d := m["details"].(map[string]any); d["apiKey"] != true || d["provider"] != "codex" {
		t.Fatalf("details = %v", d)
	}
	if got := strings.TrimSpace(credsText(t, keyFile)); got != rootCodexKey {
		t.Fatalf("stored %q", got)
	}
	if m := modeOf(t, keyFile); m != 0o600 {
		t.Fatalf("key file mode %o", m)
	}
	if calls := e.svc.OSUsers.Runner.(*unitRunner).calls; !slices.Contains(calls, "systemctl start --no-block aiagent-room-env.service") || strings.Contains(strings.Join(calls, " "), "ROOTKEY") {
		t.Fatalf("the rooms' sync was not started, or a command carries the key: %q", calls)
	}
	if strings.Contains(fmt.Sprint(e.runner.calls), "ROOTKEY") {
		t.Fatalf("a command carries the key: %q", e.runner.calls)
	}
	if b, _ := os.ReadFile(e.auditFP); !strings.Contains(string(b), "aiagent.codexApiKey") || strings.Contains(string(b), "ROOTKEY") {
		t.Fatalf("audit: %s", b)
	}

	code, m, raw = e.do(t, "GET", apiPrefix+"/accounts", root, "")
	if code != 200 || strings.Contains(raw, "ROOTKEY") {
		t.Fatalf("GET /accounts = %d %s", code, raw)
	}
	var codex map[string]any
	for _, a := range m["details"].(map[string]any)["accounts"].([]any) {
		if a.(map[string]any)["provider"] == "codex" {
			codex = a.(map[string]any)
		}
	}
	if codex["apiKey"] != true {
		t.Fatalf("codex card = %v", codex)
	}

	// a room's user, its phone, and a bad key
	if code, _, raw := codexKeyCall(t, e, dev, `{"key":"`+otherCodexKey+`"}`); code != 403 {
		t.Fatalf("dev sets the key: %d %s", code, raw)
	}
	who, _ := e.store.Identify(root)
	_, phone, err := e.store.AddDevice(who, DeviceInfo{Name: "RootPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, raw := codexKeyCall(t, e, phone, `{"key":"`+otherCodexKey+`"}`); code != 403 {
		t.Fatalf("a phone sets the key: %d %s", code, raw)
	}
	if code, _, raw := codexKeyCall(t, e, root, `{"key":"sk-short SECRETISH"}`); code != 400 || strings.Contains(raw, "SECRETISH") {
		t.Fatalf("bad key: %d %s", code, raw)
	}
	if code, _, raw := codexKeyCall(t, e, root, `{}`); code != 400 {
		t.Fatalf("no key: %d %s", code, raw)
	}
	if got := strings.TrimSpace(credsText(t, keyFile)); got != rootCodexKey {
		t.Fatalf("key changed to %q", got)
	}

	// an admin-duty account may, as the admin does; asking as a room still
	// sets the main service's key (never forwarded)
	next(e)
	if code, raw := e.doAs(t, "POST", apiPrefix+"/accounts/codex/api-key", boss, `{"key":"`+otherCodexKey+`"}`, map[string]string{AsHeader: "vibe"}); code != 200 || strings.Contains(raw, "NEXTKEY") {
		t.Fatalf("boss sets the key: %d %s", code, raw)
	}
	if got := strings.TrimSpace(credsText(t, keyFile)); got != otherCodexKey {
		t.Fatalf("stored %q", got)
	}

	if code, m, raw := codexKeyCall(t, e, root, `{"remove":true}`); code != 200 || m["details"].(map[string]any)["apiKey"] != false {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Fatal("key file still there")
	}
}

// A room's own instance never takes a key: the rooms' key is the main
// service's.
func TestARoomInstanceRefusesTheCodexKey(t *testing.T) {
	e, _ := roomWithSwitch(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/accounts/codex/api-key", admin, `{"key":"`+rootCodexKey+`"}`); code < 400 || strings.Contains(raw, "ROOTKEY") {
		t.Fatalf("room instance: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(e.svc.Store.dir, "codex-api-key")); !os.IsNotExist(err) {
		t.Fatal("a room stored a key")
	}
}

// The sync hands root's key to every room that inherits, and nothing to a
// room with its switch on or whose Codex Business Mode gives it its own.
func TestSyncRoomCodexFollowsTheSwitches(t *testing.T) {
	e, _, _, _, _, _ := roomAdminEnv(t)
	e.svc.OSUsers.ModelDir = t.TempDir()
	if err := e.svc.setOwnAccounts("vibe", true); err != nil {
		t.Fatal(err)
	}
	type call struct {
		room, key string
		inherit   bool
	}
	run := func() []call {
		var got []call
		if errs := e.svc.SyncRoomCodex(func(room string, inherit bool, key string) error {
			got = append(got, call{room, key, inherit})
			return nil
		}); len(errs) != 0 {
			t.Fatal(errs)
		}
		return got
	}
	if got := run(); len(got) != 2 || got[0] != (call{"boss", "", true}) || got[1] != (call{"vibe", "", false}) {
		t.Fatalf("no key: %+v", got)
	}
	if err := e.svc.setCodexAPIKey(rootCodexKey); err != nil {
		t.Fatal(err)
	}
	if got := run(); len(got) != 2 || got[0] != (call{"boss", rootCodexKey, true}) || got[1] != (call{"vibe", "", false}) {
		t.Fatalf("with a key: %+v", got)
	}
}
