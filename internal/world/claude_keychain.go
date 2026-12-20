// internal/world/claude_keychain.go
//
// Making a web Claude sign-in the one Claude Code uses on macOS.
//
// Claude Code saves a new login with `security -i` (add-generic-password -U)
// over the keychain item it reads first. When that update is refused (the
// item asks for a prompt nobody can answer: CSSMERR_CSP_NO_USER_INTERACTION
// from a launchd service while the Mac is locked, or an item whose access
// list does not take /usr/bin/security without asking), Claude Code writes
// ~/.claude/.credentials.json instead and keeps reading the old item.
//
// Deleting an item and creating a new one asks for no prompt on an unlocked
// login keychain (measured from this service's launchd context, v1.26.2), so
// the stale item is not updated but replaced: its content is first kept as
// "<service>.aiagent-backup", then it is deleted, and a new item, created by
// /usr/bin/security like Claude Code's own, gets the web login. If the new
// item cannot be created, Claude Code, finding no item, reads the file: the
// web login is used either way. The secret is typed on `security -i`'s
// stdin, never put in an argv (ps shows argv to every user).
package world

import (
	"context"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// SecurityRunner runs macOS's security tool with args and stdin.
type SecurityRunner func(ctx context.Context, stdin []byte, args ...string) ([]byte, error)

// MacSecurity runs /usr/bin/security.
func MacSecurity(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, macSecurity, args...)
	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
	}
	return cmd.CombinedOutput()
}

// securityLineMax is the longest line `security -i` reads (Claude Code's own
// limit); a longer one would have to go in an argv, which is refused here.
const securityLineMax = 4032

// claudeBackupSuffix names the item that keeps the replaced login.
const claudeBackupSuffix = ".aiagent-backup"

var errKeychainUnavailable = &APIError{409, "AIAGENT_NO_KEYCHAIN", "เครื่องนี้ไม่มี macOS Keychain ไม่ต้องสลับ"}

func (c *Collector) security(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.ClaudeSecurity(cctx, stdin, args...)
}

// keychainAdd creates a generic password item from secret, on stdin.
func (c *Collector) keychainAdd(ctx context.Context, service, account string, secret []byte) error {
	line := `add-generic-password -a "` + account + `" -s "` + service + `" -X ` + hex.EncodeToString(secret) + "\n"
	if len(line) > securityLineMax {
		return errors.New("credentials too long for security -i")
	}
	_, err := c.security(ctx, []byte(line), "-i")
	return err
}

// keychainDelete removes an item; an absent item is not an error.
func (c *Collector) keychainDelete(ctx context.Context, service, account string) error {
	if _, err := c.security(ctx, nil, "find-generic-password", "-a", account, "-s", service); err != nil {
		return nil
	}
	_, err := c.security(ctx, nil, "delete-generic-password", "-a", account, "-s", service)
	return err
}

// UseClaudeFileLogin makes the login in Claude Code's credentials file, whose
// key the caller saw (the Accounts page), the one Claude Code uses: it
// replaces a keychain item holding another login, keeping that one as a
// backup item. It answers where the login now is (keychain, or file when the
// keychain took no new item).
func (c *Collector) UseClaudeFileLogin(ctx context.Context, key string) (ClaudeLogin, error) {
	if c.ClaudeSecurity == nil || c.ClaudeKeychain == nil {
		return ClaudeLogin{}, errKeychainUnavailable
	}
	r := c.claudeCreds()
	if r.getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return ClaudeLogin{}, ErrConflict("Claude Code ใช้ CLAUDE_CODE_OAUTH_TOKEN อยู่ ไม่ได้ใช้ login ที่บันทึกไว้")
	}
	dir, _ := r.configDir()
	file := filepath.Join(dir, ".credentials.json")
	fileRaw, err := os.ReadFile(file)
	if err != nil {
		return ClaudeLogin{}, ErrConflict("ไม่มี login ในไฟล์ ~/.claude/.credentials.json")
	}
	fl, ok := parseLogin("file", fileRaw)
	if !ok || fl.Key != key {
		return ClaudeLogin{}, ErrConflict("login ในไฟล์เปลี่ยนไปแล้ว ให้รีเฟรชหน้านี้แล้วลองใหม่")
	}
	return c.replaceKeychainLogin(ctx, r, file, fileRaw, fl)
}

func (c *Collector) replaceKeychainLogin(ctx context.Context, r ClaudeCreds, file string, fileRaw []byte, fl ClaudeLogin) (ClaudeLogin, error) {
	service, account := r.keychainService(), r.keychainAccount()
	defer func() { // the quota and Accounts page read the switch at once
		c.claudeMu.Lock()
		c.claudeAt = time.Time{}
		c.claudeMu.Unlock()
	}()
	if old, ok := r.Keychain(service, account); ok {
		if ol, ok := parseLogin("keychain", old); ok && ol.Key == fl.Key {
			return c.dropFileCopy(r, file, fl), nil
		}
		// keep the stale login before it goes; no backup, no change
		if err := c.keychainDelete(ctx, service+claudeBackupSuffix, account); err != nil {
			log.Printf("claude keychain: old backup item not removed: %v", err)
			return ClaudeLogin{}, &APIError{statusShown, "AIAGENT_KEYCHAIN_FAILED", "Keychain ไม่ยอมให้แทนที่สำเนาสำรองเดิม (ปลดล็อก Mac แล้วลองใหม่)"}
		}
		if err := c.keychainAdd(ctx, service+claudeBackupSuffix, account, []byte(strings.TrimSpace(string(old)))); err != nil {
			log.Printf("claude keychain: backup not written: %v", err)
			return ClaudeLogin{}, &APIError{statusShown, "AIAGENT_KEYCHAIN_FAILED", "Keychain ไม่ยอมให้เก็บสำรอง login เดิม จึงยังไม่เปลี่ยน (ปลดล็อก Mac แล้วลองใหม่)"}
		}
		if _, err := c.security(ctx, nil, "delete-generic-password", "-a", account, "-s", service); err != nil {
			log.Printf("claude keychain: stale item not deleted: %v", err)
			return ClaudeLogin{}, &APIError{statusShown, "AIAGENT_KEYCHAIN_FAILED", "Keychain ไม่ยอมให้ลบ login เดิม (ปลดล็อก Mac แล้วลองใหม่)"}
		}
	}
	if err := c.keychainAdd(ctx, service, account, []byte(strings.TrimSpace(string(fileRaw)))); err != nil {
		// no item: Claude Code reads the file, which holds the web login
		log.Printf("claude keychain: new item not written, Claude Code uses the file: %v", err)
		fl.InUse = true
		return fl, nil
	}
	if got, ok := r.Keychain(service, account); !ok {
		fl.InUse = true
		return fl, nil
	} else if l, ok := parseLogin("keychain", got); !ok || l.Key != fl.Key {
		// never leave an item that hides the file's login
		_, _ = c.security(ctx, nil, "delete-generic-password", "-a", account, "-s", service)
		fl.InUse = true
		return fl, nil
	}
	return c.dropFileCopy(r, file, fl), nil
}

// dropFileCopy removes the plaintext copy of a login the keychain now holds,
// as Claude Code does after its own keychain write.
func (c *Collector) dropFileCopy(r ClaudeCreds, file string, fl ClaudeLogin) ClaudeLogin {
	if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		log.Printf("claude keychain: credentials file not removed: %v", err)
	}
	fl.Where, fl.InUse = "keychain", true
	return fl
}

// claudeSignedIn runs when a web Claude sign-in ended well: a login Claude
// Code wrote to the file during that sign-in (because the keychain refused
// it) replaces the keychain's older one. A file older than the sign-in is a
// leftover and is never used.
func (c *Collector) claudeSignedIn(ctx context.Context) {
	c.claudeMu.Lock()
	started := c.claudeLoginAt
	c.claudeLoginAt = time.Time{}
	c.claudeMu.Unlock()
	if started.IsZero() || c.ClaudeSecurity == nil || c.ClaudeKeychain == nil {
		return
	}
	r := c.claudeCreds()
	if r.getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return
	}
	dir, _ := r.configDir()
	file := filepath.Join(dir, ".credentials.json")
	fi, err := os.Stat(file)
	if err != nil || fi.ModTime().Before(started) {
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return
	}
	fl, ok := parseLogin("file", raw)
	if !ok {
		return
	}
	if _, err := c.replaceKeychainLogin(ctx, r, file, raw, fl); err != nil {
		log.Printf("claude keychain: web sign-in not switched: %v", err)
	}
}
