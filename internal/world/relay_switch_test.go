package world

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// The per-host relay switch (docs/V6_RELAY_QUOTA.md): off by default, admin only, never over the relay,
// every change audited, and the status carries no secret and no tier.

type fakeLink struct{ st RelayLinkStatus }

func (f fakeLink) Status() RelayLinkStatus { return f.st }

func rsCall(t *testing.T, e *env, method, path, token, body string, hdr ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/aiagent/api"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestRelaySwitchDefaultsOffAndShowsInPolicy(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	if e.svc.RelayEnabled() {
		t.Fatal("the relay switch must default to off")
	}
	code, body := rsCall(t, e, "GET", "/relay/status", admin, "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var a struct {
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	if a.Details["enabled"] != false || a.Details["available"] != false || a.Details["connected"] != false || a.Details["bound"] != false {
		t.Fatalf("status %v", a.Details)
	}
	for _, k := range []string{"tier", "token", "key", "serverId"} {
		if _, ok := a.Details[k]; ok {
			t.Fatalf("status leaks %q: %v", k, a.Details)
		}
	}
	if _, body := rsCall(t, e, "GET", "/policy", admin, ""); !strings.Contains(body, `"useRelay":false`) {
		t.Fatalf("policy does not show the switch: %s", body)
	}
}

func TestRelaySwitchEnableDisableIsAuditedAndPersisted(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.RelayLink = fakeLink{RelayLinkStatus{Connected: true, Bound: true, MinutesToday: 12, BytesThisMonth: 3456}}
	if code, body := rsCall(t, e, "POST", "/relay/enable", admin, `{"enabled":true}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if !e.svc.RelayEnabled() {
		t.Fatal("not on after enable")
	}
	_, body := rsCall(t, e, "GET", "/relay/status", admin, "")
	for _, want := range []string{`"enabled":true`, `"available":true`, `"connected":true`, `"bound":true`, `"minutesToday":12`, `"bytesThisMonth":3456`} {
		if !strings.Contains(body, want) {
			t.Fatalf("status lacks %s: %s", want, body)
		}
	}
	// the state dir's policy.json holds it, so a restart keeps it
	e2 := NewService(e.store, e.col, e.svc.Auditor)
	if !e2.RelayEnabled() {
		t.Fatal("not persisted")
	}
	resetWrite(e.svc)
	if code, body := rsCall(t, e, "POST", "/relay/enable", admin, `{"enabled":false}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if e.svc.RelayEnabled() {
		t.Fatal("still on after disable")
	}
	log, _ := os.ReadFile(e.auditFP)
	if n := strings.Count(string(log), `"rpc":"aiagent.relayEnable"`); n != 4 { // intent + result, twice
		t.Fatalf("audit records: %d\n%s", n, log)
	}
}

func TestRelaySwitchRefusals(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	nok, _, _ := e.store.AddUser("som", "")
	_, userPhone, _ := e.store.AddDevice(Identity{Role: RoleUser, Name: nok.Name, OSUser: nok.OSUser, UserID: nok.ID}, DeviceInfo{Name: "up"})
	for name, tok := range map[string]string{"none": "", "wrong": "nope"} {
		if code, _ := rsCall(t, e, "POST", "/relay/enable", tok, `{"enabled":true}`); code != 401 {
			t.Fatalf("%s token: %d", name, code)
		}
	}
	for name, tok := range map[string]string{"user": user, "user's phone": userPhone} {
		if code, body := rsCall(t, e, "POST", "/relay/enable", tok, `{"enabled":true}`); code != 403 {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		if code, _ := rsCall(t, e, "GET", "/relay/status", tok, ""); code != 403 {
			t.Fatalf("%s status: %d", name, code)
		}
	}
	// the admin's own token, but the request came through the relay bridge: refused, nothing changes
	if code, body := rsCall(t, e, "POST", "/relay/enable", admin, `{"enabled":true}`, ViaRelayHeader, "1"); code != 403 {
		t.Fatalf("relay-marked: %d %s", code, body)
	}
	if code, _ := rsCall(t, e, "GET", "/relay/status", admin, "", ViaRelayHeader, "1"); code != 403 {
		t.Fatalf("relay-marked status: %d", code)
	}
	if e.svc.RelayEnabled() {
		t.Fatal("a refused request switched the relay on")
	}
	for _, b := range []string{``, `{}`, `{"enabled":"yes"}`, `nope`} {
		if code, _ := rsCall(t, e, "POST", "/relay/enable", admin, b); code != 400 {
			t.Fatalf("body %q: %d", b, code)
		}
		resetWrite(e.svc)
	}
}

// resetWrite lets the next write through the one-a-second spacing.
func resetWrite(s *Service) {
	s.mu.Lock()
	s.lastWrite = time.Time{}
	s.mu.Unlock()
}
