// internal/world/keys.go
//
// A menu the web drives with the keys a person presses in the terminal: the
// arrows, Enter and Esc (prompt.go Keypad). A key is sent only while the
// screen shows such a menu, so this route can never type into an input box.
package world

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// menuKeys are the keys the web may press, by the name it sends, and their
// tmux key names. Anything else is refused.
var menuKeys = map[string]string{
	"Up": "Up", "Down": "Down", "Left": "Left", "Right": "Right",
	"Enter": "Enter", "Escape": "Escape", "Tab": "Tab", "BTab": "BTab",
	"Space": "Space", "PageUp": "PageUp", "PageDown": "PageDown", "Home": "Home", "End": "End",
}

// The page presses arrows quickly, so keys have their own limit, apart from the
// one write a second: keyBurst keys per keyWindow for each identity.
const (
	keyBurst  = 10
	keyWindow = 5 * time.Second
)

// SendMenuKey presses one key on the menu the session's pane shows. The screen
// is read again under the pane lock, and the key goes only if it is a menu.
func (c *Collector) SendMenuKey(ctx context.Context, id, key string) error {
	pane, unlock, err := c.answerTarget(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	screen, _ := c.tmux(ctx, "capture-pane", "-e", "-p", "-t", pane)
	if p := readPrompt(screen); p == nil || !p.Keypad {
		return ErrConflict("ไม่มีเมนูบนหน้าจอ จึงไม่ได้กดปุ่ม")
	}
	defer c.invalidate()
	if _, err := c.tmux(ctx, "send-keys", "-t", pane, menuKeys[key]); err != nil {
		return &APIError{statusShown, "AIAGENT_SEND_FAILED", "กดปุ่มไม่สำเร็จ"}
	}
	return nil
}

// allowKey counts a key against who's keyBurst in keyWindow.
func (s *Service) allowKey(who Identity, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyHits == nil {
		s.keyHits = map[string][]time.Time{}
	}
	k := userKey(who)
	var kept []time.Time
	for _, t := range s.keyHits[k] {
		if now.Sub(t) < keyWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= keyBurst {
		s.keyHits[k] = kept
		return false
	}
	s.keyHits[k] = append(kept, now)
	return true
}

// handleSessionKey takes {key: "Up"}: one key on the session's menu.
func (s *Service) handleSessionKey(c fiber.Ctx) error {
	var body struct {
		Key string `json:"key"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return s.fail(c, ErrBadRequest(`expected {"key": "Up"}`))
	}
	if _, ok := menuKeys[body.Key]; !ok {
		return s.fail(c, ErrBadRequest(`expected {"key": "Up"}`))
	}
	if !s.allowKey(identity(c), time.Now()) {
		return c.Status(fiber.StatusTooManyRequests).JSON(failEnv("AIAGENT_SLOW_DOWN", "กดปุ่มเร็วเกินไป รอสักครู่แล้วลองใหม่"))
	}
	id := strings.Clone(c.Params("id"))
	return s.audited(c, "aiagent.menuKey", []string{id, body.Key}, func() (any, error) {
		return fiber.Map{"sessionId": id, "key": body.Key}, s.Collector.SendMenuKey(c.Context(), id, body.Key)
	})
}
