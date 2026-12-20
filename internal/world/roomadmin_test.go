package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// roomAdminEnv is an --os-users service with room duties, the root admin's
// token, and two rooms: boss (duty admin) and dev (duty frontend).
func roomAdminEnv(t *testing.T) (e *env, root, boss, dev string, bossID, devID string) {
	t.Helper()
	e, _, _ = osUserEnv(t)
	e.svc.Duties = &RoomDuties{Path: filepath.Join(t.TempDir(), "room-duties.conf")}
	root, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name, duty string) (string, string) {
		e.svc.lastWrite = e.svc.lastWrite.Add(-writeSpacing)
		code, m, body := e.do(t, "POST", apiPrefix+"/tokens", root, `{"name":"`+name+`","duty":"`+duty+`"}`)
		if code != 200 {
			t.Fatalf("create %s = %d %s", name, code, body)
		}
		d := m["details"].(map[string]any)
		return d["token"].(string), d["id"].(string)
	}
	boss, bossID = mk("boss", DutyAdmin)
	dev, devID = mk("vibe", DutyFrontend)
	return e, root, boss, dev, bossID, devID
}

// next lets the next write through: the root admin's spacing and each account's.
func next(e *env) { e.svc.lastWrite = e.svc.lastWrite.Add(-writeSpacing); e.svc.userWrites = nil }

// A token whose room has the admin duty may do what the admin does, but it
// stays its own account: its room, its id, its name.
func TestAdminDutyTokenIsAnAdminWithItsOwnAccount(t *testing.T) {
	e, _, boss, dev, bossID, _ := roomAdminEnv(t)
	id, ok := e.store.Identify(boss)
	if !ok || id.Role != RoleAdmin || id.UserID != bossID || id.OSUser != "boss" || id.Name != "boss" || !id.RoomAdmin() {
		t.Fatalf("boss = %+v %v", id, ok)
	}
	if id, _ := e.store.Identify(dev); id.Role != RoleUser || id.RoomAdmin() {
		t.Fatalf("dev = %+v", id)
	}
	// admin routes: the token list, making a token
	if code, _, body := e.do(t, "GET", apiPrefix+"/tokens", boss, ""); code != 200 {
		t.Fatalf("boss lists tokens: %d %s", code, body)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/tokens", dev, ""); code != 403 {
		t.Fatalf("dev lists tokens: %d", code)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/tokens", boss, `{"name":"qa","duty":"tester"}`); code != 200 {
		t.Fatalf("boss makes a token: %d %s", code, body)
	}
	// the audit log names the person, not "the admin token"
	b, _ := os.ReadFile(e.auditFP)
	if !strings.Contains(string(b), "aiagent-admin:boss@") {
		t.Fatalf("audit subject: %s", b)
	}
}

// The duty is read from the root-owned duties file at every request: taking
// it away ends the admin powers at once, phones included.
func TestAdminDutyEndsWithTheDuty(t *testing.T) {
	e, root, boss, _, bossID, _ := roomAdminEnv(t)
	phone := pairDevice(t, e, boss)
	if id, _ := e.store.Identify(phone); id.Role != RoleAdmin || id.UserID != bossID {
		t.Fatalf("boss's phone = %+v", id)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/tokens/"+bossID+"/duty", root, `{"duty":"tester"}`); code != 200 {
		t.Fatalf("demote = %d %s", code, body)
	}
	for _, tok := range []string{boss, phone} {
		if id, _ := e.store.Identify(tok); id.Role != RoleUser || id.UserID != bossID {
			t.Fatalf("after demotion = %+v", id)
		}
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/tokens", boss, ""); code != 403 {
		t.Fatalf("demoted boss lists tokens: %d", code)
	}
}

// A stale "admin" line left for a room name (a removal that could not clear
// it, or a hand edit) is not inherited by a new token of that name.
func TestNewTokenDoesNotInheritAStaleAdminDuty(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	if err := e.svc.Duties.Set("later", DutyAdmin); err != nil {
		t.Fatal(err)
	}
	next(e)
	code, m, body := e.do(t, "POST", apiPrefix+"/tokens", root, `{"name":"later"}`)
	if code != 200 {
		t.Fatalf("create = %d %s", code, body)
	}
	tok := m["details"].(map[string]any)["token"].(string)
	if id, _ := e.store.Identify(tok); id.Role != RoleUser {
		t.Fatalf("new token inherited the duty: %+v", id)
	}
}

// What stays the root admin's alone: its own duty, and its phones.
func TestAdminDutyCannotLockOutTheRootAdmin(t *testing.T) {
	e, root, boss, _, _, _ := roomAdminEnv(t)
	rootPhone := pairDevice(t, e, root)
	rootPhoneID, _ := e.store.Identify(rootPhone)
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/tokens/self/duty", boss, `{"duty":"tester"}`); code == 200 {
		t.Fatal("boss changed the root admin's duty")
	}
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/connect/devices/"+rootPhoneID.DeviceID+"/revoke", boss, ""); code != 404 {
		t.Fatalf("boss revoked the root admin's phone: %d", code)
	}
	if _, ok := e.store.Identify(rootPhone); !ok {
		t.Fatal("the root admin's phone was ended")
	}
	if id, ok := e.store.Identify(root); !ok || id.Role != RoleAdmin || id.UserID != "" {
		t.Fatalf("root = %+v %v", id, ok)
	}
}

// Phones: an admin-duty account lists its own by default and every user's
// with scope=all, never the root admin's; it may revoke any user's phone.
func TestAdminDutyPhonesAreScopedForListingButManagedAsAdmin(t *testing.T) {
	e, root, boss, dev, _, _ := roomAdminEnv(t)
	pairDevice(t, e, root)
	bossPhone := pairDevice(t, e, boss)
	devPhone := pairDevice(t, e, dev)
	devPhoneID, _ := e.store.Identify(devPhone)

	_, rows := listDevices(t, e, boss)
	if len(rows) != 1 || rows[0].Owner != "boss" {
		t.Fatalf("boss's own list: %+v", rows)
	}
	_, rows = listDevices(t, e, bossPhone)
	if len(rows) != 1 || !rows[0].Current {
		t.Fatalf("boss's phone list: %+v", rows)
	}
	code, _, body := e.do(t, "GET", apiPrefix+"/connect/devices?scope=all", boss, "")
	if code != 200 || !strings.Contains(body, `"owner":"vibe"`) || !strings.Contains(body, `"owner":"boss"`) || strings.Contains(body, `"owner":"admin"`) {
		t.Fatalf("boss's all list: %d %s", code, body)
	}
	// the root admin still sees every phone
	if _, rows := listDevices(t, e, root); len(rows) != 3 {
		t.Fatalf("root sees %+v", rows)
	}
	// a plain user cannot widen the scope
	if _, _, body := e.do(t, "GET", apiPrefix+"/connect/devices?scope=all", dev, ""); strings.Contains(body, `"owner":"boss"`) {
		t.Fatalf("dev widened the list: %s", body)
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/connect/devices/"+devPhoneID.DeviceID+"/revoke", boss, ""); code != 200 {
		t.Fatalf("boss revokes dev's phone: %d %s", code, body)
	}
	if _, ok := e.store.Identify(devPhone); ok {
		t.Fatal("dev's phone still works")
	}
}

// Its own profile and limits: photo faces and rate limits are keyed by the
// account, not shared with the root admin.
func TestAdminDutyKeepsItsOwnProfileAndLimits(t *testing.T) {
	e, root, boss, _, bossID, _ := roomAdminEnv(t)
	rid, _ := e.store.Identify(root)
	bid, _ := e.store.Identify(boss)
	rk, _ := faceOwner(rid)
	bk, ok := faceOwner(bid)
	if !ok || bk != bossID || bk == rk {
		t.Fatalf("face keys root=%q boss=%q", rk, bk)
	}
	if userKey(bid) == userKey(rid) {
		t.Fatal("boss shares the root admin's rate limits")
	}
}
