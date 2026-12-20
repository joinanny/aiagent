package world

import (
	"sync"
	"testing"
	"time"
)

type revokeLog struct {
	mu   sync.Mutex
	runs [][]string
}

func (l *revokeLog) hook(ids []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runs = append(l.runs, append([]string(nil), ids...))
}

func (l *revokeLog) all() [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]string(nil), l.runs...)
}

// A4: the relay layer learns of every device the revoke path removed, the phone and the browsers it signed in.
func TestRevokeDeviceTellsTheHookWhichDevicesWentAndItRunsAfterTheWrite(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	phone := pairDevice(t, e, admin)
	l := startLogin(t, e, "198.51.100.7")
	if code, body := approveLogin(t, e, l, phone); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	_, _, browser := pollLogin(t, e, l, l.Nonce, "198.51.100.7")
	pid, _ := e.store.Identify(phone)
	bid, _ := e.store.Identify(browser)
	if pid.DeviceID == "" || bid.DeviceID == "" {
		t.Fatal("setup: devices have no ids")
	}

	var log revokeLog
	var stillValid, deadlocked bool
	e.store.OnDevicesRevoked = func(ids []string) {
		log.hook(ids)
		// the state is already written, and the store's own lock is free again
		_, stillValid = e.store.Identify(phone)
		done := make(chan struct{})
		go func() { _, _, _ = e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "Next"}); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			deadlocked = true
		}
	}
	if err := e.store.RevokeDevice(Identity{Role: RoleAdmin}, pid.DeviceID); err != nil {
		t.Fatal(err)
	}
	runs := log.all()
	if len(runs) != 1 {
		t.Fatalf("hook runs = %v, want one", runs)
	}
	got := map[string]bool{}
	for _, id := range runs[0] {
		got[id] = true
	}
	if !got[pid.DeviceID] || !got[bid.DeviceID] || len(got) != 2 {
		t.Fatalf("hook ids = %v, want the phone %s and its browser %s", runs[0], pid.DeviceID, bid.DeviceID)
	}
	if stillValid || deadlocked {
		t.Fatal("the hook ran before the write or under the store lock")
	}
}

func TestRevokeDeviceHookNotCalledWhenNothingWasRevoked(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	phone := pairDevice(t, e, admin)
	pid, _ := e.store.Identify(phone)
	var log revokeLog
	e.store.OnDevicesRevoked = log.hook
	if err := e.store.RevokeDevice(Identity{Role: RoleAdmin}, "ffffffffffff"); err == nil {
		t.Fatal("revoking an unknown device succeeded")
	}
	// a user may not revoke the admin's phone: out of scope, nothing happens, no hook
	if err := e.store.RevokeDevice(Identity{Role: RoleUser, UserID: "someone"}, pid.DeviceID); err == nil {
		t.Fatal("out-of-scope revoke succeeded")
	}
	if n := len(log.all()); n != 0 {
		t.Fatalf("hook ran %d times for refused revokes", n)
	}
}

func TestRevokeOverHTTPCallsTheHook(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	phone := pairDevice(t, e, admin)
	pid, _ := e.store.Identify(phone)
	var log revokeLog
	e.store.OnDevicesRevoked = log.hook
	if code, _, body := e.do(t, "POST", "/aiagent/api/connect/devices/"+pid.DeviceID+"/revoke", admin, ""); code != 200 {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if runs := log.all(); len(runs) != 1 || len(runs[0]) != 1 || runs[0][0] != pid.DeviceID {
		t.Fatalf("hook runs = %v", runs)
	}
	// a Store with no hook (every existing caller) is unchanged
	e2 := newEnv(t)
	admin2, _ := e2.store.Enable("test")
	p2 := pairDevice(t, e2, admin2)
	id2, _ := e2.store.Identify(p2)
	if err := e2.store.RevokeDevice(Identity{Role: RoleAdmin}, id2.DeviceID); err != nil {
		t.Fatal(err)
	}
}
