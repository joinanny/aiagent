package world

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const lunaCache = `{"models":[{"slug":"gpt-6-luna","display_name":"Luna"}]}`

// The service's ~/.codex is read-only on purpose, so the admin's Codex default
// is aiagent's own setting: stored in policy.json, config.toml untouched.
func TestCodexDefaultIsStoredByAiagentEvenWhenCodexHomeIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes, so a read-only .codex cannot be simulated")
	}
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	dir := filepath.Join(e.home, ".codex")
	writeFile(t, filepath.Join(dir, "models_cache.json"), lunaCache)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	e.svc.lastWrite = e.svc.lastWrite.Add(-writeSpacing)
	code, body := asAdmin(t, e, admin, "POST", "/codex/model", "", `{"model":"gpt-6-luna"}`)
	if code != 200 || !strings.Contains(body, `"home":"aiagent"`) {
		t.Fatalf("set on a read-only home = %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.toml")); err == nil {
		t.Fatal("config.toml was written")
	}
}

func TestCodexDefaultRejectsAnUnsafeID(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"", "-m", "Gpt-6", "gpt 6", "gpt-6;rm", "../x", strings.Repeat("a", 65)} {
		if _, err := e.svc.SetCodexDefault(bad); err == nil {
			t.Errorf("SetCodexDefault(%q) accepted", bad)
		}
	}
	if got := e.svc.LoadPolicy().CodexDefaultModel; got != "" {
		t.Fatalf("stored %q", got)
	}
	if _, err := e.svc.SetCodexDefault("gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.LoadPolicy().CodexDefaultModel; got != "gpt-6-luna" {
		t.Fatalf("stored %q", got)
	}
}

// /models: the seeded/stored choice wins, and config.toml is the fallback when
// CodexDefault is unset on a bare collector.
func TestModelsCodexDefaultPrecedence(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	writeFile(t, filepath.Join(e.home, ".codex", "models_cache.json"), lunaCache)
	writeFile(t, filepath.Join(e.home, ".codex", "config.toml"), "model = \"gpt-5-old\"\n")
	if _, body := asAdmin(t, e, admin, "GET", "/models", "", ""); !strings.Contains(body, `"codexDefault":"gpt-6.1-terra"`) {
		t.Fatalf("seeded default: %s", body)
	}
	if _, err := e.svc.SetCodexDefault("gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	if _, body := asAdmin(t, e, admin, "GET", "/models", "", ""); !strings.Contains(body, `"codexDefault":"gpt-6-luna"`) {
		t.Fatalf("stored first: %s", body)
	}
	bare := &Collector{Homes: []string{e.home}, ServiceHome: e.home}
	if got := bare.CodexDefaultModel(); got != "gpt-5-old" {
		t.Fatalf("config.toml fallback = %q, want gpt-5-old", got)
	}
}

func TestSpawnCodexUsesTheStoredDefault(t *testing.T) {
	e := newEnv(t)
	_, args := e.col.spawnArgvModel("codex", "", "hello", "opus") // opus is the Claude main model: never for Codex
	i := slices.Index(args, "-m")
	if i < 0 || i+1 >= len(args) || args[i+1] != DefaultCodexModel || slices.Contains(args, "opus") {
		t.Fatalf("seeded default expected, args = %v", args)
	}
	if _, err := e.svc.SetCodexDefault("gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	_, args = e.col.spawnArgvModel("codex", "", "hello", "opus")
	i = slices.Index(args, "-m")
	if i < 0 || i+1 >= len(args) || args[i+1] != "gpt-6-luna" || args[len(args)-1] != "hello" || slices.Contains(args, "opus") {
		t.Fatalf("args = %v", args)
	}
}

// policy.json is a file: a hand-edited or damaged value must not become an argument.
func TestSpawnCodexRevalidatesTheStoredDefault(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"--dangerously-bypass-approvals-and-sandbox", "gpt 6", "gpt-6;id", "-x"} {
		p := e.svc.LoadPolicy()
		p.CodexDefaultModel = bad
		if err := e.svc.savePolicy(p); err != nil {
			t.Fatal(err)
		}
		_, args := e.col.spawnArgvModel("codex", "", "hello", "")
		// The bad value is dropped on load and the seeded default takes its
		// place, so -m may follow with a valid id, never with the bad one.
		if slices.Contains(args, bad) {
			t.Fatalf("stored %q reached argv: %v", bad, args)
		}
		if i := slices.Index(args, "-m"); i >= 0 && (i+1 >= len(args) || !modelIDRE.MatchString(args[i+1])) {
			t.Fatalf("-m without a model id: %v", args)
		}
	}
}

func TestSpawnAgyModelOnlyFromTheAgyList(t *testing.T) {
	e := newEnv(t)
	e.col.agyModels.list = []CodexModel{{ID: "gemini-4-neon", Label: "Neon"}}
	e.col.agyModels.at = time.Now()
	_, args := e.col.spawnArgvModel("agy", "", "hello", "gemini-4-neon")
	i := slices.Index(args, "--model")
	if i < 0 || i+1 >= len(args) || args[i+1] != "gemini-4-neon" {
		t.Fatalf("known agy model, args = %v", args)
	}
	for _, m := range []string{"opus", "gemini-9-unknown", ""} {
		_, args = e.col.spawnArgvModel("agy", "", "hello", m)
		if slices.Contains(args, "--model") {
			t.Fatalf("model %q reached agy argv: %v", m, args)
		}
	}
}
