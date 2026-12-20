package world

import (
	"strings"
	"testing"
)

// An admin's phone (and a browser signed in by it) may open a new agent
// session and a tracked job: the app's New session screen and the web
// composer's "New job (tracked)" call these. It can already type into any
// session, so this adds no power. A user's phone stays refused.
func TestAdminPhoneMayOpenSessionsAndJobs(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	_, adminPhone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	u, _, _ := e.store.AddUser("anna", "")
	_, userPhone, err := e.store.AddDevice(Identity{Role: RoleUser, Name: u.Name, OSUser: u.OSUser, UserID: u.ID}, DeviceInfo{Name: "AnnaPhone"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{
		{"/sessions", `{"workspace":"nope","provider":"claude","prompt":"hi"}`},
		{"/missions", `{"workspace":"nope","task":"hi","sendId":"s1"}`},
	} {
		code, _, raw := e.do(t, "POST", apiPrefix+r[0], adminPhone, r[1])
		if strings.Contains(raw, "AIAGENT_DEVICE_FORBIDDEN") {
			t.Errorf("admin phone POST %s = %d %s; the device gate refused it", r[0], code, raw)
		}
		if code, _, _ := e.do(t, "POST", apiPrefix+r[0], userPhone, r[1]); code != 403 {
			t.Errorf("user phone POST %s = %d, want 403", r[0], code)
		}
	}
}
