package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// credsJSON is what Claude Code stores for a claude.ai sign-in (keychain item
// or ~/.claude/.credentials.json).
func credsJSON(token, tier string) string {
	return `{"claudeAiOauth":{"accessToken":"` + token + `","refreshToken":"r-` + token + `","subscriptionType":"max","rateLimitTier":"` + tier + `"}}`
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// TestClaudeCredsPrecedence: the sign-in found is the one Claude Code itself
// would use: CLAUDE_CODE_OAUTH_TOKEN, then (macOS) the keychain item, then the
// credentials file.
func TestClaudeCredsPrecedence(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), credsJSON("file-tok", "default_claude_max_5x"))
	cfgDir := t.TempDir()
	writeFile(t, filepath.Join(cfgDir, ".credentials.json"), credsJSON("cfg-tok", "default_claude_max_5x"))
	keychain := func(items map[string]string) func(service, account string) ([]byte, bool) {
		return func(service, account string) ([]byte, bool) {
			v, ok := items[service+"/"+account]
			return []byte(v), ok
		}
	}
	userEnv := map[string]string{"USER": "dev"}
	tests := []struct {
		name      string
		env       map[string]string
		keychain  func(string, string) ([]byte, bool)
		wantToken string
		wantWhere string
	}{
		{"env token wins", map[string]string{"USER": "dev", "CLAUDE_CODE_OAUTH_TOKEN": "env-tok"}, keychain(map[string]string{"Claude Code-credentials/dev": credsJSON("kc-tok", "x")}), "env-tok", "env"},
		{"keychain before file", userEnv, keychain(map[string]string{"Claude Code-credentials/dev": credsJSON("kc-tok", "default_claude_max_20x")}), "kc-tok", "keychain"},
		{"no keychain item: file", userEnv, keychain(nil), "file-tok", "file"},
		{"linux: file", userEnv, nil, "file-tok", "file"},
		{"CLAUDE_CONFIG_DIR: own file and own keychain item", map[string]string{"USER": "dev", "CLAUDE_CONFIG_DIR": cfgDir}, keychain(map[string]string{"Claude Code-credentials/dev": credsJSON("kc-tok", "x")}), "cfg-tok", "file"},
		{"odd USER name uses claude-code-user", map[string]string{"USER": "a b"}, keychain(map[string]string{"Claude Code-credentials/claude-code-user": credsJSON("kc-tok", "x")}), "kc-tok", "keychain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ClaudeCreds{Getenv: envOf(tt.env), Home: home, Keychain: tt.keychain}.Current()
			if !ok {
				t.Fatal("no sign-in found")
			}
			if got.Where != tt.wantWhere || got.Key != ClaudeAccountKey(tt.wantToken) {
				t.Fatalf("got %+v, want %s from %s", got, ClaudeAccountKey(tt.wantToken), tt.wantWhere)
			}
		})
	}
	// the keychain item of a CLAUDE_CONFIG_DIR is its own (suffixed) one
	sum := ClaudeCreds{Getenv: envOf(map[string]string{"USER": "dev", "CLAUDE_CONFIG_DIR": cfgDir})}.keychainService()
	if !strings.HasPrefix(sum, "Claude Code-credentials-") || len(sum) != len("Claude Code-credentials-")+8 {
		t.Fatalf("service = %q", sum)
	}
}

// TestClaudeAccountKeyIsNotTheToken: the key is short, stable and does not
// carry the token.
func TestClaudeAccountKeyIsNotTheToken(t *testing.T) {
	k := ClaudeAccountKey("sk-ant-oat01-secret-value")
	if len(k) != 16 || strings.Contains(k, "secret") || k != ClaudeAccountKey("sk-ant-oat01-secret-value") || k == ClaudeAccountKey("other") {
		t.Fatalf("key = %q", k)
	}
	if ClaudeAccountKey("") != "" {
		t.Fatal("empty token has a key")
	}
}

func statusIn(used int) string {
	return fmt.Sprintf(`{"model":{"display_name":"Opus 5.5"},"rate_limits":{"seven_day":{"used_percentage":%d}}}`, used)
}

// TestStatuslineKeepsReadingsPerAccount: two accounts on one home write two
// readings; neither overwrites the other, and no token reaches the disk.
func TestStatuslineKeepsReadingsPerAccount(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	a, b := ClaudeAccountKey("tok-a"), ClaudeAccountKey("tok-b")
	if err := RunStatusline(strings.NewReader(statusIn(40)), io.Discard, e.home, a, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := RunStatusline(strings.NewReader(statusIn(97)), io.Discard, e.home, b, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]float64{a: 40, b: 97} {
		raw, err := os.ReadFile(filepath.Join(e.home, ".claude", "aiagent-usage", key+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var u ClaudeUsage
		if json.Unmarshal(raw, &u) != nil || u.Account != key || u.SevenDay == nil || u.SevenDay.UsedPercent != want {
			t.Fatalf("reading of %s = %s", key, raw)
		}
		if strings.Contains(string(raw), "tok-") {
			t.Fatalf("token on disk: %s", raw)
		}
	}
}

// TestQuotaShowsSignedInAccount: the newest reading belongs to another
// account (a process run with another token); the quota shown is the one of
// the account the instance is signed in as.
func TestQuotaShowsSignedInAccount(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	writeFile(t, filepath.Join(e.home, ".claude", ".credentials.json"), credsJSON("tok-a", "default_claude_max_5x"))
	_ = RunStatusline(strings.NewReader(statusIn(40)), io.Discard, e.home, ClaudeAccountKey("tok-a"), now.Add(-2*time.Minute))
	_ = RunStatusline(strings.NewReader(statusIn(97)), io.Discard, e.home, ClaudeAccountKey("tok-b"), now.Add(-time.Minute))
	qs := e.col.claudeQuotas(now)
	if len(qs) != 1 || qs[0].UsedPercent == nil || *qs[0].UsedPercent != 40 {
		t.Fatalf("quotas = %+v", qs)
	}
}

// TestQuotaWaitsForNewAccount: signed in as an account with no reading yet,
// readings of other accounts are not shown as current.
func TestQuotaWaitsForNewAccount(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	_ = RunStatusline(strings.NewReader(statusIn(97)), io.Discard, e.home, ClaudeAccountKey("tok-old"), now.Add(-time.Minute))
	writeFile(t, filepath.Join(e.home, ".claude", ".credentials.json"), credsJSON("tok-new", "default_claude_max_5x"))
	qs := e.col.claudeQuotas(now)
	if len(qs) != 1 || qs[0].Confidence != "unknown" || !strings.Contains(qs[0].Source, "waiting for the first reading") {
		t.Fatalf("quotas = %+v", qs)
	}
}

// TestQuotaUsesKeychainAccountOnMac: on macOS Claude Code uses the keychain
// sign-in before the file, so the quota shown is the keychain account's.
func TestQuotaUsesKeychainAccountOnMac(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	writeFile(t, filepath.Join(e.home, ".claude", ".credentials.json"), credsJSON("tok-file", "default_claude_max_5x"))
	e.col.ClaudeKeychain = func(service, account string) ([]byte, bool) {
		return []byte(credsJSON("tok-kc", "default_claude_max_20x")), service == "Claude Code-credentials"
	}
	_ = RunStatusline(strings.NewReader(statusIn(97)), io.Discard, e.home, ClaudeAccountKey("tok-kc"), now.Add(-2*time.Minute))
	_ = RunStatusline(strings.NewReader(statusIn(10)), io.Discard, e.home, ClaudeAccountKey("tok-file"), now.Add(-time.Minute))
	qs := e.col.claudeQuotas(now)
	if len(qs) != 1 || qs[0].UsedPercent == nil || *qs[0].UsedPercent != 97 {
		t.Fatalf("quotas = %+v", qs)
	}
}

// TestAccountsShowsBothLoginsWhenTheyDiffer: the web login on macOS can land
// in the credentials file while Claude Code keeps using the keychain item.
// The Accounts page says so instead of naming one account.
func TestAccountsShowsBothLoginsWhenTheyDiffer(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.home, ".claude", ".credentials.json"), credsJSON("tok-file", "default_claude_max_5x"))
	e.col.ClaudeKeychain = func(service, account string) ([]byte, bool) {
		return []byte(credsJSON("tok-kc", "default_claude_max_20x")), true
	}
	a := e.col.claudeAccount(context.Background())
	if len(a.Logins) != 2 {
		t.Fatalf("logins = %+v", a.Logins)
	}
	kc, file := a.Logins[0], a.Logins[1]
	if kc.Where != "keychain" || !kc.InUse || !strings.Contains(kc.Plan, "max_20x") || file.Where != "file" || file.InUse || !strings.Contains(file.Plan, "max_5x") {
		t.Fatalf("logins = %+v", a.Logins)
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "tok-") {
		t.Fatalf("token in the account: %s", raw)
	}
	// the same sign-in in both places is one login: nothing to warn about
	e.col.ClaudeKeychain = func(service, account string) ([]byte, bool) {
		return []byte(credsJSON("tok-file", "default_claude_max_5x")), true
	}
	if a := e.col.claudeAccount(context.Background()); len(a.Logins) != 0 {
		t.Fatalf("same login listed twice: %+v", a.Logins)
	}
}
