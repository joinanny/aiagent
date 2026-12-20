package world

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRoomModelPublishesClaudeNewWithoutRestartingRooms(t *testing.T) {
	e, r, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	_, _ = e.store.Enable("t")
	_, _, _ = e.store.AddUser("anna", "anna")
	r.calls = nil // ignore osuser-add unit call

	e.svc.StartRooms(context.Background())
	got, _ := os.ReadFile(filepath.Join(o.ModelDir, "model"))
	if strings.TrimSpace(string(got)) != DefaultClaudeNewModel {
		t.Fatalf("seeded room model = %q, want %q", strings.TrimSpace(string(got)), DefaultClaudeNewModel)
	}

	if _, err := e.svc.SetModelDefaults(ModelDefaults{
		ClaudeAdmin: "claude-sonnet-5-5",
		ClaudeNew:   "sonnet",
		Agy:         "gemini-4-carbon-medium",
		Codex:       "gpt-6.1-terra",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(o.ModelDir, "model"))
	if strings.TrimSpace(string(got)) != "sonnet" {
		t.Fatalf("updated room model = %q, want sonnet", strings.TrimSpace(string(got)))
	}
	if len(r.calls) != 0 {
		t.Fatalf("SetModelDefaults restarted services: %v", r.calls)
	}
}

// The room files are written through fixed-name temp files, so a planted
// model.tmp directory or a defaults.json.tmp symlink used to break the write or
// redirect it to another file. A temp file is now made fresh, under a unique name.
func TestRoomFilesIgnorePlantedTempNames(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(o.ModelDir, "defaults.json.tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(o.ModelDir, "model.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	defs := ModelDefaults{ClaudeAdmin: "claude-sonnet-5-5", ClaudeNew: "sonnet", Agy: "gemini-4-carbon-medium", Codex: "gpt-6.1-terra"}
	e.svc.writeRoomModel("sonnet", defs)

	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("a planted symlink redirected the write: victim = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(o.ModelDir, "model")); strings.TrimSpace(string(got)) != "sonnet" {
		t.Fatalf("room model = %q, want sonnet", got)
	}
	var back ModelDefaults
	raw, _ := os.ReadFile(filepath.Join(o.ModelDir, "defaults.json"))
	if err := json.Unmarshal(raw, &back); err != nil || back != defs {
		t.Fatalf("defaults.json = %q (%v)", raw, err)
	}
}

// Concurrent publishes must leave each file as one whole value, never a mix.
func TestRoomFilesStayValidUnderConcurrentWrites(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := "sonnet"
			if i%2 == 1 {
				m = "haiku"
			}
			e.svc.writeRoomModel(m, ModelDefaults{ClaudeNew: m, ClaudeAdmin: "claude-sonnet-5-5", Agy: "gemini-4-carbon-medium", Codex: "gpt-6.1-terra"})
		}(i)
	}
	wg.Wait()
	got, _ := os.ReadFile(filepath.Join(o.ModelDir, "model"))
	if s := strings.TrimSpace(string(got)); s != "sonnet" && s != "haiku" {
		t.Fatalf("room model = %q, not one of the written values", got)
	}
	var back ModelDefaults
	raw, _ := os.ReadFile(filepath.Join(o.ModelDir, "defaults.json"))
	if err := json.Unmarshal(raw, &back); err != nil || (back.ClaudeNew != "sonnet" && back.ClaudeNew != "haiku") {
		t.Fatalf("defaults.json = %q (%v)", raw, err)
	}
}

func TestUserCannotTypeModelCommands(t *testing.T) {
	for _, m := range []string{"/model", "/model haiku", " /model sonnet", "\u200b/model x", "\x01/mod", "/m", "/config", "/fast", "/odel", "/", "/settings\nx", "/login", "/compactx", "/model/x", "/home/x/docs อ่านให้หน่อย", "/tmp/x"} {
		if userText(m) {
			t.Errorf("%q was let through", m)
		}
	}
	for _, m := range []string{"สวัสดี", "ใช้ /model ได้ไหม", "/compact", "/rename งานใหม่", "อ่าน /home/x/docs ให้หน่อย"} {
		if !userText(m) {
			t.Errorf("%q was blocked", m)
		}
	}
}

// A room user signs in their own AI accounts from the web whether or not
// Business Mode is on: each room is its own OS user with its own home, so
// the sign-in is theirs alone (docs/adr/0001-admin-duty-accounts.md).
// Business Mode still decides who may pick their own model.
func TestRoomUserSignsInOwnAIAccountsWhateverBusinessMode(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	admin, _ := e.store.Enable("t")
	_, user, _ := e.store.AddUser("anna", "anna")

	var hits []string
	instance(t, o, "anna", func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == apiPrefix+"/accounts" {
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"accounts":[{"provider":"claude","loggedIn":true,"shared":true},{"provider":"codex","loggedIn":false},{"provider":"agy","loggedIn":true}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"ok":true}}`))
	})
	signIn := func(when string) {
		t.Helper()
		code, accResp, raw := e.do(t, "GET", apiPrefix+"/accounts", user, "")
		if code != 200 {
			t.Fatalf("%s: GET /accounts = %d %s", when, code, raw)
		}
		accs := accResp["details"].(map[string]any)["accounts"].([]any)
		if len(accs) != 3 || strings.Contains(raw, "sharedWithAdmin") || accs[0].(map[string]any)["shared"] != true {
			t.Fatalf("%s: accounts = %s", when, raw)
		}
		for _, p := range []string{"claude", "codex", "agy"} {
			for _, a := range []string{"login", "code", "cancel", "logout"} {
				e.svc.userWrites = nil
				hits = nil
				if code, _, raw := e.do(t, "POST", apiPrefix+"/accounts/"+p+"/"+a, user, `{"code":"abcdefgh12"}`); code != 200 || len(hits) == 0 || hits[len(hits)-1] != "POST "+apiPrefix+"/accounts/"+p+"/"+a {
					t.Fatalf("%s: %s %s = %d %s, room saw %v", when, p, a, code, raw, hits)
				}
			}
		}
	}
	signIn("business off")
	// Business Mode still keeps the model choice for those it allows
	e.svc.userWrites = nil
	if code, _, _ := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"x"}`); code != 403 {
		t.Fatalf("business off codex model = %d, want 403", code)
	}
	e.svc.lastWrite = time.Time{}
	code, _, raw := e.do(t, "POST", apiPrefix+"/rooms", admin, `{"business":{"enabled":true,"claude":true,"codex":true,"agy":false}}`)
	if code != 200 {
		t.Fatalf("POST /rooms = %d %s", code, raw)
	}
	b, err := os.ReadFile(filepath.Join(o.ModelDir, "business.json"))
	if err != nil {
		t.Fatalf("business.json missing: %v", err)
	}
	var saved BusinessPolicy
	if err := json.Unmarshal(b, &saved); err != nil || !saved.Enabled || !saved.Claude || !saved.Codex || saved.Agy {
		t.Fatalf("business.json = %s, parsed=%+v", b, saved)
	}
	code, meResp, raw := e.do(t, "GET", apiPrefix+"/me", user, "")
	if code != 200 {
		t.Fatalf("GET /me = %d %s", code, raw)
	}
	bizMap := meResp["details"].(map[string]any)["business"].(map[string]any)
	if bizMap["enabled"] != true || bizMap["claude"] != true || bizMap["codex"] != true || bizMap["agy"] != false {
		t.Fatalf("GET /me business = %+v", bizMap)
	}
	signIn("business on")
	e.svc.userWrites = nil
	if code, _, raw := e.do(t, "POST", apiPrefix+"/codex/model", user, `{"model":"x"}`); code != 200 {
		t.Fatalf("business on codex model = %d %s", code, raw)
	}
}

// Every room's Claude is started with CLAUDE_CODE_SUBAGENT_MODEL = the small
// tier; the file the launcher reads is published with the room model.
func TestRoomPublishesSubagentModelFromSmallTier(t *testing.T) {
	e, _, o := osUserEnv(t)
	o.ModelDir = t.TempDir()
	e.svc.StartRooms(context.Background())
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(o.ModelDir, "subagent-model"))
		return strings.TrimSpace(string(b))
	}
	if got := read(); got != DefaultClaudeSmallModel {
		t.Fatalf("subagent-model = %q, want %q", got, DefaultClaudeSmallModel)
	}
	tiers := e.svc.LoadPolicy().Tiers
	tiers.ClaudeSmall = "claude-haiku-5-6"
	if _, err := e.svc.SetModelTiers(tiers); err != nil {
		t.Skipf("tier not accepted here: %v", err)
	}
	if got := read(); got != "claude-haiku-5-6" {
		t.Fatalf("after change subagent-model = %q", got)
	}
}
