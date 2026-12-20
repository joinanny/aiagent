package world

import (
	"encoding/json"
	"testing"
	"time"
)

// A page loaded before an upgrade keeps running the old app.js until it is
// loaded again (example-aiagent-host, 2026-12-09: the owner's tab had not fetched
// app.js since before v1.28.1 went in, so its "+ Open session" form still
// had no rooms' workspaces). The page learns which version served it from
// /me, and which version is serving now from every hello of the live
// stream, which reconnects after the service restarts.
func TestMeAndHelloNameTheServingVersion(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	fastEvents(e)
	e.svc.setVersion("9.9.9")

	_, m, body := e.do(t, "GET", apiPrefix+"/me", admin, "")
	if d, _ := m["details"].(map[string]any); d == nil || d["version"] != "9.9.9" {
		t.Fatalf("/me = %s", body)
	}

	sc, code := openEvents(t, serveEnv(t, e.app), admin, nil)
	if code != 200 {
		t.Fatalf("open = %d", code)
	}
	var h struct{ Version string }
	if hello := sc.wait(t, "hello", "", 5*time.Second); json.Unmarshal([]byte(hello.data), &h) != nil || h.Version != "9.9.9" {
		t.Fatalf("hello = %q", hello.data)
	}
}

// Unset, the serving version is the release's.
func TestServingVersionDefaultsToTheRelease(t *testing.T) {
	if v := (&Service{}).version(); v != Version {
		t.Fatalf("version = %q, want %q", v, Version)
	}
}
