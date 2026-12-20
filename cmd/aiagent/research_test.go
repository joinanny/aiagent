package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/apijob"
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

func TestResearchRefusesFolderOutsideWorkspace(t *testing.T) {
	state, _, prompt := researchFixture(t)
	if _, err := apijob.Open(state, true); err != nil {
		t.Fatal(err)
	}
	err := runResearch([]string{"--state-dir", state, "--dir", t.TempDir(), "--prompt-file", prompt}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not inside a workspace") {
		t.Fatalf("err = %v", err)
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
