package world

import (
	"path/filepath"
	"testing"
	"time"
)

// Owner, 2026-12-09: one model policy for every CLI. A session starts on the
// mid model, hard work uses the top one, sub-agents and mechanical work the
// small one. The mid model is the existing per-provider default; top and
// small are the admin's choice from the CLI's own model list.

func tiersOf(t *testing.T, e *env, tok string) map[string]any {
	t.Helper()
	code, m, raw := e.do(t, "GET", apiPrefix+"/models", tok, "")
	if code != 200 {
		t.Fatalf("GET /models: %d %s", code, raw)
	}
	tiers, _ := m["details"].(map[string]any)["tiers"].(map[string]any)
	if tiers == nil {
		t.Fatalf("GET /models has no tiers: %s", raw)
	}
	return tiers
}

func TestAFreshHostHasTheThreeClaudeTiers(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")

	p := e.svc.LoadPolicy()
	if p.Defaults.ClaudeAdmin != "claude-sonnet-5-5" || p.Defaults.ClaudeNew != "claude-sonnet-5-5" {
		t.Fatalf("a session starts on the mid model for admin and room alike; got %+v", p.Defaults)
	}
	if p.Tiers.ClaudeTop != "claude-opus-5-5" || p.Tiers.ClaudeSmall != "claude-haiku-5-5" {
		t.Fatalf("Claude tiers = %+v", p.Tiers)
	}
	// nothing in the product ranks the Codex or Antigravity lists: unset
	// until the admin picks, never guessed
	if p.Tiers.CodexTop != "" || p.Tiers.CodexSmall != "" || p.Tiers.AgyTop != "" || p.Tiers.AgySmall != "" {
		t.Fatalf("Codex and Antigravity tiers must start unset; got %+v", p.Tiers)
	}

	tiers := tiersOf(t, e, admin)
	claude := tiers["claude"].(map[string]any)
	if claude["top"] != "claude-opus-5-5" || claude["mid"] != "claude-sonnet-5-5" || claude["small"] != "claude-haiku-5-5" {
		t.Fatalf("claude tiers on /models = %v", claude)
	}
	codex := tiers["codex"].(map[string]any)
	if codex["mid"] != "gpt-6.1-terra" || codex["top"] != "" || codex["small"] != "" {
		t.Fatalf("codex tiers on /models = %v", codex)
	}
}

func TestOnlyAnAdminSetsTiersAndOnlyToListedModels(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, user, err := e.store.AddUser("bob", "")
	if err != nil {
		t.Fatal(err)
	}
	e.col.agyModels.list = []CodexModel{{ID: "gemini-4-hydrogen-medium", Label: "Hydrogen"}, {ID: "gemini-4-neon", Label: "Neon"}}
	e.col.agyModels.at = time.Now()
	writeFile(t, filepath.Join(e.home, ".codex", "models_cache.json"),
		`{"models":[{"slug":"gpt-6.1-terra","display_name":"Terra"},{"slug":"gpt-6-luna","display_name":"Luna"},{"slug":"gpt-6.1-sol","display_name":"Sol"}]}`)

	post := func(tok, body string) (int, string) {
		e.svc.lastWrite = time.Time{}
		code, _, raw := e.do(t, "POST", apiPrefix+"/policy/tiers", tok, body)
		return code, raw
	}
	good := `{"claudeTop":"claude-opus-5-5","claudeSmall":"claude-haiku-5-5","codexTop":"gpt-6.1-sol","codexSmall":"gpt-6-luna","agyTop":"gemini-4-neon","agySmall":""}`
	if code, raw := post(user, good); code != 403 {
		t.Fatalf("a user set the tiers: %d %s", code, raw)
	}
	for _, bad := range []string{
		`{"claudeTop":"claude-opus-5-5","claudeSmall":"claude-haiku-5-5","codexTop":"gpt-9-unknown"}`,
		`{"claudeTop":"--dangerously","claudeSmall":"claude-haiku-5-5"}`,
		`{"claudeTop":"claude-opus-5-5","claudeSmall":"claude-haiku-5-5","agyTop":"claude-opus-5-5"}`,
		`{"claudeTop":"","claudeSmall":"claude-haiku-5-5"}`,
	} {
		if code, raw := post(admin, bad); code != 400 {
			t.Fatalf("POST /policy/tiers %s = %d %s, want 400", bad, code, raw)
		}
	}
	if code, raw := post(admin, good); code != 200 {
		t.Fatalf("POST /policy/tiers: %d %s", code, raw)
	}
	p := e.svc.LoadPolicy()
	if p.Tiers.CodexTop != "gpt-6.1-sol" || p.Tiers.CodexSmall != "gpt-6-luna" || p.Tiers.AgyTop != "gemini-4-neon" || p.Tiers.AgySmall != "" {
		t.Fatalf("stored tiers = %+v", p.Tiers)
	}
	// saving the four defaults keeps the tiers
	e.svc.lastWrite = time.Time{}
	if code, _, raw := e.do(t, "POST", apiPrefix+"/policy/defaults", admin, `{"claudeAdmin":"claude-sonnet-5-5","claudeNew":"claude-sonnet-5-5","agy":"gemini-4-hydrogen-medium","codex":"gpt-6.1-terra"}`); code != 200 {
		t.Fatalf("POST /policy/defaults: %d %s", code, raw)
	}
	if got := e.svc.LoadPolicy().Tiers.CodexTop; got != "gpt-6.1-sol" {
		t.Fatalf("saving the defaults dropped the tiers: codexTop = %q", got)
	}
}

func TestModelRankOrdersOnlyWhatIsKnown(t *testing.T) {
	tiers := ModelTiers{ClaudeTop: "claude-opus-5-5", ClaudeSmall: "claude-haiku-5-5", CodexTop: "gpt-6.1-sol", CodexSmall: "gpt-6-luna"}
	defs := ModelDefaults{ClaudeAdmin: "claude-sonnet-5-5", ClaudeNew: "claude-sonnet-5-5", Agy: "gemini-4-hydrogen-medium", Codex: "gpt-6.1-terra"}
	for _, tt := range []struct {
		provider, model string
		want            int
	}{
		{"claude", "claude-opus-5-5", 3},
		{"claude", "opus", 3},
		{"claude", "claude-opus-4-1", 3}, // an older id of the same family
		{"claude", "claude-sonnet-5-5", 2},
		{"claude", "claude-haiku-5-5", 1},
		{"claude", "claude-fable-5-2", 0}, // no tier is named for it
		{"codex", "gpt-6.1-sol", 3},
		{"codex", "gpt-6.1-terra", 2},
		{"codex", "gpt-6-luna", 1},
		{"codex", "gpt-6-astra", 0},
		{"agy", "gemini-4-hydrogen-medium", 2},
		{"agy", "gemini-4-neon", 0}, // no top tier chosen for Antigravity
		{"agy", "", 0},
	} {
		if got := modelRank(tt.provider, tt.model, defs.midFor(tt.provider, false), tiers); got != tt.want {
			t.Errorf("modelRank(%s, %q) = %d, want %d", tt.provider, tt.model, got, tt.want)
		}
	}
}
