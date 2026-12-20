// internal/world/pm_sow.go
//
// Hands the PM a SOW (scope of work / master plan) written elsewhere (docs/SOW_TEMPLATE.md).
// The text is saved as <state dir>/pm/SOW.md, where the brief names it; a
// file put there by hand works the same. Admin only: the route is not in
// userRoutes.
package world

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// pmSOWMax is the size cap on an SOW, in bytes.
const pmSOWMax = 64 << 10

func (s *Service) pmSOWPath() string { return filepath.Join(filepath.Dir(s.pmBriefPath()), "SOW.md") }

func (s *Service) handlePMSOW(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return c.Status(fiber.StatusForbidden).JSON(failEnv("AIAGENT_ADMIN_ONLY", "ต้องใช้ token ของ admin"))
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return s.fail(c, ErrBadRequest(`ต้องส่ง {"text": "..."}`))
	}
	text := strings.TrimSpace(strings.ReplaceAll(body.Text, "\r\n", "\n"))
	switch {
	case text == "" || !utf8.ValidString(text):
		return s.fail(c, ErrBadRequest("SOW ว่างหรือไม่ใช่ UTF-8"))
	case len(text) > pmSOWMax:
		return s.fail(c, ErrBadRequest("SOW ใหญ่เกิน 64 KB"))
	}
	return s.mutate(c, "aiagent.pmSOW", []string{strconv.Itoa(len(text))}, func() (any, error) {
		if err := os.MkdirAll(filepath.Dir(s.pmSOWPath()), 0o700); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(s.pmSOWPath(), []byte(text+"\n"), 0o600); err != nil {
			return nil, err
		}
		if err := s.writePMBrief(c.Context()); err != nil {
			return nil, err
		}
		return fiber.Map{"bytes": len(text), "path": s.pmSOWPath()}, nil
	})
}
