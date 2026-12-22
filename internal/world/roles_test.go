package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUserTokenLifecycleAndLimits(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("ทีมหนึ่ง", "")
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := e.store.Identify(user); !ok || id.Role != RoleUser || id.Name != "ทีมหนึ่ง" {
		t.Fatalf("identify = %+v %v", id, ok)
	}
	if e.store.VerifyToken(user) {
		t.Fatal("a user token passed as admin")
	}
	b, _ := os.ReadFile(e.store.path())
	if strings.Contains(string(b), user) {
		t.Fatal("token stored in plain text")
	}
	for _, p := range []struct{ m, path string }{
		{"GET", "/tokens"}, {"POST", "/tokens"}, {"POST", "/tokens/x/revoke"}, {"GET", "/accounts"}, {"GET", "/Accounts"}, {"GET", "/accounts/"},
		{"POST", "/accounts/claude/login"}, {"POST", "/clis/update"}, {"POST", "/policy"}, {"POST", "/codex/model"}, {"GET", "/TOKENS"},
		{"POST", "/sessions/abc/resume"}, {"POST", "/missions"}, {"GET", "/pm"}, {"GET", "/tasks"}, {"POST", "/pm/reset"}, {"POST", "/tasks/T-0001/delete"}, {"GET", "/sessions/%2561bc"},
		// a user reads a review but only the admin answers it
		{"POST", "/reviews/r20261221-000000-abcdef01/decision"},
	} {
		body := ""
		if p.m == "POST" {
			body = `{"name":"x"}`
		}
		if code, _, _ := e.do(t, p.m, apiPrefix+p.path, user, body); code != 403 {
			t.Errorf("user %s %s = %d, want 403", p.m, p.path, code)
		}
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/snapshot", user, ""); code != 200 {
		t.Errorf("user snapshot = %d", code)
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/tokens", admin, ""); code != 200 {
		t.Errorf("admin tokens = %d", code)
	}
	// rotating the admin token keeps users; revoking ends one at once
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.store.Identify(user); !ok {
		t.Fatal("rotation dropped the user")
	}
	if _, ok := e.store.Identify(admin); ok {
		t.Fatal("old admin token still works")
	}
	st, _ := e.store.Load()
	if err := e.store.RevokeUser(st.Users[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.store.Identify(user); ok {
		t.Fatal("revoked token still works")
	}
}

func TestProtectedSessionIsOnlyListedToUsers(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("a", "")
	if err != nil {
		t.Fatal(err)
	}
	const id = "0a1b2c3d-0000-4000-8000-00000000abcd"
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+id+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{id, strings.ToUpper(id), id[:8], "%30" + id[1:], id + "%20"} {
		for _, r := range []struct{ m, tail string }{{"GET", ""}, {"GET", "/messages"}, {"GET", "/suggest"}, {"POST", "/message"}, {"POST", "/model"}, {"POST", "/stop"}} {
			body := ""
			if r.m == "POST" {
				body = `{"message":"hi"}`
			}
			if code, _, _ := e.do(t, r.m, apiPrefix+"/sessions/"+p+r.tail, user, body); code != 403 {
				t.Errorf("user %s %s%s = %d, want 403", r.m, p, r.tail, code)
			}
		}
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/sessions/"+id+"/messages", admin, ""); code == 403 {
		t.Error("admin was refused")
	}

	svc := &Service{Store: e.store, Collector: e.col}
	now := time.Now()
	snap := Snapshot{
		Sessions: []Session{{SessionID: id, DisplayName: "SECRET name", Title: "SECRET", Cwd: "/SECRET", LastTool: "SECRET", Model: "SECRET", Doing: &JobDoing{Detail: "SECRET"}, Live: true, StartedAt: &now}, {SessionID: "other", Title: "open"}},
		Pending:  []Pending{{SessionID: id, Message: "SECRET"}},
	}
	b, _ := json.Marshal(svc.forRole(Identity{Role: RoleUser}, snap))
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("leaked to a user: %s", b)
	}
	if !strings.Contains(string(b), id) || !strings.Contains(string(b), "open") {
		t.Fatalf("a session went missing: %s", b)
	}
	b, _ = json.Marshal(svc.forRole(Identity{Role: RoleAdmin}, snap))
	if !strings.Contains(string(b), "SECRET") {
		t.Fatal("admin lost the text")
	}

	// an unreadable list protects everything
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !svc.protectionsFor(nil).covers("other") {
		t.Fatal("a corrupt list must fail closed")
	}
}

func TestProtectedWorkspaceTakesNoWork(t *testing.T) {
	e := newEnv(t)
	e.col.Workspaces = []workspaceEntry{{name: "admin", session: "admin", dir: "/x", provider: "claude", protected: true}}
	if _, err := e.col.Mission(context.Background(), "admin", "do it"); err == nil {
		t.Error("a mission reached the admin workspace")
	}
	if _, err := pickWorkspace(e.col.Workspaces, "claude", nil, func(workspaceEntry) bool { return true }); err == nil {
		t.Error("routing picked the admin workspace")
	}
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	_, user, _ := e.store.AddUser("a", "")
	if code, _, _ := e.do(t, "POST", apiPrefix+"/messages", user, `{"workspace":"admin","message":"hi"}`); code != 403 {
		t.Errorf("user message to the admin workspace = %d", code)
	}
	// a session seen there stays protected after it ends
	svc := &Service{Store: e.store, Collector: e.col}
	svc.protectionsFor([]Session{{SessionID: "abcd1234", DispatchVia: "admin"}})
	if !svc.protectionsFor(nil).covers("abcd1234") {
		t.Error("protection was forgotten")
	}
}

// On a single host a user token must not type into a workspace whose live
// session is protected, even when the workspace itself is not: the guard's
// list is checked by the session behind the workspace, not by its name.
func TestUserCannotMessageAPinnedSessionByWorkspaceName(t *testing.T) {
	e := newEnv(t)
	fakeProc(t, e.proc, "900", "1")
	fakeProcPPID(t, e.proc, "4242", "777", "900")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "4242.json"), `{"pid":4242,"sessionId":"pinned-sess","cwd":"/home/dev/api","procStart":"777","status":"idle"}`)
	e.runner.sessions = "api\t1\n"
	e.runner.panes = "api\tagent\t1\tclaude\t900\n"
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("a", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["pinned-sess"],"pinned":["pinned-sess"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"workspace":"api","message":"hi"}`
	if code, m, _ := e.do(t, "POST", apiPrefix+"/messages", user, body); code != 403 {
		t.Fatalf("user message to a pinned session = %d %v, want 403", code, m)
	}
	if code, m, _ := e.do(t, "POST", apiPrefix+"/messages", admin, body); code == 403 {
		t.Fatalf("admin was refused: %v", m)
	}
}

func TestWorkspacesShareOneTmuxSession(t *testing.T) {
	p := filepath.Join(t.TempDir(), "w.json")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"workspaces":[{"name":"a","tmuxSession":"core","tmuxWindow":"a","dir":"/a"},{"name":"b","tmuxSession":"core","tmuxWindow":"b","dir":"/b"},{"name":"c","tmuxSession":"c","dir":"/c"}]}`)
	ws, err := LoadWorkspaces(p)
	if err != nil || ws[0].session != "core:a" || ws[1].session != "core:b" || ws[2].session != "c" {
		t.Fatalf("%v %+v", err, ws)
	}
	write(`{"workspaces":[{"name":"a","tmuxSession":"core:x","dir":"/a"}]}`)
	if _, err := LoadWorkspaces(p); err == nil {
		t.Fatal("a ':' in a tmux name was accepted")
	}
}

func TestReissueReplacesAUsersTokenAndKeepsTheRoom(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true // a user identity is minted here; the escape hatch keeps the test on that path
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	u, old, _ := e.store.AddUser("anna", "")
	if code, _, _ := e.do(t, "POST", apiPrefix+"/tokens/"+u.ID+"/reissue", old, `{}`); code != 403 {
		t.Fatalf("a user reissued a token: %d", code)
	}
	code, m, _ := e.do(t, "POST", apiPrefix+"/tokens/"+u.ID+"/reissue", admin, `{}`)
	fresh, _ := m["details"].(map[string]any)["token"].(string)
	if code != 200 || fresh == "" || fresh == old {
		t.Fatalf("reissue = %d %v", code, m)
	}
	if _, ok := e.store.Identify(old); ok {
		t.Error("the old token still works")
	}
	if id, ok := e.store.Identify(fresh); !ok || id.Name != "anna" || id.Role != RoleUser {
		t.Errorf("the new token = %+v %v", id, ok)
	}
	if st, _ := e.store.Load(); len(st.Users) != 1 || st.Users[0].ID != u.ID {
		t.Errorf("the entry changed: %+v", st.Users)
	}
	if _, _, err := e.store.ReissueUser("nope"); err == nil {
		t.Error("an unknown id was reissued")
	}
}
