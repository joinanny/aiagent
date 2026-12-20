// internal/aiagent/claude_account.go
//
// Which Claude sign-in a Claude Code process uses, told apart by a short key
// derived from its access token. The key is a truncated SHA-256 of the token:
// it can be compared, never turned back into the token, and the token itself
// is never kept, logged or returned.
//
// Claude Code's own order (2.1.x): CLAUDE_CODE_OAUTH_TOKEN, then the saved
// claude.ai login. On macOS the saved login is the login keychain item
// "Claude Code-credentials" (account $USER) and only when that item is absent
// or unreadable the file <config dir>/.credentials.json; elsewhere only the
// file. When the keychain cannot be written (a process with no way to show the
// keychain's permission prompt, like one started by a launchd agent) Claude
// Code saves a new login to the file and leaves the old keychain item in
// place, so the file and the keychain can hold different accounts.
package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ClaudeLogin is one saved Claude sign-in, without its secret.
type ClaudeLogin struct {
	Where string `json:"where"`          // env | keychain | file
	Key   string `json:"key"`            // ClaudeAccountKey of its access token
	Plan  string `json:"plan,omitempty"` // e.g. "max · default_claude_max_5x"
	InUse bool   `json:"inUse"`          // the one Claude Code sessions use
}

// ClaudeCreds looks up sign-ins the way a Claude Code process with this
// environment and home would.
type ClaudeCreds struct {
	Getenv func(string) string
	Home   string
	// Keychain reads a macOS generic password (service, account); nil where
	// there is no keychain.
	Keychain func(service, account string) ([]byte, bool)
}

// ClaudeAccountKey is the non-reversible key of a sign-in ("" for none).
func ClaudeAccountKey(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("aiagent-claude-account\x00" + token))
	return hex.EncodeToString(sum[:8])
}

var keychainUserRE = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func (r ClaudeCreds) getenv(k string) string {
	if r.Getenv == nil {
		return os.Getenv(k)
	}
	return r.Getenv(k)
}

// configDir is where Claude Code keeps its files, and custom says it was moved
// (which also gives the keychain item its own name).
func (r ClaudeCreds) configDir() (dir string, custom bool) {
	if d, ok := r.lookup("CLAUDE_SECURESTORAGE_CONFIG_DIR"); ok {
		if d == "" {
			return filepath.Join(r.Home, ".claude"), false
		}
		return d, true
	}
	if d := r.getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, true
	}
	return filepath.Join(r.Home, ".claude"), false
}

func (r ClaudeCreds) lookup(k string) (string, bool) {
	if r.Getenv == nil {
		return os.LookupEnv(k)
	}
	v := r.Getenv(k)
	return v, v != ""
}

func (r ClaudeCreds) keychainService() string {
	dir, custom := r.configDir()
	if !custom {
		return "Claude Code-credentials"
	}
	sum := sha256.Sum256([]byte(dir))
	return "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
}

func (r ClaudeCreds) keychainAccount() string {
	u := r.getenv("USER")
	if !keychainUserRE.MatchString(u) {
		return "claude-code-user"
	}
	return u
}

// parseLogin reads Claude Code's stored credentials JSON.
func parseLogin(where string, raw []byte) (ClaudeLogin, bool) {
	var c struct {
		OAuth *struct {
			AccessToken      string `json:"accessToken"`
			SubscriptionType string `json:"subscriptionType"`
			RateLimitTier    string `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &c) != nil || c.OAuth == nil || c.OAuth.AccessToken == "" {
		return ClaudeLogin{}, false
	}
	plan := []string{}
	for _, s := range []string{c.OAuth.SubscriptionType, c.OAuth.RateLimitTier} {
		if s != "" {
			plan = append(plan, truncateRunes(s, 60))
		}
	}
	return ClaudeLogin{Where: where, Key: ClaudeAccountKey(c.OAuth.AccessToken), Plan: strings.Join(plan, " · ")}, true
}

// Stored returns the saved logins: the keychain item (macOS) and the file.
func (r ClaudeCreds) Stored() (keychain, file *ClaudeLogin) {
	if r.Keychain != nil {
		if raw, ok := r.Keychain(r.keychainService(), r.keychainAccount()); ok {
			if l, ok := parseLogin("keychain", raw); ok {
				keychain = &l
			}
		}
	}
	dir, _ := r.configDir()
	if raw, err := os.ReadFile(filepath.Join(dir, ".credentials.json")); err == nil {
		if l, ok := parseLogin("file", raw); ok {
			file = &l
		}
	}
	return keychain, file
}

// Current is the sign-in Claude Code would use; false when there is none.
func (r ClaudeCreds) Current() (ClaudeLogin, bool) {
	if t := r.getenv("CLAUDE_CODE_OAUTH_TOKEN"); t != "" {
		return ClaudeLogin{Where: "env", Key: ClaudeAccountKey(t), InUse: true}, true
	}
	kc, file := r.Stored()
	for _, l := range []*ClaudeLogin{kc, file} {
		if l != nil {
			l.InUse = true
			return *l, true
		}
	}
	return ClaudeLogin{}, false
}

// MacKeychain reads a generic password with macOS's security tool, the way
// Claude Code does. The secret goes only to the caller; errors say nothing.
func MacKeychain(service, account string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, macSecurity, "find-generic-password", "-a", account, "-w", "-s", service).Output()
	return out, err == nil && len(out) > 0
}

// claudeCreds is the lookup for the instance's own Claude Code: the service's
// environment (in a room without a leftover token, as claudeArgv runs it)
// and home.
func (c *Collector) claudeCreds() ClaudeCreds {
	return c.claudeCredsWith(!c.roomDropsEnvToken())
}

// claudeCredsWith is the lookup with or without CLAUDE_CODE_OAUTH_TOKEN.
func (c *Collector) claudeCredsWith(token bool) ClaudeCreds {
	env := c.getenv
	if !token {
		env = func(k string) string {
			if k == "CLAUDE_CODE_OAUTH_TOKEN" {
				return ""
			}
			return c.getenv(k)
		}
	}
	return ClaudeCreds{Getenv: env, Home: c.serviceHome(), Keychain: c.ClaudeKeychain}
}

// claudeKeyTTL spaces out keychain reads (Claude Code caches its own for 30s).
const claudeKeyTTL = 30 * time.Second

// currentClaude is the instance's current sign-in, read at most every
// claudeKeyTTL.
func (c *Collector) currentClaude(now time.Time) (ClaudeLogin, bool) {
	c.claudeMu.Lock()
	defer c.claudeMu.Unlock()
	if c.claudeAt.IsZero() || now.Sub(c.claudeAt) >= claudeKeyTTL || now.Before(c.claudeAt) {
		c.claudeCur, c.claudeKnown = c.claudeCreds().Current()
		c.claudeAt = now
	}
	return c.claudeCur, c.claudeKnown
}

// claudeLogins lists both saved logins when they are different accounts
// (keychain first: the one Claude Code uses), nil otherwise.
func (c *Collector) claudeLogins() []ClaudeLogin {
	r := c.claudeCreds()
	if r.getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return nil
	}
	kc, file := r.Stored()
	if kc == nil || file == nil || kc.Key == file.Key {
		return nil
	}
	kc.InUse = true
	return []ClaudeLogin{*kc, *file}
}
