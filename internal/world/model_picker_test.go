package world

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// agyRunner answers `agy models` and counts how often it was asked.
type agyRunner struct {
	mu    sync.Mutex
	out   string
	err   error
	calls int
	argv  []string
}

func (a *agyRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	a.argv = append([]string{name}, args...)
	return []byte(a.out), a.err
}

func asAdmin(t *testing.T, e *env, token, method, path, as, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, apiPrefix+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TokenHeader, token)
	if as != "" {
		req.Header.Set(AsHeader, as)
	}
	resp, err := e.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestModelsListsAgyFromTheCLI(t *testing.T) {
	e := newEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIAGENT_AGY", "/opt/fake/agy")
	r := &agyRunner{out: "id label\ngemini-4-carbon-medium \"Gemini 4 Carbon (Medium)\"\nBad_ID nope\n../x evil\ngemini-4-neon Gemini 4 Neon\n"}
	e.col.Runner = r
	code, body := asAdmin(t, e, admin, "GET", "/models", "", "")
	if code != 200 || !strings.Contains(body, `"agy":[{"id":"gemini-4-carbon-medium","label":"Gemini 4 Carbon (Medium)"},{"id":"gemini-4-neon","label":"Gemini 4 Neon"}]`) {
		t.Fatalf("models = %d %s", code, body)
	}
	if strings.Contains(body, "Bad_ID") || strings.Contains(body, "evil") {
		t.Fatalf("an invalid id was offered: %s", body)
	}
	if strings.Join(r.argv, " ") != "/opt/fake/agy models" {
		t.Fatalf("argv = %v", r.argv)
	}
	// cached: a second read does not run the CLI again
	asAdmin(t, e, admin, "GET", "/models", "", "")
	if r.calls != 1 {
		t.Fatalf("agy ran %d times", r.calls)
	}
}

func TestModelsAgyEmptyWhenTheCLIFails(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	t.Setenv("AIAGENT_AGY", "/opt/fake/agy")
	e.col.Runner = &agyRunner{out: "secret-looking noise", err: os.ErrInvalid}
	code, body := asAdmin(t, e, admin, "GET", "/models", "", "")
	if code != 200 || !strings.Contains(body, `"agy":[]`) {
		t.Fatalf("models = %d %s", code, body)
	}
}

func TestAgyModelsNeverWaitsLong(t *testing.T) {
	e := newEnv(t)
	t.Setenv("AIAGENT_AGY", "/opt/fake/agy")
	e.col.Runner = blockRunner{}
	start := time.Now()
	if got := e.col.AgyModels(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("blocked the request for %v", d)
	}
}

type blockRunner struct{}

func (blockRunner) Run(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The admin's choice for a room's Codex goes to that room's own instance,
// which writes its own user's home; the service's config stays untouched.
func TestCodexModelForARoomIsForwardedNotWrittenHere(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, _ := e.store.Enable("t")
	if _, _, err := e.store.AddUser("vibe-a", "vibe-a"); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(e.home, ".codex", "config.toml")
	var seen []string
	instance(t, o, "vibe-a", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"model":"gpt-6-luna","home":"service"}}`))
	})
	code, body := asAdmin(t, e, admin, "POST", "/codex/model", "vibe-a", `{"model":"gpt-6-luna"}`)
	if code != 200 || len(seen) != 1 || !strings.HasPrefix(seen[0], "POST "+apiPrefix+"/codex/model ") {
		t.Fatalf("code=%d seen=%v body=%s", code, seen, body)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Fatal("the service's own config.toml was written for a room")
	}
}

func TestCodexModelRejectsUnknownAndReportsHome(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	writeFile(t, filepath.Join(e.home, ".codex", "models_cache.json"), `{"models":[{"slug":"gpt-6-luna","display_name":"Luna"}]}`)
	if code, _ := asAdmin(t, e, admin, "POST", "/codex/model", "", `{"model":"gpt-9-evil"}`); code != 400 {
		t.Fatalf("unknown model = %d", code)
	}
	e.svc.lastWrite = e.svc.lastWrite.Add(-writeSpacing)
	code, body := asAdmin(t, e, admin, "POST", "/codex/model", "", `{"model":"gpt-6-luna"}`)
	if code != 200 || !strings.Contains(body, `"home":"aiagent"`) {
		t.Fatalf("set = %d %s", code, body)
	}
	// the choice is aiagent's own: ~/.codex/config.toml is never written
	if _, err := os.Stat(filepath.Join(e.home, ".codex", "config.toml")); err == nil {
		t.Fatal("config.toml was written")
	}
	if got := e.svc.LoadPolicy().CodexDefaultModel; got != "gpt-6-luna" {
		t.Fatalf("stored = %q", got)
	}
	if got := e.svc.LoadPolicy().Defaults.Codex; got != "gpt-6-luna" {
		t.Fatalf("defaults.codex = %q", got)
	}
}

func TestCodexModelRefusesAUser(t *testing.T) {
	e, _, _ := osUserEnv(t)
	if _, err := e.store.Enable("t"); err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("vibe-a", "vibe-a")
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := asAdmin(t, e, user, "POST", "/codex/model", "", `{"model":"gpt-6-luna"}`); code != 403 {
		t.Fatalf("user = %d", code)
	}
}
