package apijob

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Fake keys: shapes only, never real.
var (
	oaiKey   = "sk-proj-" + strings.Repeat("Ab1_", 12)
	googKey  = "AIzaFAKE-NOT-A-REAL-KEY-0000000000000000"
	deepKey  = "sk-" + strings.Repeat("d3", 16)
	otherKey = "tok_" + strings.Repeat("Q", 20)
	antKey2  = "sk-ant-api03-" + strings.Repeat("Z", 60)
)

func TestValidateProviderKeyShapes(t *testing.T) {
	cases := []struct {
		name, prov, key string
		ok              bool
	}{
		{"anthropic ok", ProviderAnthropic, testKey, true},
		{"anthropic wrong prefix", ProviderAnthropic, oaiKey, false},
		{"anthropic short", ProviderAnthropic, "sk-ant-abc", false},
		{"openai ok", ProviderOpenAI, oaiKey, true},
		{"openai plain sk", ProviderOpenAI, "sk-" + strings.Repeat("a", 40), true},
		{"openai given an anthropic key", ProviderOpenAI, testKey, false},
		{"deepseek given an anthropic key", ProviderDeepSeek, testKey, false},
		{"openai short", ProviderOpenAI, "sk-abc", false},
		{"openai long", ProviderOpenAI, "sk-" + strings.Repeat("a", 301), false},
		{"google ok", ProviderGoogle, googKey, true},
		{"google wrong prefix", ProviderGoogle, "AIzb" + strings.Repeat("a", 30), false},
		{"google short", ProviderGoogle, "AIza123", false},
		{"deepseek ok", ProviderDeepSeek, deepKey, true},
		{"deepseek short", ProviderDeepSeek, "sk-abc", false},
		{"deepseek long", ProviderDeepSeek, "sk-" + strings.Repeat("a", 200), false},
		{"deepseek no prefix", ProviderDeepSeek, strings.Repeat("a", 30), false},
		{"other ok", ProviderOther, otherKey, true},
		{"other space", ProviderOther, "tok_ " + strings.Repeat("Q", 20), false},
		{"other newline", ProviderOther, "tok_\n" + strings.Repeat("Q", 20), false},
		{"other short", ProviderOther, "short", false},
		{"other non-ascii", ProviderOther, strings.Repeat("é", 20), false},
		{"unknown provider", "mistral", otherKey, false},
		{"openai space", ProviderOpenAI, "sk-" + strings.Repeat("a", 20) + " " + strings.Repeat("b", 20), false},
	}
	for _, c := range cases {
		err := ValidateProviderKey(c.prov, c.key)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v", c.name, err)
		}
		if err != nil && c.key != "" && len(c.key) > 8 && strings.Contains(err.Error(), c.key[3:]) {
			t.Errorf("%s: error echoes the key", c.name)
		}
	}
}

func TestLabel(t *testing.T) {
	if l, err := ValidateLabel("  promo Dec "); err != nil || l != "promo Dec" {
		t.Fatalf("%q %v", l, err)
	}
	if _, err := ValidateLabel(strings.Repeat("ก", 61)); err == nil {
		t.Error("61 runes accepted")
	}
	if _, err := ValidateLabel(strings.Repeat("ก", 60)); err != nil {
		t.Errorf("60 runes refused: %v", err)
	}
	if _, err := ValidateLabel("a\x07b"); err == nil {
		t.Error("control char accepted")
	}
}

func TestAddListActiveRemove(t *testing.T) {
	s := newStore(t)
	a, err := s.AddKey(ProviderAnthropic, "work", testKey)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddKey(ProviderAnthropic, "promo Dec", antKey2)
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.AddKey(ProviderOpenAI, "", oaiKey)
	if err != nil {
		t.Fatal(err)
	}
	if !idRE.MatchString(a.ID) || a.ID == b.ID {
		t.Fatalf("ids %q %q", a.ID, b.ID)
	}
	es, act := s.Keys()
	if len(es) != 3 || act[ProviderAnthropic] != a.ID || act[ProviderOpenAI] != o.ID || act[ProviderGoogle] != "" {
		t.Fatalf("entries %v active %v", es, act)
	}
	if a.Last4 != testKey[len(testKey)-4:] {
		t.Errorf("last4 %q", a.Last4)
	}
	// duplicates are refused without echo
	if _, err := s.AddKey(ProviderAnthropic, "again", testKey); err == nil || strings.Contains(err.Error(), testKey[10:30]) {
		t.Errorf("duplicate: %v", err)
	}
	// switch active; the runner now uses b
	if err := s.SetActive(b.ID); err != nil {
		t.Fatal(err)
	}
	if got := s.key(); got != antKey2 {
		t.Error("active switch did not change the key jobs use")
	}
	if err := s.SetActive("0123456789abcdef"); err != ErrKeyNotFound {
		t.Errorf("unknown id: %v", err)
	}
	// files: 0600 in a 0700 dir, secret only in its own file
	st, err := os.Stat(filepath.Join(s.keysDir(), a.ID))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret file %v %v", st, err)
	}
	if d, _ := os.Stat(s.keysDir()); d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode().Perm())
	}
	idx, _ := os.ReadFile(filepath.Join(s.keysDir(), "index.json"))
	for _, k := range []string{testKey, antKey2, oaiKey} {
		if strings.Contains(string(idx), k[8:30]) {
			t.Fatal("index.json holds a secret")
		}
	}
	// removing the active key goes back to the login; no silent promotion
	if err := s.RemoveKeyByID(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, act := s.Keys(); act[ProviderAnthropic] != "" {
		t.Error("another key was promoted")
	}
	if s.key() != "" {
		t.Error("a key is still used")
	}
	if _, err := os.Stat(filepath.Join(s.keysDir(), b.ID)); err == nil {
		t.Error("secret file left behind")
	}
	if err := s.RemoveKeyByID(b.ID); err != ErrKeyNotFound {
		t.Errorf("second remove: %v", err)
	}
	if err := s.RemoveKeyByID("../index.json"); err != ErrKeyNotFound {
		t.Errorf("path id: %v", err)
	}
	// provider mismatch in the validation of AddKey
	if _, err := s.AddKey(ProviderGoogle, "", oaiKey); err == nil {
		t.Error("openai key accepted as google")
	}
}

func TestMigratesSingleKeyFile(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(filepath.Join(s.Dir, "key"), []byte(testKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	es, act := s.Keys()
	if len(es) != 1 || es[0].Provider != ProviderAnthropic || es[0].Last4 != testKey[len(testKey)-4:] || act[ProviderAnthropic] != es[0].ID {
		t.Fatalf("migrated: %v %v", es, act)
	}
	if s.key() != testKey {
		t.Fatal("the key was lost")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "key")); err == nil {
		t.Error("the old file is still there")
	}
	// idempotent
	if es2, _ := s.Keys(); len(es2) != 1 || es2[0].ID != es[0].ID {
		t.Error("migrated twice")
	}
	// an invalid legacy file is left alone
	s2 := newStore(t)
	_ = os.WriteFile(filepath.Join(s2.Dir, "key"), []byte("garbage"), 0o600)
	if es, _ := s2.Keys(); len(es) != 0 {
		t.Error("invalid legacy key imported")
	}
}

func TestLegacySetKeyReplacesActiveAnthropic(t *testing.T) {
	s := newStore(t)
	_ = s.SetKey(testKey)
	_ = s.SetKey(antKey2)
	es, _ := s.Keys()
	if len(es) != 1 || s.key() != antKey2 {
		t.Fatalf("%v", es)
	}
	_ = s.SetKey(antKey2) // same key again: still one
	if es, _ := s.Keys(); len(es) != 1 {
		t.Fatal("duplicate on re-set")
	}
}

func TestJobsUseTheChosenKeyAndLedgerIsPerProviderAndKey(t *testing.T) {
	s := newStore(t)
	a, _ := s.AddKey(ProviderAnthropic, "a", testKey)
	b, _ := s.AddKey(ProviderAnthropic, "b", antKey2)
	_, _ = s.AddKey(ProviderOpenAI, "o", oaiKey)
	_ = s.SetConfig(Config{PerJobUSD: 5, DailyCapUSD: 6, MaxConcurrent: 2, Model: "opus"})
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":2,"result":"x"}`), Home: "/h", Now: time.Now}

	res, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "a"})
	if err != nil || res.KeyID != a.ID || res.Provider != ProviderAnthropic {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(string(cp.settings), filepath.Join(s.keysDir(), a.ID)) {
		t.Error("helper does not read the active key's file")
	}
	res, err = r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "b", KeyID: b.ID})
	if err != nil || res.KeyID != b.ID {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(string(cp.settings), filepath.Join(s.keysDir(), b.ID)) {
		t.Error("helper does not read the chosen key's file")
	}
	sum := s.Summary(time.Now())
	byID := map[string]KeyView{}
	for _, k := range sum.Keys {
		byID[k.ID] = k
	}
	if byID[a.ID].SpentMonth != 2 || byID[b.ID].SpentMonth != 2 || !byID[a.ID].Active || byID[b.ID].Active {
		t.Errorf("per-key spend %+v", sum.Keys)
	}
	for _, p := range sum.Providers {
		switch p.Provider {
		case ProviderAnthropic:
			if p.SpentToday != 4 || p.UsingLogin || !p.Runner {
				t.Errorf("anthropic %+v", p)
			}
		case ProviderOpenAI:
			if p.SpentToday != 0 || p.Runner || p.UsingLogin {
				t.Errorf("openai %+v", p)
			}
		case ProviderGoogle:
			if !p.UsingLogin {
				t.Errorf("google %+v", p)
			}
		}
	}
	// the daily cap is per provider: 4 of 6 spent -> next budget clamped to 2
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "c"}); err != nil {
		t.Fatal(err)
	}
	if got := argAfter(cp.cmd.Argv, "--max-budget-usd"); got != "2" {
		t.Errorf("clamp %q", got)
	}
	// unknown or foreign key ids
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "d", KeyID: "0123456789abcdef"}); err != ErrKeyNotFound {
		t.Errorf("unknown id: %v", err)
	}
}

func TestOtherProvidersHaveNoRunner(t *testing.T) {
	s := newStore(t)
	_, _ = s.AddKey(ProviderOpenAI, "o", oaiKey)
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":1,"result":"x"}`), Home: "/h"}
	for _, p := range []string{ProviderOpenAI, ProviderGoogle, ProviderDeepSeek, ProviderOther} {
		if _, err := r.Prepare(Job{Root: root, Dir: root, Prompt: "x", Provider: p}); err != ErrNoRunner {
			t.Errorf("%s: %v", p, err)
		}
	}
	if cp.cmd.Argv != nil {
		t.Fatal("a process was started")
	}
	if _, err := r.Prepare(Job{Root: root, Dir: root, Prompt: "x", Provider: "mistral"}); err == nil || err == ErrNoRunner {
		t.Errorf("unknown provider: %v", err)
	}
	if s.Summary(time.Now()).Running != 0 {
		t.Error("a slot was taken")
	}
}

func TestChildEnvDropsOtherProvidersAndNoKeyInArgvOrEnv(t *testing.T) {
	s := newStore(t)
	_, _ = s.AddKey(ProviderAnthropic, "a", testKey)
	_, _ = s.AddKey(ProviderOpenAI, "o", oaiKey)
	_, _ = s.AddKey(ProviderDeepSeek, "d", deepKey)
	for _, v := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "DEEPSEEK_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(v, "leak-"+v)
	}
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":1,"result":"x"}`), Home: "/h"}
	if _, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(cp.cmd.Argv, "\n") + "\n" + strings.Join(cp.cmd.Env, "\n") + string(cp.settings)
	for _, bad := range []string{"leak-", testKey, oaiKey, deepKey} {
		if strings.Contains(all, bad) {
			t.Errorf("%q reaches the child", bad)
		}
	}
	// without any Anthropic key the other providers' variables are still removed
	s2 := newStore(t)
	_, _ = s2.AddKey(ProviderOpenAI, "o", oaiKey)
	r2 := &Runner{Store: s2, Exec: fakeExec(t, &cp, `{"total_cost_usd":1,"result":"x"}`), Home: "/h"}
	if _, err := r2.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cp.cmd.Env, "\n"), "leak-OPENAI") || strings.Contains(strings.Join(cp.cmd.Env, "\n"), "leak-GEMINI") {
		t.Error("other provider variable kept on the login path")
	}
	if strings.Contains(string(cp.settings), "apiKeyHelper") {
		t.Error("helper set though no Anthropic key is active")
	}
}

func TestOtherStoredKeysAreRedactedFromOutput(t *testing.T) {
	s := newStore(t)
	_, _ = s.AddKey(ProviderAnthropic, "a", testKey)
	_, _ = s.AddKey(ProviderOpenAI, "o", oaiKey)
	root := newWorkspace(t)
	var cp captured
	r := &Runner{Store: s, Exec: fakeExec(t, &cp, `{"total_cost_usd":1,"result":"here `+oaiKey+`"}`), Home: "/h"}
	res, err := r.Run(context.Background(), Job{Root: root, Dir: root, Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(res.ResultPath)
	if strings.Contains(string(b), oaiKey) || strings.Contains(res.Text, oaiKey) {
		t.Error("a stored key of another provider is in the result")
	}
}

func TestOldLedgerMigratesToAnthropic(t *testing.T) {
	s := newStore(t)
	day := dayKey(time.Now())
	_ = os.WriteFile(filepath.Join(s.Dir, "ledger.json"), []byte(`{"days":{"`+day+`":3.5},"entries":[],"running":{}}`), 0o600)
	for _, p := range s.Summary(time.Now()).Providers {
		if p.Provider == ProviderAnthropic && p.SpentToday != 3.5 {
			t.Errorf("anthropic spent %v", p.SpentToday)
		}
	}
}
