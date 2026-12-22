package world

import (
	"net/http"
	"strings"
	"testing"
)

// A room's user and their phone read a review and compose a reply, but only
// the admin answers it: the decision never reaches the room.
func TestOnlyTheAdminDecidesAReview(t *testing.T) {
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
		if code, _, body := e.do(t, "POST", base+"decision", tok, `{"decision":"approve"}`); code != 403 || !strings.Contains(body, "AIAGENT_ADMIN_ONLY") {
			t.Errorf("user decision = %d %s, want 403 AIAGENT_ADMIN_ONLY", code, body)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("a refused decision reached the room: %v", seen)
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
