package world

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// policy.json is read back into argv for the headless PM and the agents, so a
// hand-edited or damaged file must never put a value that is not a model id
// into a default. Bad values are dropped and the built-in ones are seeded.
func TestLoadPolicyDropsModelValuesThatAreNotIDs(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.store.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	poisoned := `{"model":"-p0wn","codexDefaultModel":"--yolo","defaults":{"claudeAdmin":"--dangerously-skip-permissions","claudeNew":"ok-model-1","agy":"Upper Case","codex":"$(id)"}}`
	if err := os.WriteFile(filepath.Join(e.store.dir, "policy.json"), []byte(poisoned), 0o600); err != nil {
		t.Fatal(err)
	}
	p := e.svc.LoadPolicy()
	for name, v := range map[string]string{
		"claudeAdmin":  p.Defaults.ClaudeAdmin,
		"claudeNew":    p.Defaults.ClaudeNew,
		"agy":          p.Defaults.Agy,
		"codex":        p.Defaults.Codex,
		"model":        p.Model,
		"codexDefault": p.CodexDefaultModel,
	} {
		if v != "" && !modelIDRE.MatchString(v) {
			t.Fatalf("%s = %q, not a model id", name, v)
		}
		if strings.HasPrefix(v, "-") {
			t.Fatalf("%s = %q starts with a dash", name, v)
		}
	}
	if p.Defaults.ClaudeAdmin == "" || p.Defaults.Codex == "" || p.Defaults.Agy == "" {
		t.Fatalf("a dropped default must be seeded, got %+v", p.Defaults)
	}
	if p.Defaults.ClaudeNew != "ok-model-1" {
		t.Fatalf("a valid default was lost: %+v", p.Defaults)
	}
}
