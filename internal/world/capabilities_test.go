package world

import (
	"strings"
	"testing"
)

func TestBaseCapabilitiesByCLI(t *testing.T) {
	if got := strings.Join(baseCaps("codexCli"), ","); !strings.Contains(got, "image") {
		t.Fatalf("codex = %s", got)
	}
	if got := strings.Join(baseCaps("claudeCode"), ","); strings.Contains(got, "image") {
		t.Fatalf("claude = %s, must not claim image", got)
	}
	if len(baseCaps("mystery")) != 0 {
		t.Fatal("an unknown CLI must claim nothing")
	}
}

func TestOverrideAddsAndRemoves(t *testing.T) {
	got := applyCaps(baseCaps("claudeCode"), capOverride{Add: []string{"image", "bogus"}, Remove: []string{"shell"}})
	if s := strings.Join(got, ","); !strings.Contains(s, "image") || strings.Contains(s, "shell") || strings.Contains(s, "bogus") {
		t.Fatalf("got %s", s)
	}
}

func TestCleanNeedsRefusesUnknownWords(t *testing.T) {
	if _, err := cleanNeeds([]string{"image", "teleport"}); err == nil {
		t.Fatal("unknown need accepted")
	}
	if got, err := cleanNeeds([]string{" Image", "image", "shell"}); err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestSessionsCarryCapabilitiesAndDelegateNeedsPicksOrExplains(t *testing.T) {
	d := newDlgEnv(t)
	_, m := d.call(t, "6001", "sessions", `{}`)
	w := details(m)["sessions"].([]any)[0].(map[string]any)
	if _, ok := w["capabilities"].([]any); !ok {
		t.Fatalf("no capabilities in %v", w)
	}
	// the test sessions are Claude: no image
	code, m := d.call(t, "6001", "delegate", `{"needs":["image"],"task":"draw a cat"}`)
	if code != 409 || !strings.Contains(m["message"].(string), "lacks image") {
		t.Fatalf("code %d msg %v", code, m["message"])
	}
	code, _ = d.call(t, "6001", "delegate", `{"session":"`+dlgWorker+`","needs":["image"],"task":"draw a cat"}`)
	if code != 409 {
		t.Fatalf("named session without the need: %d, want 409", code)
	}
	if len(d.messages()) != 0 {
		t.Fatal("a task was typed into a session that cannot do it")
	}
	// the admin gives the main room image: the same worker is now picked
	if err := writeFileAtomic(d.store.dir+"/"+capabilitiesFile, []byte(`{"main":{"add":["image"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, m = d.call(t, "6001", "delegate", `{"needs":["image","shell"],"task":"draw a cat"}`)
	if code != 200 || dlgDetails(m)["to"] != dlgWorker {
		t.Fatalf("code %d %v", code, m)
	}
	if code, _ = d.call(t, "6001", "delegate", `{"needs":["teleport"],"task":"x"}`); code != 400 {
		t.Fatalf("unknown need: %d", code)
	}
}
