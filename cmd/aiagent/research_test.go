package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joinanny/aiagent/internal/apijob"
)

const cliTestKey = "sk-ant-api03-FAKE-NOT-A-REAL-KEY-ABCDEFGHIJ-0000000000000000000000000000000000"

func researchFixture(t *testing.T) (state, ws, prompt string) {
	t.Helper()
	state = t.TempDir()
	ws = t.TempDir()
	if r, err := filepath.EvalSymlinks(ws); err == nil {
		ws = r
	}
	os.WriteFile(filepath.Join(state, "workspaces.json"), []byte(`{"workspaces":[{"name":"w","tmuxSession":"w","dir":"`+ws+`"}]}`), 0o600)
	prompt = filepath.Join(t.TempDir(), "p.txt")
	os.WriteFile(prompt, []byte("look at this"), 0o600)
	return
}

func TestResearchRefusedWhereTheServiceHoldsNoStore(t *testing.T) {
	state, ws, prompt := researchFixture(t)
	err := runResearch([]string{"--state-dir", state, "--dir", ws, "--prompt-file", prompt}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not enabled here") {
		t.Fatalf("err = %v", err)
	}
}

// Owner, 2026-12-26: a job runs in any folder without registering a workspace
// first. Outside a workspace the job may read the git repository the folder
// is in, or the folder itself when it is not in one.
func TestResearchRunsOutsideAWorkspaceInTheFoldersOwnRepository(t *testing.T) {
	state, _, prompt := researchFixture(t)
	if _, err := apijob.Open(state, true); err != nil {
		t.Fatal(err)
	}
	bin, _ := filepath.Abs("../../internal/apijob/testdata")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLAUDE_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	repo, _ := filepath.EvalSymlinks(t.TempDir())
	sub := filepath.Join(repo, "pkg", "deep")
	os.MkdirAll(sub, 0o755)
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)
	var out, errb bytes.Buffer
	if err := runResearch([]string{"--state-dir", state, "--dir", sub, "--prompt-file", prompt}, &out, &errb); err != nil {
		t.Fatalf("in a repository: %v %s", err, errb.String())
	}
	if !strings.Contains(out.String(), "result "+filepath.Join(repo, ".aiagent", "jobs")) {
		t.Fatalf("the result is not under the repository root: %s", out.String())
	}
	// results hold what the job read: they must not be committed by accident
	if b, _ := os.ReadFile(filepath.Join(repo, ".aiagent", "jobs", ".gitignore")); string(b) != "*\n" {
		t.Fatalf("jobs/.gitignore = %q", b)
	}
	plain, _ := filepath.EvalSymlinks(t.TempDir())
	out.Reset()
	if err := runResearch([]string{"--state-dir", state, "--dir", plain, "--prompt-file", prompt}, &out, &errb); err != nil {
		t.Fatalf("a plain folder: %v %s", err, errb.String())
	}
	if !strings.Contains(out.String(), "result "+filepath.Join(plain, ".aiagent", "jobs")) {
		t.Fatalf("the result is not under the folder: %s", out.String())
	}
}

// What a job could read is the whole root, so a root that holds everything or
// holds secrets is refused: /, the home folder and what is above it, a folder
// that holds the service's state, and the credential folders.
func TestResearchOutsideAWorkspaceRefusesRootsThatHoldSecrets(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	state := filepath.Join(home, "st", "aiagent")
	os.MkdirAll(state, 0o700)
	os.WriteFile(filepath.Join(state, "workspaces.json"), []byte(`{"workspaces":[]}`), 0o600)
	if _, err := apijob.Open(state, true); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(t.TempDir(), "p.txt")
	os.WriteFile(prompt, []byte("look"), 0o600)
	for _, d := range []string{".ssh", "joinanny-keys/sub", ".aws", "proj/joinanny-keys"} {
		os.MkdirAll(filepath.Join(home, d), 0o700)
	}
	// a repository whose root is the home folder: the root is what is judged
	os.Mkdir(filepath.Join(home, ".git"), 0o755)
	os.MkdirAll(filepath.Join(home, "notes"), 0o755)
	for _, dir := range []string{"/", home, filepath.Dir(home), filepath.Join(home, "st"), state, filepath.Join(home, ".ssh"),
		filepath.Join(home, "joinanny-keys", "sub"), filepath.Join(home, ".aws"), filepath.Join(home, "proj", "joinanny-keys"), filepath.Join(home, "notes")} {
		err := runResearch([]string{"--state-dir", state, "--dir", dir, "--prompt-file", prompt}, &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "too wide or holds credentials") {
			t.Errorf("%s: err = %v", dir, err)
		}
	}
}

func TestResearchRunsFakeClaudeAndPrintsPathAndCostNotTheKey(t *testing.T) {
	state, ws, prompt := researchFixture(t)
	st, _ := apijob.Open(state, true)
	if err := st.SetKey(cliTestKey); err != nil {
		t.Fatal(err)
	}
	bin, _ := filepath.Abs("../../internal/apijob/testdata")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLAUDE_DIR", t.TempDir())
	var out, errb bytes.Buffer
	if err := runResearch([]string{"--state-dir", state, "--dir", ws, "--prompt-file", prompt, "--model", "haiku", "--budget", "2"}, &out, &errb); err != nil {
		t.Fatalf("%v %s", err, errb.String())
	}
	s := out.String()
	if !strings.Contains(s, "job ") || !strings.Contains(s, filepath.Join(ws, ".aiagent", "jobs")) || !strings.Contains(s, "$0.2500") {
		t.Fatalf("output %q", s)
	}
	aud, _ := os.ReadFile(filepath.Join(state, "audit.jsonl"))
	for _, x := range []string{s, errb.String(), string(aud)} {
		if strings.Contains(x, cliTestKey) || strings.Contains(x, cliTestKey[10:40]) {
			t.Fatal("key in output or audit")
		}
	}
	if !strings.Contains(string(aud), "aiagent.apiJobStart") {
		t.Fatalf("no audit: %s", aud)
	}
}

func TestResearchProviderAndKeyIDFlags(t *testing.T) {
	state, ws, prompt := researchFixture(t)
	st, _ := apijob.Open(state, true)
	a, _ := st.AddKey(apijob.ProviderAnthropic, "a", cliTestKey)
	b, _ := st.AddKey(apijob.ProviderAnthropic, "b", "sk-ant-api03-"+strings.Repeat("Z", 60))
	oai := "sk-proj-" + strings.Repeat("Ab1_", 12)
	_, _ = st.AddKey(apijob.ProviderOpenAI, "o", oai)
	bin, _ := filepath.Abs("../../internal/apijob/testdata")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fakeDir := t.TempDir()
	t.Setenv("FAKE_CLAUDE_DIR", fakeDir)
	base := []string{"--state-dir", state, "--dir", ws, "--prompt-file", prompt}

	// a provider without a runner: a clear error, no process, no key printed
	var out, errb bytes.Buffer
	err := runResearch(append(base, "--provider", "openai"), &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "no job runner") || strings.Contains(err.Error()+out.String(), oai) {
		t.Fatalf("openai: %v %q", err, out.String())
	}
	if _, e := os.Stat(filepath.Join(fakeDir, "argv.txt")); e == nil {
		t.Fatal("claude was started for openai")
	}
	// a chosen key
	out.Reset()
	if err := runResearch(append(base, "--key-id", b.ID), &out, &errb); err != nil {
		t.Fatalf("%v %s", err, errb.String())
	}
	if !strings.Contains(out.String(), "provider anthropic") || strings.Contains(out.String(), cliTestKey) {
		t.Fatalf("output %q", out.String())
	}
	settings, _ := os.ReadFile(filepath.Join(fakeDir, "settings.json"))
	if !strings.Contains(string(settings), b.ID) || strings.Contains(string(settings), a.ID) {
		t.Fatalf("settings used the wrong key file: %s", settings)
	}
	// a key of another provider is refused
	if err := runResearch(append(base, "--key-id", a.ID, "--provider", "openai"), &out, &errb); err == nil {
		t.Fatal("openai with an anthropic key id ran")
	}
}
