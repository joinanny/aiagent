package gpunode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeGPU struct{ st GPUStatus }

func (f fakeGPU) Status(context.Context) (GPUStatus, error) { return f.st, nil }

type rig struct {
	t      *testing.T
	srv    *httptest.Server
	admin  string
	user   string
	userID string
	run    *fakeRunner

	storePath string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	storePath := filepath.Join(t.TempDir(), "tokens.json")
	st, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := st.InitAdmin()
	if err != nil {
		t.Fatal(err)
	}
	user, u, err := st.AddUser("lew")
	if err != nil {
		t.Fatal(err)
	}
	gpu := fakeGPU{GPUStatus{Name: "NVIDIA GeForce RTX 5070", MemoryTotalMiB: 12227, MemoryUsedMiB: 2041, UtilPct: 3}}
	run := newFakeRunner()
	m, err := NewManager(testConfig(t), st, gpu, run)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx)
	s := NewServer(st, gpu)
	s.SetManager(m)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); run.releaseAll(); cancel(); m.Wait() })
	return &rig{t: t, srv: srv, admin: admin, user: user, userID: u.ID, run: run, storePath: storePath}
}

// rpc posts one JSON-RPC message with token and returns the HTTP status and decoded body.
func (r *rig) rpc(token, body string, hdr ...string) (int, map[string]any) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func call(name string, args string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

func toolText(t *testing.T, body map[string]any) (string, bool) {
	t.Helper()
	res, ok := body["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", body)
	}
	content := res["content"].([]any)
	isErr, _ := res["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

func toolNames(t *testing.T, body map[string]any) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for _, x := range body["result"].(map[string]any)["tools"].([]any) {
		names[x.(map[string]any)["name"].(string)] = true
	}
	return names
}

func TestMCPRequiresBearerToken(t *testing.T) {
	r := newRig(t)
	for _, tok := range []string{"", "gpu_wrong"} {
		code, _ := r.rpc(tok, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if code != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, code)
		}
	}
	resp, err := http.Get(r.srv.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp: %d, want 405", resp.StatusCode)
	}
}

func TestMCPRejectsBrowserOrigin(t *testing.T) {
	r := newRig(t)
	code, _ := r.rpc(r.user, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "https://evil.example")
	if code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", code)
	}
}

func TestMCPInitializeAndNotification(t *testing.T) {
	r := newRig(t)
	code, body := r.rpc(r.user, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if code != http.StatusOK {
		t.Fatalf("initialize: %d", code)
	}
	res := body["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" || res["serverInfo"].(map[string]any)["name"] != "gpunode" {
		t.Fatalf("initialize result %v", res)
	}
	code, _ = r.rpc(r.user, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if code != http.StatusAccepted {
		t.Fatalf("notification: %d, want 202", code)
	}
}

func TestMCPToolsDependOnRole(t *testing.T) {
	r := newRig(t)
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	_, ub := r.rpc(r.user, list)
	_, ab := r.rpc(r.admin, list)
	user, admin := toolNames(t, ub), toolNames(t, ab)
	for _, n := range []string{"node_status", "my_usage"} {
		if !user[n] || !admin[n] {
			t.Errorf("%s missing for user or admin", n)
		}
	}
	for _, n := range []string{"user_create", "user_list", "user_revoke"} {
		if user[n] {
			t.Errorf("user sees admin tool %s", n)
		}
		if !admin[n] {
			t.Errorf("admin lacks %s", n)
		}
	}
	// a user cannot call an admin tool even by name
	_, body := r.rpc(r.user, call("user_create", `{"name":"mallory"}`))
	if body["error"] == nil {
		t.Fatalf("user_create by a user: %v, want a JSON-RPC error", body)
	}
}

func TestNodeStatusShowsGPU(t *testing.T) {
	r := newRig(t)
	_, body := r.rpc(r.user, call("node_status", `{}`))
	text, isErr := toolText(t, body)
	if isErr || !strings.Contains(text, "RTX 5070") || !strings.Contains(text, `"memoryTotalMiB": 12227`) {
		t.Fatalf("node_status = %s (isError %v)", text, isErr)
	}
}

func TestAdminCreatesUserWhoCanConnect(t *testing.T) {
	r := newRig(t)
	_, body := r.rpc(r.admin, call("user_create", `{"name":"gon"}`))
	text, isErr := toolText(t, body)
	if isErr {
		t.Fatalf("user_create: %s", text)
	}
	var out struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || !strings.HasPrefix(out.Token, "gpu_") {
		t.Fatalf("user_create returned %s", text)
	}
	_, body = r.rpc(out.Token, call("my_usage", `{}`))
	text, _ = toolText(t, body)
	if !strings.Contains(text, `"name": "gon"`) {
		t.Fatalf("my_usage for new user = %s", text)
	}

	_, body = r.rpc(r.admin, call("user_revoke", `{"id":"`+out.ID+`"}`))
	if _, isErr := toolText(t, body); isErr {
		t.Fatal("user_revoke failed")
	}
	if code, _ := r.rpc(out.Token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d, want 401", code)
	}
}

func TestLockoutSurvivesAFullTable(t *testing.T) {
	s := NewServer(nil, nil)
	now := time.Now()
	for i := 0; i < lockoutTries; i++ {
		s.noteFailure("203.0.113.9", now)
	}
	// a flood of other addresses must not wipe the guesser's record
	for i := 0; i < maxTracked+10; i++ {
		s.noteFailure(fmt.Sprintf("198.51.%d.%d", i/256, i%256), now.Add(time.Second))
	}
	if !s.lockedOut("203.0.113.9", now.Add(2*time.Second)) {
		t.Fatal("lockout lost after the failure table filled up")
	}
}

func TestMCPLocksOutGuessingButNotValidTokens(t *testing.T) {
	r := newRig(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for i := 0; i < 10; i++ {
		r.rpc("gpu_guess", ping)
	}
	if code, _ := r.rpc("gpu_guess", ping); code != http.StatusTooManyRequests {
		t.Fatalf("11th wrong token: %d, want 429", code)
	}
	if code, _ := r.rpc(r.user, ping); code != http.StatusOK {
		t.Fatalf("valid token after lockout: %d, want 200", code)
	}
}
