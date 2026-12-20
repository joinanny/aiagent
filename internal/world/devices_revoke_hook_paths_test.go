package world

import (
	"sort"
	"testing"
)

// R6 G-02: every path that ends device tokens tells OnDevicesRevoked, not only RevokeDevice.
func TestEveryTokenRevokingPathTellsTheDevicesHook(t *testing.T) {
	paths := []struct {
		name string
		act  func(t *testing.T, e *env, userID string)
		// wantAdmin: the admin's phone dies too
		wantAdmin bool
		wantUser  bool
	}{
		{"RevokeUser", func(t *testing.T, e *env, uid string) {
			if err := e.store.RevokeUser(uid); err != nil {
				t.Fatal(err)
			}
		}, false, true},
		{"ReissueUser", func(t *testing.T, e *env, uid string) {
			if _, _, err := e.store.ReissueUser(uid); err != nil {
				t.Fatal(err)
			}
		}, false, true},
		{"Enable rotates the admin token", func(t *testing.T, e *env, uid string) {
			if _, err := e.store.Enable("test"); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"Disable", func(t *testing.T, e *env, uid string) {
			if err := e.store.Disable("test"); err != nil {
				t.Fatal(err)
			}
		}, true, true},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			e := newEnv(t)
			e.svc.AllowSharedUsers = true
			admin, _ := e.store.Enable("test")
			u, utok, err := e.store.AddUser("bob", "")
			if err != nil {
				t.Fatal(err)
			}
			adminPhone := pairDevice(t, e, admin)
			userPhone := pairDevice(t, e, utok)
			aid, _ := e.store.Identify(adminPhone)
			uid, _ := e.store.Identify(userPhone)
			if aid.DeviceID == "" || uid.DeviceID == "" {
				t.Fatal("setup: no device ids")
			}
			var log revokeLog
			e.store.OnDevicesRevoked = log.hook
			p.act(t, e, u.ID)
			got := map[string]bool{}
			for _, run := range log.all() {
				for _, id := range run {
					got[id] = true
				}
			}
			want := []string{}
			if p.wantAdmin {
				want = append(want, aid.DeviceID)
			}
			if p.wantUser {
				want = append(want, uid.DeviceID)
			}
			sort.Strings(want)
			have := []string{}
			for id := range got {
				have = append(have, id)
			}
			sort.Strings(have)
			if len(have) != len(want) {
				t.Fatalf("hook ids = %v, want %v", have, want)
			}
			for i := range want {
				if have[i] != want[i] {
					t.Fatalf("hook ids = %v, want %v", have, want)
				}
			}
		})
	}
}

// A user with no phones: the hook is not called at all.
func TestTokenPathsWithoutDevicesDoNotCallTheHook(t *testing.T) {
	e := newEnv(t)
	_, _ = e.store.Enable("test")
	u, _, err := e.store.AddUser("bob", "")
	if err != nil {
		t.Fatal(err)
	}
	var log revokeLog
	e.store.OnDevicesRevoked = log.hook
	if _, _, err := e.store.ReissueUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RevokeUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.Disable("test"); err != nil {
		t.Fatal(err)
	}
	if n := len(log.all()); n != 0 {
		t.Fatalf("hook ran %d times with no devices: %v", n, log.all())
	}
}
