package world

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// agent-box.sh seeds ~/.gemini/antigravity-cli/settings.json before agy starts
// so the first-run colour-scheme step is already answered. It adds
// "colorScheme" only when absent, keeps every other key, never writes a
// data-collection key, and leaves a settings.json that is not JSON alone.
func runAgySeed(t *testing.T, home string) string {
	t.Helper()
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	m := regexp.MustCompile(`(?s)# agyseed:begin\n(.*?)# agyseed:end`).FindStringSubmatch(launcherScript(t, "agent-box.sh"))
	if m == nil {
		t.Fatal("no # agyseed:begin ... # agyseed:end block in agent-box.sh")
	}
	cmd := exec.Command("bash", "-c", m[1]+"\nagy_seed")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return string(out)
}

func readSeeded(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}

func TestAgySeedWritesColorSchemeOnly(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	runAgySeed(t, home)
	v := readSeeded(t, p)
	if v["colorScheme"] != "dark" || len(v) != 1 {
		t.Fatalf("empty home: %v", v)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	runAgySeed(t, home) // idempotent
	if v := readSeeded(t, p); v["colorScheme"] != "dark" || len(v) != 1 {
		t.Fatalf("second run: %v", v)
	}
	if m, _ := filepath.Glob(p + ".tmp.*"); len(m) != 0 {
		t.Fatalf("temp file left: %v", m)
	}
}

func TestAgySeedKeepsTheUsersKeys(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	writeFile(t, p, `{"permissions":{"allow":["Bash(ls)"]},"trustedWorkspaces":["/home/u/x"]}`)
	runAgySeed(t, home)
	v := readSeeded(t, p)
	if v["colorScheme"] != "dark" || v["permissions"] == nil || v["trustedWorkspaces"] == nil {
		t.Fatalf("keys lost: %v", v)
	}
	if _, ok := v["dataCollectionOptin"]; ok {
		t.Fatalf("data collection key written: %v", v)
	}
}

func TestAgySeedKeepsAnExistingColorScheme(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	body := `{"colorScheme":"solarized light"}`
	writeFile(t, p, body)
	runAgySeed(t, home)
	if b, _ := os.ReadFile(p); string(b) != body {
		t.Fatalf("file rewritten: %s", b)
	}
}

func TestAgySeedLeavesMalformedJSONAlone(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	body := `{"permissions": [oops`
	writeFile(t, p, body)
	if out := runAgySeed(t, home); out == "" {
		t.Fatal("no log line for a malformed settings.json")
	}
	if b, _ := os.ReadFile(p); string(b) != body {
		t.Fatalf("malformed file changed: %s", b)
	}
}
