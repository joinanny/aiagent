// internal/world/guides.go
//
// The manuals and slide decks, as PDFs built from docs/guide and embedded with
// the page. The admin's are for the admin token only.
package world

import (
	"io/fs"
	"regexp"

	"github.com/gofiber/fiber/v3"
)

var guideRE = regexp.MustCompile(`^(user|admin)-(manual|slides)$`)

// handleSOWTemplate serves docs/SOW_TEMPLATE.md (the copy in web/docs, kept
// equal by a test) to any signed-in token.
func (s *Service) handleSOWTemplate(c fiber.Ctx) error {
	b, err := fs.ReadFile(uiFS, "docs/SOW_TEMPLATE.md")
	if err != nil {
		return hidden(c)
	}
	c.Set("Content-Type", "text/markdown; charset=utf-8")
	c.Set("Content-Disposition", `attachment; filename="SOW_TEMPLATE.md"`)
	c.Set("Cache-Control", "no-store")
	return c.Send(b)
}

func (s *Service) handleGuide(c fiber.Ctx) error {
	m := guideRE.FindStringSubmatch(c.Params("name"))
	if m == nil || (m[1] == "admin" && identity(c).Role != RoleAdmin) {
		return hidden(c)
	}
	b, err := fs.ReadFile(uiFS, "docs/"+m[0]+".pdf")
	if err != nil {
		return hidden(c)
	}
	c.Set("Content-Type", "application/pdf")
	c.Set("Content-Disposition", `attachment; filename="aiagent-`+m[0]+`.pdf"`)
	c.Set("Cache-Control", "no-store")
	return c.Send(b)
}

// The usage page is written in five languages (web/guide/<lang>.html, English
// is the source). A language the guide does not have, or a value that is not a
// language at all, gets English, never Thai.
var guideLangs = map[string]bool{"en": true, "th": true, "ja": true, "ru": true, "zh": true}

func guideLang(c fiber.Ctx) string {
	if l := c.Query("lang"); guideLangs[l] {
		return l
	}
	return "en"
}

// readGuide reads one language's file, falling back to English.
func readGuide(prefix, lang string) ([]byte, error) {
	b, err := fs.ReadFile(uiFS, "guide/"+prefix+lang+".html")
	if err != nil && lang != "en" {
		return fs.ReadFile(uiFS, "guide/"+prefix+"en.html")
	}
	return b, err
}

// guidePage serves the usage page, which opens from the Help menu. Like the
// page itself it is open to anyone who can reach the service, and 404 while
// the service is off.
func (s *Service) guidePage(c fiber.Ctx) error {
	if !s.Store.Enabled() {
		return hidden(c)
	}
	b, err := readGuide("", guideLang(c))
	if err != nil {
		return hidden(c)
	}
	s.pageHeaders(c)
	c.Set("Cache-Control", "no-cache, no-store, must-revalidate, no-transform")
	c.Status(fiber.StatusOK).Type("html")
	return c.Send(b)
}

// handleGuideAdmin is the admin part of the usage page, for the admin token
// only: guide.js asks for it once /me says the role is admin.
func (s *Service) handleGuideAdmin(c fiber.Ctx) error {
	if identity(c).Role != RoleAdmin {
		return hidden(c)
	}
	b, err := readGuide("admin.", guideLang(c))
	if err != nil {
		return hidden(c)
	}
	c.Set("Content-Type", "text/html; charset=utf-8")
	c.Set("Cache-Control", "no-store")
	return c.Send(b)
}
