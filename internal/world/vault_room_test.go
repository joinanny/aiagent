package world

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each user token keeps its own room's tokens for outside services (owner,
// 2026-12-09: example-room, an external room, had no vault section and could not
// add its own GitHub token). The request goes to the user's own room
// instance, whose state folder is the room OS user's; root's vault and other
// rooms' are out of reach, and a value is never sent back.
func TestUserManagesOwnRoomVault(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	_, thum, err := e.store.AddUser("example-room", "example-room")
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := e.store.AddUser("pattester", "pattester")
	if err != nil {
		t.Fatal(err)
	}
	room := roomInstance(t, o, "example-room")
	otherRoom := roomInstance(t, o, "pattester")
	if _, err := e.svc.AddVault("root-gl", "gitlab", "root's own token", "EXAMPLE_root_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := otherRoom.svc.AddVault("pat-gh", "github", "pattester's token", "EXAMPLE_pat_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	const tok = "EXAMPLE_thum_0123456789abcdef" // gitleaks:allow — a made-up EXAMPLE token

	code, _, body := e.do(t, "POST", apiPrefix+"/vault", thum, `{"name":"demo-git","provider":"github","purpose":"push my repo","value":"`+tok+`"}`)
	if code != 200 || strings.Contains(body, tok) {
		t.Fatalf("add = %d %s", code, body)
	}
	var added struct {
		Details struct{ Entry VaultEntry } `json:"details"`
	}
	_ = json.Unmarshal([]byte(body), &added)
	// saved in the room, not in root's vault nor the other room's
	if v, err := room.svc.VaultValue("demo-git"); err != nil || v != tok {
		t.Fatalf("room value = %q %v", v, err)
	}
	if _, err := e.svc.VaultValue("demo-git"); err == nil {
		t.Fatal("the user's token landed in root's vault")
	}
	if _, err := otherRoom.svc.VaultValue("demo-git"); err == nil {
		t.Fatal("the user's token landed in another room")
	}
	if fi, err := os.Stat(filepath.Join(room.store.dir, vaultSecrets)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("room secrets file = %v %v", fi, err)
	}

	// the list is the room's own: no value, nothing of root's or the other room's
	code, _, body = e.do(t, "GET", apiPrefix+"/vault", thum, "")
	if code != 200 || !strings.Contains(body, "demo-git") || strings.Contains(body, tok) || strings.Contains(body, "root-gl") || strings.Contains(body, "pat-gh") {
		t.Fatalf("list = %d %s", code, body)
	}
	// an X-Aiagent-As from a user token names nothing: still its own room
	req := httptest.NewRequest("GET", apiPrefix+"/vault", nil)
	req.Header.Set(TokenHeader, thum)
	req.Header.Set(AsHeader, "pattester")
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4096)
	n, _ := resp.Body.Read(b)
	if strings.Contains(string(b[:n]), "pat-gh") {
		t.Fatalf("a user reached another room's vault: %s", b[:n])
	}

	// edit keeps the value when none is sent, and never echoes it
	next(e)
	next(room)
	code, _, body = e.do(t, "POST", apiPrefix+"/vault/"+added.Details.Entry.ID+"/edit", thum, `{"name":"demo-git","provider":"github","purpose":"push my repo and open PRs","value":""}`)
	if code != 200 || strings.Contains(body, tok) {
		t.Fatalf("edit = %d %s", code, body)
	}
	if v, _ := room.svc.VaultValue("demo-git"); v != tok {
		t.Fatalf("edit lost the value: %q", v)
	}
	// a user cannot remove root's entry or the other room's by id
	rootList, _ := e.svc.Vault()
	patList, _ := otherRoom.svc.Vault()
	for _, id := range []string{rootList[0].ID, patList[0].ID} {
		next(e)
		next(room)
		if code, _, _ := e.do(t, "POST", apiPrefix+"/vault/"+id+"/remove", thum, `{}`); code == 200 {
			t.Fatalf("a user removed %s outside its room", id)
		}
	}
	if l, _ := e.svc.Vault(); len(l) != 1 {
		t.Fatalf("root's vault changed: %v", l)
	}
	if l, _ := otherRoom.svc.Vault(); len(l) != 1 {
		t.Fatalf("the other room's vault changed: %v", l)
	}
	// the other user sees only its own
	if _, _, body := e.do(t, "GET", apiPrefix+"/vault", other, ""); strings.Contains(body, "demo-git") || !strings.Contains(body, "pat-gh") {
		t.Fatalf("other user's list = %s", body)
	}
	// remove its own
	next(e)
	next(room)
	if code, _, body := e.do(t, "POST", apiPrefix+"/vault/"+added.Details.Entry.ID+"/remove", thum, `{}`); code != 200 {
		t.Fatalf("remove = %d %s", code, body)
	}
	if l, _ := room.svc.Vault(); len(l) != 0 {
		t.Fatalf("not removed: %v", l)
	}

	// audited on both sides, without the value
	for _, fp := range []string{e.auditFP, room.auditFP} {
		a, _ := os.ReadFile(fp)
		if strings.Contains(string(a), tok) {
			t.Fatalf("%s holds the value", fp)
		}
	}
	if a, _ := os.ReadFile(e.auditFP); !strings.Contains(string(a), "aiagent.forward") || !strings.Contains(string(a), "aiagent-user:example-room") {
		t.Fatalf("main audit has no forward by the user: %s", a)
	}
	if a, _ := os.ReadFile(room.auditFP); !strings.Contains(string(a), "aiagent.vaultAdd") || !strings.Contains(string(a), "aiagent.vaultRemove") {
		t.Fatalf("room audit = %s", a)
	}

	// the admin still keeps root's vault; viewing a room it manages the room's
	if _, _, body := e.do(t, "GET", apiPrefix+"/vault", admin, ""); !strings.Contains(body, "root-gl") || strings.Contains(body, "pat-gh") {
		t.Fatalf("admin list = %s", body)
	}
	req = httptest.NewRequest("GET", apiPrefix+"/vault", nil)
	req.Header.Set(TokenHeader, admin)
	req.Header.Set(AsHeader, "pattester")
	resp, err = e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	n, _ = resp.Body.Read(b)
	if resp.StatusCode != 200 || !strings.Contains(string(b[:n]), "pat-gh") || strings.Contains(string(b[:n]), "root-gl") {
		t.Fatalf("admin as pattester = %d %s", resp.StatusCode, b[:n])
	}
}

// A user token without a room reaches no vault at all.
func TestUserWithoutRoomHasNoVault(t *testing.T) {
	e, _, _ := osUserEnv(t)
	if _, err := e.store.Enable("t"); err != nil {
		t.Fatal(err)
	}
	_, loose, _ := e.store.AddUser("loose", "")
	if code, _, _ := e.do(t, "GET", apiPrefix+"/vault", loose, ""); code != 403 {
		t.Fatalf("loose list = %d", code)
	}
}

// A user's phone, or a browser it signed in, manages the same room's vault as
// the user's web token; no device ever reaches root's vault.
func TestDeviceVaultIsOnlyARoomsVault(t *testing.T) {
	e, _, o := osUserEnv(t)
	if _, err := e.store.Enable("t"); err != nil {
		t.Fatal(err)
	}
	u, _, err := e.store.AddUser("example-room", "example-room")
	if err != nil {
		t.Fatal(err)
	}
	room := roomInstance(t, o, "example-room")
	_, userPhone, err := e.store.AddDevice(Identity{Role: RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID}, DeviceInfo{Name: "ThumPhone"})
	if err != nil {
		t.Fatal(err)
	}
	_, adminPhone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, body := e.do(t, "POST", apiPrefix+"/vault", userPhone, `{"name":"gh","provider":"github","purpose":"push code","value":"EXAMPLE_0123456789abcdef"}`); code != 200 {
		t.Fatalf("user phone add = %d %s", code, body)
	}
	if l, _ := room.svc.Vault(); len(l) != 1 {
		t.Fatalf("room vault = %v", l)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/vault", userPhone, ""); code != 200 {
		t.Fatalf("user phone list = %d", code)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/vault", adminPhone, ""); code != 403 {
		t.Fatalf("admin phone reached root's vault: %d", code)
	}
}
