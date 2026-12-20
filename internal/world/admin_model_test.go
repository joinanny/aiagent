package world

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAdminSnapshotKeepsProtectedSessionsVisibleAndUnblockedOnMobile(t *testing.T) {
	e, _, o := osUserEnv(t)
	e.svc.Duties = &RoomDuties{Path: filepath.Join(t.TempDir(), "room-duties.conf")}
	adminDir := filepath.Join(t.TempDir(), "admin-ws")
	if err := os.MkdirAll(adminDir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = []workspaceEntry{
		{name: "admin", session: "admin", dir: adminDir, provider: "claude", model: "opus", protected: true},
	}

	adminTok, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, adminPhoneTok, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "AdminPhone"})
	if err != nil {
		t.Fatal(err)
	}
	_, tiewTok, err := e.store.AddUser("tiew", "tiew")
	if err != nil {
		t.Fatal(err)
	}
	lewUser, lewTok, err := e.store.AddUser("lew", "lew")
	if err != nil {
		t.Fatal(err)
	}
	_, lewPhoneTok, err := e.store.AddDevice(Identity{Role: RoleUser, Name: lewUser.Name, OSUser: lewUser.OSUser, UserID: lewUser.ID}, DeviceInfo{Name: "LewPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Duties.Set("tiew", DutyAdmin); err != nil {
		t.Fatal(err)
	}

	// Simulate an interactive protected session on the admin's own host (not in
	// agcmd tmux, so MessageBlocked != "" — the exact case mobile/push used to
	// hide when Protected was also set true for RoleAdmin).
	const ownID = "0a1b2c3d-1111-4000-8000-00000000aaaa"
	fakeProc(t, e.proc, "4242", "999")
	nowStr := e.now.UTC().Format(time.RFC3339)
	reg := filepath.Join(e.home, ".claude", "sessions", "4242.json")
	writeFile(t, reg, `{"pid":4242,"sessionId":"`+ownID+`","cwd":"`+adminDir+`","startedAt":1762251600000,"kind":"interactive","status":"idle"}`)
	slug := "-" + strings.ReplaceAll(strings.TrimPrefix(adminDir, "/"), "/", "-")
	trPath := filepath.Join(e.home, ".claude", "projects", slug, ownID+".jsonl")
	writeFile(t, trPath, strings.Join([]string{
		`{"type":"user","timestamp":"` + nowStr + `","sessionId":"` + ownID + `","cwd":"` + adminDir + `","message":{"role":"user","content":"check status"}}`,
		`{"type":"assistant","timestamp":"` + nowStr + `","sessionId":"` + ownID + `","cwd":"` + adminDir + `","message":{"role":"assistant","model":"claude-opus-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"all clear"}]}}`,
	}, "\n")+"\n")
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{"sessions":["`+ownID+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	serveRoom := func(sessions string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":` + sessions + `}}`))
		}
	}
	instance(t, o, "tiew", serveRoom(`[{"sessionId":"tiew-admin-1","runtimeType":"claudeCode","providerId":"anthropic","displayName":"Tiew Admin","status":"idle","live":true,"model":"claude-sonnet-4-6"}]`))
	instance(t, o, "lew", serveRoom(`[{"sessionId":"lew-dev-1","runtimeType":"codexCli","providerId":"openai","displayName":"Lew Dev","status":"running","live":true,"model":"gpt-5.3-codex"}]`))
	e.svc.syncAdminList(context.Background())

	readSessions := func(tok string) map[string]Session {
		t.Helper()
		code, _, raw := e.do(t, "GET", apiPrefix+"/snapshot", tok, "")
		if code != 200 {
			t.Fatalf("GET /snapshot = %d %s", code, raw)
		}
		var env struct {
			Details Snapshot `json:"details"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("unmarshal snapshot: %v", err)
		}
		m := map[string]Session{}
		for _, s := range env.Details.Sessions {
			m[s.SessionID] = s
		}
		return m
	}

	// Both the admin web token and a paired admin phone token see own + all room
	// sessions, and Protected is false so mobile/push never treat an interactive
	// admin session (MessageBlocked != "") as user-hidden.
	for label, tok := range map[string]string{"adminWeb": adminTok, "adminPhone": adminPhoneTok} {
		got := readSessions(tok)
		for _, wantID := range []string{ownID, "tiew-admin-1", "lew-dev-1"} {
			if _, ok := got[wantID]; !ok {
				t.Fatalf("%s missing session %s; got %v", label, wantID, got)
			}
		}
		own := got[ownID]
		if own.Protected {
			t.Fatalf("%s: own session has Protected=true (MessageBlocked=%q), which hides it on mobile", label, own.MessageBlocked)
		}
		if own.MessageBlocked == "" {
			t.Fatalf("%s: expected interactive non-tmux session to have MessageBlocked set", label)
		}
		if own.Role != DutyAdmin {
			t.Fatalf("%s: own session Role = %q, want %q", label, own.Role, DutyAdmin)
		}
		if got["tiew-admin-1"].Model != "claude-sonnet-4-6" || got["lew-dev-1"].Model != "gpt-5.3-codex" {
			t.Fatalf("%s: room session models lost: tiew=%q lew=%q", label, got["tiew-admin-1"].Model, got["lew-dev-1"].Model)
		}
	}

	// Push items for the admin include finished turns / prompts on that session.
	adminSnap := e.svc.snapshotFor(context.Background(), Identity{Role: RoleAdmin, DeviceID: "001122334455"})
	items := pushItems(adminSnap, nil)
	if !slices.ContainsFunc(items, func(it PushItem) bool { return it.Ref == ownID }) {
		t.Fatalf("pushItems dropped admin's own interactive session: %+v", items)
	}

	// User token (and paired user phone) stays scoped: lew sees its own session,
	// sees the main admin session only as Protected=true with stripped fields,
	// and never sees tiew's admin-duty room session.
	_ = tiewTok
	for label, tok := range map[string]string{"lewWeb": lewTok, "lewPhone": lewPhoneTok} {
		got := readSessions(tok)
		if _, ok := got["lew-dev-1"]; !ok {
			t.Fatalf("%s missing own session", label)
		}
		if _, ok := got["tiew-admin-1"]; ok {
			t.Fatalf("%s saw admin-duty room session tiew-admin-1", label)
		}
		stub, ok := got[ownID]
		if !ok || !stub.Protected || stub.DisplayName != RoleAdmin || stub.Model != "" || stub.Cwd != "" {
			t.Fatalf("%s protected stub = %+v (present=%v)", label, stub, ok)
		}
	}

	// Even if protected.json is corrupt, the admin still sees both own and room
	// sessions while users fail closed.
	if err := os.WriteFile(filepath.Join(e.store.dir, protectedFile), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.svc.mates.Lock()
	e.svc.mates.m = nil
	e.svc.mates.Unlock()

	gotAdmin := readSessions(adminPhoneTok)
	for _, wantID := range []string{ownID, "tiew-admin-1", "lew-dev-1"} {
		if _, ok := gotAdmin[wantID]; !ok {
			t.Fatalf("corrupt protected.json hid %s from admin phone: %v", wantID, gotAdmin)
		}
	}
	if gotAdmin[ownID].Protected {
		t.Fatalf("corrupt protected.json marked admin session Protected=true for admin")
	}
	gotLew := readSessions(lewTok)
	if _, ok := gotLew["tiew-admin-1"]; ok {
		t.Fatalf("corrupt protected.json leaked teammate room to user")
	}
}

func TestMainAgentModelAndSessionModelRoundTrip(t *testing.T) {
	// 1) workspaces.json "model" field validation and round-trip.
	wsFile := filepath.Join(t.TempDir(), "workspaces.json")
	writeWS := func(raw string) ([]workspaceEntry, error) {
		if err := os.WriteFile(wsFile, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadWorkspaces(wsFile)
	}
	ws, err := writeWS(`{"workspaces":[
		{"name":"pm","tmuxSession":"pm","dir":"/tmp/pm","provider":"claude","model":"opus"},
		{"name":"cx","tmuxSession":"cx","dir":"/tmp/cx","provider":"codex","model":"gpt-5.3-codex"},
		{"name":"ag","tmuxSession":"ag","dir":"/tmp/ag","provider":"gemini","model":"gemini-2.5-pro"}
	]}`)
	if err != nil || len(ws) != 3 || ws[0].model != "opus" || ws[1].model != "gpt-5.3-codex" || ws[2].model != "gemini-2.5-pro" {
		t.Fatalf("LoadWorkspaces = %+v, err=%v", ws, err)
	}
	for _, bad := range []string{"-flag", "--model=x", "has space", "semi;colon"} {
		if _, err := writeWS(`{"workspaces":[{"name":"a","tmuxSession":"a","dir":"/tmp/a","model":"` + bad + `"}]}`); err == nil {
			t.Fatalf("LoadWorkspaces accepted invalid model %q", bad)
		}
	}

	// 2) Policy "model" round-trip via POST /policy/model and GET /policy, plus
	// role/device enforcement.
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Sleep = func(time.Duration) {}
	e.col.Runner = hybridRunner{e.runner}

	repo := initTestGitRepo(t)
	wsConfigured := filepath.Join(t.TempDir(), "ws-configured")
	if err := os.MkdirAll(wsConfigured, 0o755); err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = []workspaceEntry{
		{name: "main", session: "main", dir: repo, provider: "claude"},
		{name: "custom", session: "custom", dir: wsConfigured, provider: "claude", model: "claude-sonnet-4-6"},
	}

	adminTok, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, userTok, err := e.store.AddUser("bob", "")
	if err != nil {
		t.Fatal(err)
	}
	_, phoneTok, err := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "Phone"})
	if err != nil {
		t.Fatal(err)
	}

	// Non-admin and paired phone cannot mutate /policy/model.
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/model", userTok, `{"model":"opus"}`); code != 403 {
		t.Fatalf("user POST /policy/model = %d, want 403", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/model", phoneTok, `{"model":"opus"}`); code != 403 {
		t.Fatalf("phone POST /policy/model = %d, want 403", code)
	}

	// Invalid model names rejected with 400.
	for _, bad := range []string{"--evil", "bad model"} {
		e.svc.lastWrite = time.Time{}
		if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/model", adminTok, `{"model":"`+bad+`"}`); code != 400 {
			t.Fatalf("admin POST /policy/model(%q) = %d, want 400", bad, code)
		}
	}

	// Claude full id and alias both round-trip in policy.json under "model" and
	// "defaults.claudeAdmin".
	for _, want := range []string{"claude-sonnet-5-5", "sonnet"} {
		e.svc.lastWrite = time.Time{}
		code, _, raw := e.do(t, "POST", apiPrefix+"/policy/model", adminTok, `{"model":"  `+want+`  "}`)
		if code != 200 {
			t.Fatalf("POST /policy/model(%q) = %d %s", want, code, raw)
		}
		disk, err := os.ReadFile(filepath.Join(e.store.dir, "policy.json"))
		if err != nil || !strings.Contains(string(disk), `"model": "`+want+`"`) {
			t.Fatalf("policy.json missing camelCase model=%q: %s (err=%v)", want, disk, err)
		}
		code, m, raw := e.do(t, "GET", apiPrefix+"/policy", adminTok, "")
		if code != 200 {
			t.Fatalf("GET /policy = %d %s", code, raw)
		}
		pol := m["details"].(map[string]any)["policy"].(map[string]any)
		if pol["model"] != want {
			t.Fatalf("GET /policy model = %v, want %q", pol["model"], want)
		}
	}

	// 3) CreateSession inherits policy.model ("sonnet"), passes --model sonnet to
	// claude, persists "model" in managed-sessions.json, and exposes "model" on
	// both workspaces[] and sessions[] in GET /snapshot.
	e.svc.lastWrite = time.Time{}
	code, m, raw := e.do(t, "POST", apiPrefix+"/sessions", adminTok, `{"workspace":"main","provider":"claude","worktree":false,"name":"pm-main"}`)
	if code != 200 {
		t.Fatalf("POST /sessions = %d %s", code, raw)
	}
	det := m["details"].(map[string]any)
	if det["model"] != "sonnet" {
		t.Fatalf("CreateSession result model = %v, want sonnet", det["model"])
	}
	tmuxName := det["tmuxSession"].(string)
	sessID := det["sessionId"].(string)

	var newSessArgs []string
	for _, c := range e.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" {
			newSessArgs = c
		}
	}
	if !strings.Contains(strings.Join(newSessArgs, " "), "--model sonnet") {
		t.Fatalf("claude spawn argv missing --model sonnet: %v", newSessArgs)
	}
	managedBytes, err := os.ReadFile(filepath.Join(e.store.dir, managedSessionsFile))
	if err != nil || !strings.Contains(string(managedBytes), `"model": "sonnet"`) {
		t.Fatalf("managed-sessions.json missing model: %s (err=%v)", managedBytes, err)
	}

	// Simulate the spawned session + a session in workspace "custom" (whose model
	// comes from workspaces.json) in GET /snapshot.
	e.runner.sessions = tmuxName + "\t1760000000\ncustom\t1760000000\n"
	e.runner.panes = tmuxName + "\tagent\t1\tclaude\t7001\t" + repo + "\ncustom\tagent\t1\tagy\t7002\t" + wsConfigured + "\n"
	e.col.invalidate()

	code, _, snapRaw := e.do(t, "GET", apiPrefix+"/snapshot", adminTok, "")
	if code != 200 {
		t.Fatalf("GET /snapshot = %d %s", code, snapRaw)
	}
	var snapEnv struct {
		Details Snapshot `json:"details"`
	}
	if err := json.Unmarshal([]byte(snapRaw), &snapEnv); err != nil {
		t.Fatal(err)
	}
	var customWS *Workspace
	for i := range snapEnv.Details.Workspaces {
		if snapEnv.Details.Workspaces[i].Name == "custom" {
			customWS = &snapEnv.Details.Workspaces[i]
		}
	}
	if customWS == nil || customWS.Model != "claude-sonnet-4-6" {
		t.Fatalf("workspace custom model = %+v, want claude-sonnet-4-6", customWS)
	}
	var spawned *Session
	for i := range snapEnv.Details.Sessions {
		if snapEnv.Details.Sessions[i].SessionID == sessID {
			spawned = &snapEnv.Details.Sessions[i]
		}
	}
	if spawned == nil || spawned.Model != "sonnet" {
		t.Fatalf("spawned session in snapshot = %+v, want Model=sonnet", spawned)
	}

	// Clearing policy.model with "" omits "model" on disk and returns empty.
	e.svc.lastWrite = time.Time{}
	code, _, raw = e.do(t, "POST", apiPrefix+"/policy/model", adminTok, `{"model":""}`)
	if code != 200 {
		t.Fatalf("clear POST /policy/model = %d %s", code, raw)
	}
	if e.svc.LoadPolicy().Model != "" {
		t.Fatalf("cleared policy.Model = %q, want empty", e.svc.LoadPolicy().Model)
	}
	disk, _ := os.ReadFile(filepath.Join(e.store.dir, "policy.json"))
	if strings.Contains(string(disk), `"model"`) {
		t.Fatalf("cleared policy.json still contains model key: %s", disk)
	}
}
