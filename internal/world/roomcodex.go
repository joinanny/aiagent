// internal/world/roomcodex.go
//
// A room inherits the root admin's Codex through an OpenAI API key
// (ownaccounts.go). Root's own Codex sign-in (ChatGPT, ~/.codex/auth.json) is
// never handed down: its refresh token is replaced at each use, so a second
// holder would sign root out. An API key has no refresh: a room can use it
// and never change it.
//
// The admin enters the key once on the web (POST /accounts/codex/api-key);
// the main service keeps it in its own state folder, 0600, root only
// (codexKeyFile). Root's ~/.codex is not touched, so root's own Codex keeps
// its ChatGPT sign-in. `aiagent room-env-sync` (root, every minute) reads the
// key and hands it to every inheriting room through `aiagent
// room-codex-write`, which runs as the room's user with the key on stdin
// (never in argv, never through the API) and writes ~/.codex/auth.json in the
// form `codex login --with-api-key` writes it (Codex 0.142.5 and 0.172.0):
//
//	{"auth_mode": "apikey", "OPENAI_API_KEY": "sk-..."}
//
// The room's own Codex login, if any, is kept aside in ~/.codex/auth.own.json
// and put back when the room turns "use my own AI accounts" on.
// ~/.codex/.aiagent-inherited marks a home that inherits and holds the SHA-256
// of the file it was handed, so a login the room makes itself meanwhile is
// told apart from root's and never overwritten.
package world

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	codexAuthName    = "auth.json"
	codexOwnName     = "auth.own.json"
	codexInheritMark = ".aiagent-inherited"
	// codexKeyFile is root's key for the rooms, in the main service's state
	// folder.
	codexKeyFile = "codex-api-key"
)

// codexKeyRE: an OpenAI API key (sk-..., sk-proj-..., sk-svcacct-...).
var codexKeyRE = regexp.MustCompile(`^sk-[A-Za-z0-9_-]{20,400}$`)

// codexAPIKeyAuth is auth.json as `codex login --with-api-key` writes it.
func codexAPIKeyAuth(key string) []byte {
	b, _ := json.MarshalIndent(struct {
		Mode string `json:"auth_mode"`
		Key  string `json:"OPENAI_API_KEY"`
	}{"apikey", key}, "", "  ")
	return b
}

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// RoomInheritsCodex reports that home holds root's key (or waits for one).
func RoomInheritsCodex(home string) bool {
	_, err := os.Lstat(filepath.Join(home, ".codex", codexInheritMark))
	return err == nil
}

// handedCodex reports that cur is the file root's key was handed down in.
func handedCodex(home string, cur []byte) bool {
	m, err := os.ReadFile(filepath.Join(home, ".codex", codexInheritMark))
	return err == nil && strings.TrimSpace(string(m)) == sumHex(cur)
}

// ApplyRoomCodex makes the room's home inherit root's API key (key; "" when
// root has none) or use its own Codex login again. It runs as the room's
// user.
func ApplyRoomCodex(home string, inherit bool, key string) error {
	dir := filepath.Join(home, ".codex")
	auth, own, mark := filepath.Join(dir, codexAuthName), filepath.Join(dir, codexOwnName), filepath.Join(dir, codexInheritMark)
	cur, err := os.ReadFile(auth)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := err == nil
	ours := have && RoomInheritsCodex(home) && (handedCodex(home, cur) || key != "" && bytes.Equal(cur, codexAPIKeyAuth(key)))
	if !inherit {
		if !RoomInheritsCodex(home) {
			return nil
		}
		if have && !ours {
			// signed in itself while it inherited: that is its own now
			_ = os.Remove(own)
		} else {
			if err := os.Remove(auth); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if _, err := os.Stat(own); err == nil {
				if err := os.Rename(own, auth); err != nil {
					return err
				}
			}
		}
		return os.Remove(mark)
	}
	if key != "" && !codexKeyRE.MatchString(key) {
		return errors.New("not an OpenAI API key")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// the room's own login is kept aside, never overwritten
	if have && !ours {
		if err := os.Rename(auth, own); err != nil {
			return err
		}
		have = false
	}
	if key == "" {
		if have {
			if err := os.Remove(auth); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return writeEnvFile(mark, []byte("\n"))
	}
	next := codexAPIKeyAuth(key)
	if err := writeEnvFile(mark, []byte(sumHex(next)+"\n")); err != nil {
		return err
	}
	if have && bytes.Equal(cur, next) {
		return os.Chmod(auth, 0o600)
	}
	return writeEnvFile(auth, next)
}

// codexAPIKey is the key the admin gave the rooms ("" when none).
func (s *Service) codexAPIKey() string {
	b, err := readSmall(filepath.Join(s.Store.dir, codexKeyFile))
	if err != nil {
		return ""
	}
	if k := strings.TrimSpace(string(b)); codexKeyRE.MatchString(k) {
		return k
	}
	return ""
}

// setCodexAPIKey keeps key for the rooms, 0600; "" removes it.
func (s *Service) setCodexAPIKey(key string) error {
	path := filepath.Join(s.Store.dir, codexKeyFile)
	if key == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeFileAtomic(path, []byte(key+"\n"), 0o600)
}

// roomInheritsCodex: the room's switch is off and Business Mode does not
// give rooms their own Codex.
func (s *Service) roomInheritsCodex(room string, own []string) bool {
	return !slices.Contains(own, room) && !s.loadRoomPolicy().Business.Allows("codex")
}

// RoomCodexDeliver applies one room's plan; the real one runs `aiagent
// room-codex-write` as the room's user with the key on stdin
// (cmd/aiagent/roomenv.go).
type RoomCodexDeliver func(room string, inherit bool, key string) error

// SyncRoomCodex hands the rooms' key to every room that inherits it and gives
// the others their own Codex login back. One error per room that failed.
func (s *Service) SyncRoomCodex(deliver RoomCodexDeliver) []error {
	key := s.codexAPIKey()
	own := s.ownAccountRooms()
	rooms := s.roomNames()
	sort.Strings(rooms)
	var errs []error
	for _, r := range rooms {
		inherit := s.roomInheritsCodex(r, own)
		give := ""
		if inherit {
			give = key
		}
		if err := deliver(r, inherit, give); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r, err))
		}
	}
	return errs
}

// handleCodexAPIKey: POST /accounts/codex/api-key {"key": "sk-..."} or
// {"remove": true}. The admin's (and an admin-duty account's) only, on the
// main service, never forwarded to a room and closed to phones
// (devicegate.go). The key is never answered back, logged or audited: the
// audit names only "set" or "remove".
func (s *Service) handleCodexAPIKey(c fiber.Ctx) error {
	if s.OSUsers == nil || s.Collector.IsUserRoom {
		return c.Status(fiber.StatusConflict).JSON(failEnv("AIAGENT_NO_ROOMS", "ใช้ได้เฉพาะเครื่องหลักที่เปิดห้องแยกตามผู้ใช้ (--os-users)"))
	}
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "เฉพาะ admin"))
	}
	var body struct {
		Key    string `json:"key"`
		Remove bool   `json:"remove"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	key := strings.TrimSpace(body.Key)
	if !body.Remove && !codexKeyRE.MatchString(key) {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_KEY", "ไม่ใช่ OpenAI API key (ขึ้นต้นด้วย sk-)"))
	}
	if body.Remove {
		key = ""
	}
	op := map[bool]string{true: "remove", false: "set"}[body.Remove]
	return s.mutate(c, "aiagent.codexApiKey", []string{"codex", op}, func() (any, error) {
		if err := s.setCodexAPIKey(key); err != nil {
			log.Printf("codex api key %s: failed", op) // the error may name the path, never the key
			return nil, &APIError{statusShown, "AIAGENT_CODEX_KEY_FAILED", "บันทึกไม่สำเร็จ"}
		}
		// the rooms get it now, not at the next minute's sync
		s.kickRoomEnv()
		return fiber.Map{"provider": "codex", "apiKey": key != ""}, nil
	})
}
