// internal/world/ownaccounts.go
//
// "Use my own AI accounts", one switch per room (--os-users). Off, the
// default: the room inherits the root admin's AI accounts. On: it uses the
// sign-ins it made itself (accounts.go). See docs/adr/0001-admin-duty-accounts.md.
//
// The main service (root) keeps the switches in its state folder and
// publishes the rooms that have it on in /run/aiagent-room/own-accounts, one
// room per line, which every room can read and none can write. A room's
// instance reads it for the Accounts page; `aiagent room-env-sync` (root)
// reads the record to hand root's Claude login down or give a room its own
// back (roomclaude.go), and packaging/agent-loop.sh restarts the room's main
// session when that lands.
//
// What inheriting means per provider today:
//   - Claude: root's own sign-in, handed down without its refresh token
//     (roomclaude.go).
//   - Codex: the OpenAI API key the admin entered for the rooms
//     (roomcodex.go), never root's own ChatGPT login, whose refresh token is
//     replaced at each use.
//   - Antigravity: not shared ("unavailable", inheritNotes); the room signs
//     in itself.
package world

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
)

const (
	ownAccountsState = "own-accounts.json" // the main service's record
	ownAccountsFile  = "own-accounts"      // published in OSUsers.ModelDir
	// OwnAccountsPath is where a room reads the published list.
	OwnAccountsPath = "/run/aiagent-room/own-accounts"
)

// Account.Inherit values.
const (
	InheritRoot        = "root"        // runs on the root admin's account now
	InheritWaiting     = "waiting"     // would, once the admin shares it
	InheritUnavailable = "unavailable" // root's sign-in cannot be shared
)

// inheritNotes says why a provider's root sign-in is not handed down.
var inheritNotes = map[string]string{
	"agy": "Antigravity เก็บ refresh token ของบัญชี Google ไว้ในไฟล์ login ถ้าส่งต่อ ห้องจะได้สิทธิ์บัญชี Google ของ root ไปใช้ได้ไม่มีกำหนด และยังไม่ได้พิสูจน์ว่า agy ใช้ access token อย่างเดียวได้ ห้องจึงต้อง login เอง",
}

var ownAccountsMu sync.Mutex

// roomListed reports whether room is a line of the file at path.
func roomListed(path, room string) bool {
	if room == "" || path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == room {
			return true
		}
	}
	return false
}

// OwnAccounts reports that this room's switch is on. Always false outside a
// room.
func (c *Collector) OwnAccounts() bool {
	return c.IsUserRoom && roomListed(c.OwnAccountsPath, c.RoomName)
}

// inheritOf is Account.Inherit for provider in this instance.
func (c *Collector) inheritOf(provider string) string {
	if !c.IsUserRoom || c.OwnAccounts() {
		return ""
	}
	if provider != "claude" && provider != "codex" {
		return InheritUnavailable
	}
	if roomBusiness().Allows(provider) {
		return "" // Business Mode gives rooms their own
	}
	home := c.serviceHome()
	if provider == "codex" {
		// root's key is here once `aiagent room-env-sync` has handed it down
		if b, err := os.ReadFile(filepath.Join(home, ".codex", codexAuthName)); err == nil && RoomInheritsCodex(home) && handedCodex(home, b) {
			return InheritRoot
		}
		return InheritWaiting
	}
	// root's login is here once `aiagent room-env-sync` has handed it down
	if b, err := os.ReadFile(filepath.Join(home, ".claude", claudeCredsName)); err == nil && RoomInherits(home) && !hasRefresh(b) {
		if _, err := RootClaudeRelay(b); err == nil {
			return InheritRoot
		}
	}
	return InheritWaiting
}

// ownAccountRooms is every room that uses its own AI accounts: the switch's
// record, and every room whose duty is external, whatever the record says
// (an external room never inherits root's accounts).
func (s *Service) ownAccountRooms() []string {
	out := s.ownAccountRecord()
	if s.Duties != nil {
		for room, duty := range s.Duties.Load() {
			if duty == DutyExternal && !slices.Contains(out, room) {
				out = append(out, room)
			}
		}
	}
	slices.Sort(out)
	return out
}

// externalRoom: the room's duty is external.
func (s *Service) externalRoom(room string) bool {
	return s.Duties != nil && s.Duties.Load()[room] == DutyExternal
}

// ownAccountRecord is the main service's record: the rooms with the switch on.
func (s *Service) ownAccountRecord() []string {
	var rec struct {
		Rooms []string `json:"rooms"`
	}
	if b, err := os.ReadFile(filepath.Join(s.Store.dir, ownAccountsState)); err == nil {
		_ = json.Unmarshal(b, &rec)
	}
	out := rec.Rooms[:0]
	for _, r := range rec.Rooms {
		if osUserRE.MatchString(r) && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return out
}

// setOwnAccounts records room's switch and publishes the list.
func (s *Service) setOwnAccounts(room string, on bool) error {
	ownAccountsMu.Lock()
	defer ownAccountsMu.Unlock()
	rooms := slices.DeleteFunc(s.ownAccountRecord(), func(r string) bool { return r == room })
	if on {
		rooms = append(rooms, room)
		slices.Sort(rooms)
	}
	b, err := json.Marshal(struct {
		Rooms []string `json:"rooms"`
	}{rooms})
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(s.Store.dir, ownAccountsState), b, 0o600); err != nil {
		return err
	}
	return s.publishOwnAccounts(s.ownAccountRooms())
}

// publishOwnAccounts writes the list the rooms read. Only names: nothing in
// it is secret.
func (s *Service) publishOwnAccounts(rooms []string) error {
	if s.OSUsers == nil || s.OSUsers.ModelDir == "" {
		return nil
	}
	var b strings.Builder
	for _, r := range rooms {
		b.WriteString(r + "\n")
	}
	roomFilesMu.Lock()
	defer roomFilesMu.Unlock()
	return writeFileAtomic(filepath.Join(s.OSUsers.ModelDir, ownAccountsFile), []byte(b.String()), 0o644)
}

// handleOwnAccounts: POST /accounts/own {"on": bool, "room": "name"}. A
// room's user (and its phones) flips only its own room's switch; an admin
// names the room (body, else X-Aiagent-As), an admin-duty account's default
// is its home room. Turning it either way restarts that room's main session
// (agent-loop.sh), so the answer says roomRestart.
func (s *Service) handleOwnAccounts(c fiber.Ctx) error {
	if s.OSUsers == nil {
		return c.Status(fiber.StatusConflict).JSON(failEnv("AIAGENT_NO_ROOMS", "ใช้ได้เฉพาะเครื่องที่เปิดห้องแยกตามผู้ใช้ (--os-users)"))
	}
	var body struct {
		On   *bool  `json:"on"`
		Room string `json:"room"`
	}
	if err := c.Bind().Body(&body); err != nil || body.On == nil {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", `ต้องส่ง {"on": true|false}`))
	}
	who := identity(c)
	room := strings.TrimSpace(body.Room)
	if who.Role != RoleAdmin {
		if room != "" && room != who.OSUser {
			return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "เปลี่ยนได้เฉพาะห้องของตัวเอง"))
		}
		room = who.OSUser
	} else if room == "" {
		room = strings.Clone(c.Get(AsHeader))
		if room == "" && who.RoomAdmin() {
			room = who.OSUser
		}
	}
	if room == "" {
		return c.Status(fiber.StatusBadRequest).JSON(failEnv("AIAGENT_BAD_REQUEST", "ระบุห้อง (room)"))
	}
	if !slices.Contains(s.roomNames(), room) {
		return c.Status(fiber.StatusNotFound).JSON(failEnv("AIAGENT_NO_ROOM", "ไม่มีห้องนี้"))
	}
	on := *body.On
	// an external room always uses its own accounts; only moving the room
	// off "external" (an admin's duty change) unlocks the switch
	if !on && s.externalRoom(room) {
		return c.Status(fiber.StatusConflict).JSON(failEnv("AIAGENT_EXTERNAL_OWN_ACCOUNTS", "ห้อง external ใช้บัญชี AI ของตัวเองเสมอ ปิดไม่ได้ (admin เปลี่ยนบทบาทของห้องก่อน)"))
	}
	return s.mutate(c, "aiagent.ownAccounts", []string{room, map[bool]string{true: "on", false: "off"}[on]}, func() (any, error) {
		if err := s.setOwnAccounts(room, on); err != nil {
			log.Printf("own accounts %s: %v", room, err)
			return nil, &APIError{statusShown, "AIAGENT_OWN_ACCOUNTS_FAILED", "บันทึกไม่สำเร็จ"}
		}
		// the room's home is switched by the root oneshot (roomclaude.go)
		s.kickRoomEnv()
		return fiber.Map{"room": room, "ownAccounts": on, "roomRestart": true}, nil
	})
}

// externalOwnAccounts turns the room's switch on when it becomes external,
// and publishes the rooms either way, so a duty change reaches
// room-env-sync at once (the caller starts it). The switch stays on when
// the room later leaves external: an admin turns it off on purpose.
func (s *Service) externalOwnAccounts(room, duty string) error {
	if s.OSUsers == nil {
		return nil
	}
	if duty == DutyExternal {
		return s.setOwnAccounts(room, true)
	}
	ownAccountsMu.Lock()
	defer ownAccountsMu.Unlock()
	return s.publishOwnAccounts(s.ownAccountRooms())
}

// lockedOwnAccounts marks an external room's Accounts answer: its switch is
// on and cannot be turned off (ownAccountsLocked), whatever the room says.
func lockedOwnAccounts(b []byte) []byte {
	var env struct {
		Code    string                     `json:"code"`
		Details map[string]json.RawMessage `json:"details"`
	}
	if json.Unmarshal(b, &env) != nil || env.Details == nil {
		return b
	}
	env.Details["ownAccounts"] = json.RawMessage("true")
	env.Details["ownAccountsLocked"] = json.RawMessage("true")
	out, err := json.Marshal(env)
	if err != nil {
		return b
	}
	return out
}
