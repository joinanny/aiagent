package world

import (
	"net/http"
	"strings"
	"testing"
)

// A room's user and their phone answer their own room's reviews (owner,
// 2026-12-23: work stood still waiting for the admin), and only those.
func TestARoomsUserDecidesItsOwnReviews(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("room-a", "room-a")
	if err != nil {
		t.Fatal(err)
	}
	who, _ := e.store.Identify(user)
	_, userPhone, err := e.store.AddDevice(who, DeviceInfo{Name: "UserPhone"})
	if err != nil {
		t.Fatal(err)
	}
	_, adminPhone, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	instance(t, o, "room-a", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{}}`))
	})
	const base = apiPrefix + "/reviews/r20261221-000000-abcdef01/"
	for _, tok := range []string{user, userPhone} {
		if code, _, body := e.do(t, "POST", base+"decision", tok, `{"decision":"approve"}`); code != 200 {
			t.Errorf("user decision = %d %s, want 200", code, body)
		}
	}
	if n := strings.Count(strings.Join(seen, "\n"), "/decision"); n != 2 {
		t.Fatalf("the room got %d decisions: %v", n, seen)
	}
	// a user of another room answers nothing here: it goes to that room
	if _, other, err := e.store.AddUser("room-b", "room-b"); err != nil {
		t.Fatal(err)
	} else if code, _, _ := e.do(t, "POST", base+"decision", other, `{"decision":"approve"}`); code == 200 {
		t.Error("another room's user answered it")
	}
	for _, tok := range []string{user, userPhone} {
		for _, tail := range []string{"view", "compose"} {
			if code, _, body := e.do(t, "POST", base+tail, tok, `{}`); code != 200 {
				t.Errorf("user %s = %d %s, want 200", tail, code, body)
			}
		}
	}
	for _, tok := range []string{admin, adminPhone} {
		if code, _, body := e.do(t, "POST", base+"decision", tok, `{}`); code == 403 {
			t.Errorf("admin decision refused: %s", body)
		}
	}
}
