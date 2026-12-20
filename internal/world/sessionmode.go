// internal/world/sessionmode.go
//
// Switches a running session's mode from the web: one Shift+Tab in its own
// pane, then the footer is read back and reported. Only the admin can do it,
// and the only key ever sent is BTab (tmux's name for Shift+Tab), never text.
package world

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

const (
	// modeKey is the one key this path sends.
	modeKey = "BTab"
	// modeFooterMax is the longest footer the web is given.
	modeFooterMax = 80
	// modeWait is how long the footer may take to change after the key;
	// modePoll is the step.
	modeWait = time.Second
	modePoll = 100 * time.Millisecond
)

// ansiRE matches one CSI escape sequence, removed whole from a footer.
var ansiRE = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// claudeModes are the phrases Claude Code's footer prints for its permission
// modes, in the order they are checked. The default mode prints none of them.
var claudeModes = []struct{ phrase, mode string }{
	{"bypass permissions on", "bypass-permissions"},
	{"accept edits on", "accept-edits"},
	{"plan mode on", "plan"},
	{"auto mode on", "auto"},
}

// footerMode reads the mode a session's screen shows and the footer line it
// came from, for the provider's own footer. Mode is "unknown" when the screen
// does not say, and "" for Claude Code's default mode, which prints no mode
// word. Footer is "" when no footer line is found.
func footerMode(runtimeType, screen string) (mode, footer string) {
	switch runtimeType {
	case "agyCli":
		return agyFooter(screen)
	case "claudeCode":
		return claudeFooter(screen)
	case "codexCli":
		return codexFooter(screen)
	}
	return "unknown", ""
}

func agyFooter(screen string) (string, string) {
	line := findLine(screen, func(l string) bool { return agyFooterMode(l) != "" })
	if line == "" {
		return "unknown", ""
	}
	return agyFooterMode(line), sanitizeFooter(line)
}

func claudeFooter(screen string) (string, string) {
	for _, m := range claudeModes {
		if line := findLine(screen, func(l string) bool { return hasFold(l, m.phrase) }); line != "" {
			return m.mode, sanitizeFooter(line)
		}
	}
	if line := findLine(screen, func(l string) bool { return hasFold(l, "? for shortcuts") }); line != "" {
		return "", sanitizeFooter(line)
	}
	return "unknown", ""
}

// codexFooter reads Codex's status line: "plan mode" in it means plan; the
// status line without it (after the second Shift+Tab) means the default mode.
func codexFooter(screen string) (string, string) {
	if line := findLine(screen, func(l string) bool { return hasFold(l, "plan mode") }); line != "" {
		return "plan", sanitizeFooter(line)
	}
	if line := findLine(screen, func(l string) bool { return hasFold(l, "? for shortcuts") }); line != "" {
		return "default", sanitizeFooter(line)
	}
	return "unknown", ""
}

// findLine returns the first trimmed line of screen that match accepts, or "".
func findLine(screen string, match func(string) bool) string {
	for _, line := range strings.Split(screen, "\n") {
		l := strings.TrimSpace(line)
		if l != "" && match(l) {
			return l
		}
	}
	return ""
}

func hasFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), sub)
}

// sanitizeFooter drops escape sequences and control characters from a footer
// line and cuts it to modeFooterMax characters.
func sanitizeFooter(line string) string {
	line = ansiRE.ReplaceAllString(line, "")
	var b strings.Builder
	n := 0
	for _, r := range line {
		if unicode.IsControl(r) {
			continue
		}
		if n == modeFooterMax {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// CycleMode presses Shift+Tab once in the session's pane and reads the footer
// back. It refuses while the pane shows a question or menu, so the key can
// never answer one. It returns the mode, the footer line and the provider.
func (c *Collector) CycleMode(ctx context.Context, id string) (mode, footer, provider string, err error) {
	runtime := ""
	for _, ss := range c.Snapshot(ctx).Sessions {
		if ss.SessionID == id {
			runtime = ss.RuntimeType
		}
	}
	pane, unlock, err := c.answerTarget(ctx, id)
	if err != nil {
		return "", "", "", &APIError{422, "AIAGENT_NO_PANE", "session นี้ไม่ได้เปิดผ่าน tmux pane ที่ aiagent เข้าถึงได้ จึงสลับโหมดจากเว็บไม่ได้"}
	}
	defer unlock()

	read := func() (string, error) { return c.tmux(ctx, "capture-pane", "-p", "-t", pane) }
	screen, err := read()
	if err != nil {
		return "", "", "", &APIError{422, "AIAGENT_NO_PANE", "อ่านหน้าจอของ session นี้ไม่ได้"}
	}
	if paneOnDialog(screen, runtime == "agyCli") {
		return "", "", "", &APIError{409, "AIAGENT_DIALOG", "หน้าจอ agent มีคำถามหรือเมนูค้างอยู่ ตอบในหน้าจอก่อนแล้วค่อยสลับโหมด"}
	}
	before, _ := footerMode(runtime, screen)
	if _, err := c.tmux(ctx, "send-keys", "-t", pane, modeKey); err != nil {
		return "", "", "", err
	}
	// the result is what the last successful read showed; "unknown" if none did
	mode, footer = "unknown", ""
	for i := 0; i < int(modeWait/modePoll); i++ {
		c.sleep(modePoll)
		if ctx.Err() != nil {
			break
		}
		s, rerr := read()
		if rerr != nil {
			continue
		}
		mode, footer = footerMode(runtime, s)
		if mode != before {
			break
		}
	}
	return mode, footer, runtime, nil
}

// handleSessionMode is the admin's Shift+Tab. A phone reaches it through the
// allowlist in devicegate.go, and the admin check here still applies.
func (s *Service) handleSessionMode(c fiber.Ctx) error {
	if who := identity(c); who.Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Action != "cycle" {
		return s.fail(c, ErrBadRequest(`expected {"action": "cycle"}`))
	}
	id := strings.Clone(c.Params("id"))
	if s.protections(c.Context()).covers(id) {
		return s.fail(c, &APIError{403, "AIAGENT_PROTECTED", "session นี้ถูกป้องกัน เปลี่ยนโหมดจากเว็บไม่ได้"})
	}
	known := false
	for _, ss := range s.Collector.Snapshot(c.Context()).Sessions {
		known = known || ss.SessionID == id
	}
	if !known {
		return s.fail(c, ErrNotFound("ไม่พบ session รหัสนี้"))
	}
	return s.mutate(c, "aiagent.sessionMode", []string{id, body.Action}, func() (any, error) {
		mode, footer, provider, err := s.Collector.CycleMode(c.Context(), id)
		return fiber.Map{"mode": mode, "footer": footer, "provider": provider}, err
	})
}
