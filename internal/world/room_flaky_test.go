package world

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A room that answers its snapshot late once (its own `claude agents` can
// take up to 6 s, the main service waits 4) used to drop out of the admin's
// list for mateTTL, and a send to one of its sessions in that window was
// handled by the main service instead: "no open session". The room's last
// good list is kept for a while instead.
func TestASlowRoomKeepsItsSessionsRoutedToIt(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = e.store.AddUser("anna", "anna")
	var failing atomic.Bool
	var posts atomic.Int32
	instance(t, o, "anna", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{}}`))
			return
		}
		if failing.Load() {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[{"sessionId":"anna-job","live":false,"kind":"bg","agentState":"done"}]}}`))
	})
	if _, _, body := e.do(t, "GET", apiPrefix+"/snapshot", admin, ""); !strings.Contains(body, "anna-job") {
		t.Fatalf("admin's list: %s", body)
	}
	failing.Store(true)
	e.svc.mates.Lock()
	for k, v := range e.svc.mates.m {
		v.at = v.at.Add(-2 * mateTTL)
		e.svc.mates.m[k] = v
	}
	e.svc.mates.Unlock()
	if _, _, body := e.do(t, "GET", apiPrefix+"/snapshot", admin, ""); !strings.Contains(body, "anna-job") {
		t.Fatalf("the room left the admin's list after one failed read: %s", body)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions/anna-job/message", admin, `{"message":"hi"}`); code != 200 || posts.Load() != 1 {
		t.Fatalf("send = %d %s, room got %d", code, body, posts.Load())
	}
}
