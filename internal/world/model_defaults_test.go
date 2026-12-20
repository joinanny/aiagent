package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestModelDefaultsAutoDowngradeNeverRuns(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	const sid = "aaaa1111-0000-0000-0000-000000000000"
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+sid+`","cwd":"/root","procStart":"51","kind":"bg","status":"idle"}`)
	writeFile(t, filepath.Join(e.home, ".claude", "projects", "-root", sid+".jsonl"),
		`{"type":"assistant","timestamp":"2026-11-04T03:00:01Z","message":{"id":"m1","model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"hi"}]}}`+"\n")
	cfg := filepath.Join(e.home, ".codex", "config.toml")
	writeFile(t, cfg, "model = \"gpt-6.1-sol\"\n")

	// Legacy policy.json on disk with auto-downgrade enabled and previously switched state.
	writeFile(t, filepath.Join(e.store.dir, "policy.json"), `{
		"enabled": true,
		"thresholdPct": 80,
		"claudeModel": "claude-haiku-5-5",
		"codexModel": "gpt-6-luna",
		"switched": {"`+sid+`": "claude-opus-5-5"},
		"codexPrev": "gpt-6.1-sol"
	}`)

	setUsage := func(p float64) {
		in := fmt.Sprintf(`{"rate_limits":{"seven_day":{"used_percentage":%v}}}`, p)
		if err := RunStatusline(strings.NewReader(in), io.Discard, e.home, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		e.col.invalidate()
	}

	// 1) Over the old threshold (95% >= 80%): no downgrade runs.
	setUsage(95)
	if did := e.svc.PolicyTick(context.Background()); len(did) != 0 {
		t.Fatalf("PolicyTick at 95%% acted: %v", did)
	}
	// 2) Well below the old restore threshold (20% < 65%): previously switched
	// sessions and codexPrev are NOT restored either.
	setUsage(20)
	if did := e.svc.PolicyTick(context.Background()); len(did) != 0 {
		t.Fatalf("PolicyTick at 20%% restored: %v", did)
	}

	for _, c := range e.runner.callsTo("tmux") {
		if strings.Contains(strings.Join(c, " "), "/model") {
			t.Fatalf("unexpected model-switch tmux call: %v", c)
		}
	}
	gotCfg, _ := os.ReadFile(cfg)
	if string(gotCfg) != "model = \"gpt-6.1-sol\"\n" {
		t.Fatalf("codex config.toml was modified: %s", gotCfg)
	}
}

func TestModelDefaultsEnableEndpointRefused(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"enabled":true,"thresholdPct":80,"claudeModel":"claude-haiku-5-5","codexModel":"gpt-6-luna"}`,
		`{"enabled":true}`,
	} {
		e.svc.lastWrite = time.Time{}
		code, m, raw := e.do(t, "POST", apiPrefix+"/policy", admin, body)
		if code != 400 {
			t.Fatalf("POST /policy %s = %d (%s), want 400", body, code, raw)
		}
		if msg, _ := m["message"].(string); msg == "" {
			t.Fatalf("POST /policy %s missing error message: %s", body, raw)
		}
	}
}

func TestModelDefaultsSeededAndLegacyPolicyLoads(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")

	// 1) Fresh state: all four defaults are seeded.
	code, m, raw := e.do(t, "GET", apiPrefix+"/policy", admin, "")
	if code != 200 {
		t.Fatalf("GET /policy = %d %s", code, raw)
	}
	pol := m["details"].(map[string]any)["policy"].(map[string]any)
	for _, removed := range []string{"enabled", "thresholdPct", "claudeModel", "codexModel", "switched", "codexPrev", "lastAction"} {
		if _, exists := pol[removed]; exists {
			t.Fatalf("GET /policy still exposes removed field %q: %s", removed, raw)
		}
	}
	defs, ok := pol["defaults"].(map[string]any)
	if !ok {
		t.Fatalf("GET /policy missing defaults map: %s", raw)
	}
	wantSeed := map[string]string{
		"claudeAdmin": "claude-sonnet-5-5",
		"claudeNew":   "claude-sonnet-5-5",
		"agy":         "gemini-4-hydrogen-medium",
		"codex":       "gpt-6.1-terra",
	}
	for k, want := range wantSeed {
		if defs[k] != want {
			t.Errorf("seeded defaults[%s] = %v, want %q", k, defs[k], want)
		}
	}

	// 2) Old policy.json with removed fields + legacy model/codexDefaultModel loads cleanly,
	// migrating model -> claudeAdmin and codexDefaultModel -> codex, seeding the rest.
	writeFile(t, filepath.Join(e.store.dir, "policy.json"), `{
		"model": "opus",
		"enabled": true,
		"thresholdPct": 85,
		"claudeModel": "claude-haiku-5-5",
		"codexModel": "gpt-6-luna",
		"codexDefaultModel": "gpt-6-luna",
		"switched": {"s1": "opus"},
		"codexPrev": "gpt-6.1-sol",
		"lastAction": "switched",
		"idleIdeas": true,
		"idleMinutes": 45,
		"idleMaxQuota": 40,
		"idleTarget": "docs",
		"trustedRoots": ["/srv/work"]
	}`)
	code, m, raw = e.do(t, "GET", apiPrefix+"/policy", admin, "")
	if code != 200 {
		t.Fatalf("GET /policy with legacy file = %d %s", code, raw)
	}
	pol = m["details"].(map[string]any)["policy"].(map[string]any)
	defs = pol["defaults"].(map[string]any)
	if defs["claudeAdmin"] != "opus" || defs["claudeNew"] != "claude-sonnet-5-5" || defs["agy"] != "gemini-4-hydrogen-medium" || defs["codex"] != "gpt-6-luna" {
		t.Fatalf("migrated defaults = %+v", defs)
	}
	if pol["idleIdeas"] != true || pol["idleTarget"] != "docs" {
		t.Fatalf("idle settings lost: %+v", pol)
	}
}

func TestModelDefaultsSpawnArgvByProviderAndRole(t *testing.T) {
	e := newEnv(t)
	e.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc")
	e.col.Runner = hybridRunner{e.runner}
	repo := initTestGitRepo(t)
	e.col.Workspaces = []workspaceEntry{{name: "my-app", session: "my-app", dir: repo, provider: "claude"}}
	admin, _ := e.store.Enable("test")

	spawnLast := func(tok, as, provider string) []string {
		t.Helper()
		before := len(e.runner.callsTo("tmux"))
		e.svc.lastWrite = time.Time{}
		code, body := asAdmin(t, e, tok, "POST", "/sessions", as, `{"workspace":"my-app","provider":"`+provider+`","worktree":false}`)
		if code != 200 {
			t.Fatalf("POST /sessions (%s, as=%q) = %d %s", provider, as, code, body)
		}
		calls := e.runner.callsTo("tmux")[before:]
		for _, c := range calls {
			if len(c) > 0 && c[0] == "new-session" {
				return c
			}
		}
		t.Fatalf("no tmux new-session call for %s: %v", provider, calls)
		return nil
	}

	// Admin Claude session -> claudeAdmin (claude-sonnet-5-5)
	if got := strings.Join(spawnLast(admin, "", "claude"), " "); !strings.Contains(got, "--model claude-sonnet-5-5") {
		t.Fatalf("admin claude argv = %q, want --model claude-sonnet-5-5", got)
	}
	// Agy session -> agy default via --model (gemini-4-hydrogen-medium)
	if got := strings.Join(spawnLast(admin, "", "agy"), " "); !strings.Contains(got, "--model gemini-4-hydrogen-medium") {
		t.Fatalf("agy argv = %q, want --model gemini-4-hydrogen-medium", got)
	}
	// Codex session -> codex default via -m (gpt-6.1-terra)
	if got := strings.Join(spawnLast(admin, "", "codex"), " "); !strings.Contains(got, "-m gpt-6.1-terra") {
		t.Fatalf("codex argv = %q, want -m gpt-6.1-terra", got)
	}

	// User token's room -> claudeNew (claude-sonnet-5-5)
	roomEnv := newEnv(t)
	roomEnv.col.ProcRoot = filepath.Join(t.TempDir(), "no-proc-room")
	roomEnv.col.Runner = hybridRunner{roomEnv.runner}
	roomEnv.col.Workspaces = []workspaceEntry{{name: "room-a", session: "room-a", dir: repo, provider: "claude"}}
	roomTok, _ := roomEnv.store.Enable("test")
	// Viewing/acting in a user's room (X-Aiagent-As) or room instance uses claudeNew.
	roomEnv.svc.lastWrite = time.Time{}
	code, body := asAdmin(t, roomEnv, roomTok, "POST", "/sessions", "user-a", `{"workspace":"room-a","provider":"claude","worktree":false}`)
	if code != 200 {
		t.Fatalf("room POST /sessions = %d %s", code, body)
	}
	var roomArgs string
	for _, c := range roomEnv.runner.callsTo("tmux") {
		if len(c) > 0 && c[0] == "new-session" {
			roomArgs = strings.Join(c, " ")
		}
	}
	if !strings.Contains(roomArgs, "--model claude-sonnet-5-5") {
		t.Fatalf("user room claude argv = %q, want --model claude-sonnet-5-5", roomArgs)
	}
}

func TestModelDefaultsPermissionsBusinessModeAndAdmin(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("vibe-a", "vibe-a")

	// Set up a reachable Claude session on a mock room instance for vibe-a,
	// plus a local reachable Claude session for the admin.
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	const adminSID = "aaaa1111-0000-0000-0000-000000000000"
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+adminSID+`","cwd":"/home/dev/api","procStart":"51","kind":"bg","status":"idle"}`)

	const userSID = "bbbb2222-0000-0000-0000-000000000000"
	var roomHits []string
	instance(t, o, "vibe-a", func(w http.ResponseWriter, r *http.Request) {
		roomHits = append(roomHits, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == apiPrefix+"/snapshot" {
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[{"sessionId":"` + userSID + `","runtimeType":"claudeCode","providerId":"anthropic","live":true,"status":"idle","messageVia":"relay"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessionId":"` + userSID + `","model":"claude-sonnet-5-5"}}`))
	})

	// 1) User without Business Mode CANNOT set session model, codex model, or defaults.
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions/"+userSID+"/model", user, `{"model":"claude-sonnet-5-5"}`); code != 403 {
		t.Fatalf("user without Business Mode POST /sessions/:id/model = %d, want 403", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"gpt-6.1-terra"}`); code != 403 {
		t.Fatalf("user without Business Mode POST /codex/model = %d, want 403", code)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/defaults", user, `{"claudeAdmin":"opus","claudeNew":"haiku","agy":"gemini-4-carbon-medium","codex":"gpt-6.1-terra"}`); code != 403 {
		t.Fatalf("user POST /policy/defaults = %d, want 403", code)
	}

	// Also verify handler-level refusal without OSUsers (single-host user token).
	eSingle := newEnv(t)
	adminSingle, _ := eSingle.store.Enable("test")
	_, userSingle, _ := eSingle.store.AddUser("bob", "")
	fakeProcPPID(t, eSingle.proc, "6001", "61", "1")
	writeFile(t, filepath.Join(eSingle.home, ".claude", "sessions", "6001.json"),
		`{"pid":6001,"sessionId":"`+userSID+`","cwd":"/home/dev/api","procStart":"61","kind":"bg","status":"idle"}`)
	if code, _, _ := eSingle.do(t, "POST", apiPrefix+"/sessions/"+userSID+"/model", userSingle, `{"model":"claude-sonnet-5-5"}`); code != 403 {
		t.Fatalf("single-host user without Business Mode POST /sessions/:id/model = %d, want 403", code)
	}

	// 2) Admin CAN set session model and defaults.
	eSingle.svc.lastWrite = time.Time{}
	if code, _, raw := eSingle.do(t, "POST", apiPrefix+"/sessions/"+userSID+"/model", adminSingle, `{"model":"claude-sonnet-5-5"}`); code != 200 {
		t.Fatalf("admin POST /sessions/:id/model = %d %s", code, raw)
	}
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/defaults", admin, `{"claudeAdmin":"opus","claudeNew":"haiku","agy":"gemini-4-carbon-medium","codex":"gpt-6.1-terra"}`); code != 200 {
		t.Fatalf("admin POST /policy/defaults = %d %s", code, raw)
	}

	// 3) Enable Business Mode for Claude only (Codex and Agy still off):
	// user may switch their Claude model, still cannot change Codex model or admin defaults.
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/rooms", admin, `{"business":{"enabled":true,"claude":true,"codex":false,"agy":false}}`); code != 200 {
		t.Fatalf("admin POST /rooms = %d %s", code, raw)
	}
	e.svc.userWrites = nil
	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+userSID+"/model", user, `{"model":"claude-sonnet-5-5"}`); code != 200 {
		t.Fatalf("user with Claude Business Mode POST /sessions/:id/model = %d %s", code, raw)
	}
	e.svc.userWrites = nil
	if code, _, _ := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"gpt-6.1-terra"}`); code != 403 {
		t.Fatalf("user without Codex Business Mode POST /codex/model = %d, want 403", code)
	}
	e.svc.userWrites = nil
	if code, _, _ := e.do(t, "POST", apiPrefix+"/policy/defaults", user, `{"claudeAdmin":"opus","claudeNew":"haiku","agy":"gemini-4-carbon-medium","codex":"gpt-6.1-terra"}`); code != 403 {
		t.Fatalf("user with Business Mode POST /policy/defaults = %d, want 403", code)
	}

	// 4) Enable Business Mode for Codex too: user may now set their own room's Codex model.
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/rooms", admin, `{"business":{"enabled":true,"claude":true,"codex":true,"agy":false}}`); code != 200 {
		t.Fatalf("admin POST /rooms (codex=true) = %d %s", code, raw)
	}
	e.svc.userWrites = nil
	if code, _, raw := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"gpt-6.1-terra"}`); code != 200 {
		t.Fatalf("user with Codex Business Mode POST /codex/model = %d %s", code, raw)
	}
}

// Business Mode on a host without OS users is a state file, not a room: a
// token with no OS user must not change a Claude session's model through it,
// the same as the Codex path refuses.
func TestBusinessModeClaudeModelNeedsOSUsers(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	_, user, _ := e.store.AddUser("bob", "")
	const sid = "cccc3333-0000-0000-0000-000000000000"
	fakeProcPPID(t, e.proc, "6001", "61", "1")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "6001.json"),
		`{"pid":6001,"sessionId":"`+sid+`","cwd":"/home/dev/api","procStart":"61","kind":"bg","status":"idle"}`)
	writeFile(t, filepath.Join(e.store.dir, roomsFile), `{"business":{"enabled":true,"claude":true,"codex":true,"agy":false}}`)

	if code, _, raw := e.do(t, "POST", apiPrefix+"/sessions/"+sid+"/model", user, `{"model":"claude-sonnet-5-5"}`); code != 403 {
		t.Fatalf("single-host user with Claude Business Mode POST /sessions/:id/model = %d %s, want 403", code, raw)
	}
	if code, _, _ := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"gpt-6.1-terra"}`); code != 403 {
		t.Fatalf("single-host user with Codex Business Mode POST /codex/model = %d, want 403", code)
	}
}

func TestModelDefaultsIDValidation(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")

	// Install fake Claude binary with 5.5 ids, Agy list, and Codex models_cache.json.
	claudeBin := filepath.Join(t.TempDir(), "claude")
	writeFile(t, claudeBin, "...claude-opus-5-5\x00claude-sonnet-5-5\x00claude-haiku-5-5\x00")
	e.col.ClaudePath = claudeBin
	e.col.agyModels.list = []CodexModel{
		{ID: "gemini-4-carbon-medium", Label: "Carbon"},
		{ID: "gemini-4-neon", Label: "Neon"},
	}
	e.col.agyModels.at = time.Now()
	writeFile(t, filepath.Join(e.home, ".codex", "models_cache.json"),
		`{"models":[{"slug":"gpt-6.1-terra","display_name":"Terra"},{"slug":"gpt-6-luna","display_name":"Luna"}]}`)

	postDefaults := func(ca, cn, agy, cx string) int {
		e.svc.lastWrite = time.Time{}
		body, _ := json.Marshal(map[string]string{
			"claudeAdmin": ca,
			"claudeNew":   cn,
			"agy":         agy,
			"codex":       cx,
		})
		code, _, _ := e.do(t, "POST", apiPrefix+"/policy/defaults", admin, string(body))
		return code
	}

	// Bad shapes rejected by ^[a-z0-9][a-z0-9._-]{0,63}$
	for _, bad := range []string{"", "-flag", "Sonnet-5.5", "has space", "semi;colon", "claude:tag", "../evil", strings.Repeat("a", 65)} {
		if got := postDefaults(bad, "claude-haiku-5-5", "gemini-4-carbon-medium", "gpt-6.1-terra"); got != 400 {
			t.Errorf("bad claudeAdmin %q = %d, want 400", bad, got)
		}
		if got := postDefaults("claude-sonnet-5-5", "claude-haiku-5-5", bad, "gpt-6.1-terra"); got != 400 {
			t.Errorf("bad agy %q = %d, want 400", bad, got)
		}
	}

	// Well-formed ids that are NOT in the available provider lists are rejected.
	if got := postDefaults("claude-sonnet-4-1", "claude-haiku-5-5", "gemini-4-carbon-medium", "gpt-6.1-terra"); got != 400 {
		t.Errorf("unlisted claude model = %d, want 400", got)
	}
	if got := postDefaults("claude-sonnet-5-5", "claude-haiku-5-5", "gemini-9-unknown", "gpt-6.1-terra"); got != 400 {
		t.Errorf("unlisted agy model = %d, want 400", got)
	}
	if got := postDefaults("claude-sonnet-5-5", "claude-haiku-5-5", "gemini-4-carbon-medium", "gpt-9-unknown"); got != 400 {
		t.Errorf("unlisted codex model = %d, want 400", got)
	}

	// Known ids from each list (including Claude aliases) succeed and persist in camelCase map.
	if got := postDefaults("claude-sonnet-5-5", "haiku", "gemini-4-neon", "gpt-6-luna"); got != 200 {
		t.Fatalf("valid listed models = %d, want 200", got)
	}
	disk, err := os.ReadFile(filepath.Join(e.store.dir, "policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"claudeAdmin": "claude-sonnet-5-5"`, `"claudeNew": "haiku"`, `"agy": "gemini-4-neon"`, `"codex": "gpt-6-luna"`} {
		if !strings.Contains(string(disk), want) {
			t.Errorf("policy.json missing %s:\n%s", want, disk)
		}
	}
}
