// internal/world/adopt.go
//
// Putting a session under another by hand. Sessions started before parents
// were recorded (an admin session's helpers, 2026-12-06) carry no
// AIAGENT_PARENT_SESSION, so they were rows of the list. The admin moves one
// under its parent from the web or the app (POST /sessions/:id/parent), or on
// the machine itself (`aiagent adopt`). The choice is kept in
// session-adoptions.json and wins over the variable; "" puts a session back in
// the list. Both ways are audited.
package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/hotkhwan/aiagent/internal/audit"
)

const adoptionsFile = "session-adoptions.json"

var adoptMu sync.Mutex

func adoptionsPath(dir string) string { return filepath.Join(dir, adoptionsFile) }

func readAdoptions(dir string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(adoptionsPath(dir)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (c *Collector) adoptions() map[string]string {
	if c.stateDir() == "" {
		return map[string]string{}
	}
	return readAdoptions(c.stateDir())
}

// writeAdoption records that child goes under parent ("" = in the list).
func writeAdoption(dir, child, parent string) error {
	if !sessionIDRE.MatchString(child) || child == "" {
		return ErrBadRequest("session id ไม่ถูกต้อง")
	}
	if parent != "" && !parentIDRE.MatchString(parent) {
		return ErrBadRequest("รหัส session ที่จะย้ายไปอยู่ใต้ไม่ถูกต้อง")
	}
	if parent == child {
		return ErrBadRequest("ย้าย session ไปไว้ใต้ตัวเองไม่ได้")
	}
	adoptMu.Lock()
	defer adoptMu.Unlock()
	m := readAdoptions(dir)
	m[child] = parent
	if len(m) > sessionParentsMax {
		return ErrConflict("ย้าย session ไว้มากเกินไปแล้ว")
	}
	b, _ := json.Marshal(m)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := adoptionsPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, adoptionsPath(dir))
}

// handleSessionParent: {parent: "<id>"} puts the session under that one,
// {parent: ""} back in the list. Admin only.
func (s *Service) handleSessionParent(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	id := c.Params("id")
	var body struct {
		Parent *string `json:"parent"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Parent == nil {
		return s.fail(c, ErrBadRequest(`expected {"parent": "<session id>" | ""}`))
	}
	parent := *body.Parent
	return s.mutate(c, "aiagent.sessionParent", []string{id, parent}, func() (any, error) {
		snap := s.Collector.Snapshot(c.Context())
		find := func(x string) *Session {
			for i := range snap.Sessions {
				if snap.Sessions[i].SessionID == x {
					return &snap.Sessions[i]
				}
			}
			return nil
		}
		if find(id) == nil {
			return nil, ErrNotFound("ไม่พบ session นี้")
		}
		if parent != "" {
			parent = resolveParent(snap.Sessions, parent)
			p := find(parent)
			switch {
			case parent == id:
				return nil, ErrBadRequest("ย้าย session ไปไว้ใต้ตัวเองไม่ได้")
			case p == nil:
				return nil, ErrNotFound("ไม่พบ session ที่จะย้ายไปอยู่ใต้")
			case p.ParentSession != "":
				return nil, ErrConflict("session นั้นอยู่ใต้ session อื่นอยู่แล้ว เลือก session หลักแทน")
			}
		}
		if err := writeAdoption(s.Store.dir, id, parent); err != nil {
			return nil, err
		}
		return fiber.Map{"sessionId": id, "parent": parent}, nil
	})
}

const adoptUsage = `usage: aiagent adopt [--state-dir DIR] PARENT CHILD...   put sessions under PARENT
       aiagent adopt [--state-dir DIR] --release CHILD...  put them back in the list
PARENT and CHILD are session ids; PARENT may be its first 8 characters.`

// RunAdopt is `aiagent adopt` on the state directory dir: the same file the
// service reads on its next look, each change audited (cli:<os user>).
func RunAdopt(args []string, stdout io.Writer, dir string, lg *audit.Logger, actor string) error {
	if len(args) < 2 {
		return errors.New(adoptUsage)
	}
	parent := args[0]
	if parent == "--release" {
		parent = ""
	}
	for _, child := range args[1:] {
		ph := paramsHash(child, parent)
		if err := lg.Write(audit.Record{Event: "intent", RPC: "aiagent.sessionParent", AdminSub: actor, ParamsHash: ph}); err != nil {
			return fmt.Errorf("audit log unavailable, nothing written: %w", err)
		}
		err := writeAdoption(dir, child, parent)
		rec := audit.Record{Event: "result", RPC: "aiagent.sessionParent", AdminSub: actor, ParamsHash: ph, Result: "ok"}
		if err != nil {
			rec.Result, rec.Err = "error", err.Error()
		}
		_ = lg.Write(rec)
		if err != nil {
			return fmt.Errorf("%s: %w", child, err)
		}
		if parent == "" {
			fmt.Fprintf(stdout, "%s\tin the list\n", child)
		} else {
			fmt.Fprintf(stdout, "%s\tunder %s\n", child, parent)
		}
	}
	return nil
}
