package web

import (
	"regexp"
	"strings"
	"testing"
)

// The 28 game icons, line and soft, are one inline sprite: no request, and
// currentColor so a button's colour paints them.
func TestIconSpriteIsInlineAndSelfContained(t *testing.T) {
	html := readWebFile(t, "index.html")
	names := []string{"account", "agent", "attach", "bell", "dashboard", "device", "docs", "help", "home", "jobs", "key", "language", "phone", "plus", "pm", "pro", "qr", "quota", "review", "scan", "search", "send", "sessions", "settings", "shield-admin", "team", "tokens", "village"}
	if len(names) != 28 {
		t.Fatalf("test list has %d names, want 28", len(names))
	}
	for _, n := range names {
		for _, id := range []string{`id="ic-` + n + `"`, `id="ic-` + n + `-s"`} {
			if !strings.Contains(html, id) {
				t.Errorf("sprite lacks %s", id)
			}
		}
	}
	sprite := html[strings.Index(html, `<svg id="iconSprite"`):]
	sprite = sprite[:strings.Index(sprite, "</svg>\n")]
	if strings.Contains(sprite, "http://") && strings.Contains(sprite, `href="http`) {
		t.Error("the sprite must not load anything from outside")
	}
	if strings.Contains(sprite, ` style="`) {
		t.Error("an inline style attribute is blocked by the CSP; use a class")
	}
	if !strings.Contains(sprite, "currentColor") {
		t.Error("the icons must paint with currentColor")
	}
}

// The header is icons now: the old emoji and the language select are gone, the
// ids app.js drives stay.
func TestHeaderUsesIconsAndKeepsItsIds(t *testing.T) {
	html := readWebFile(t, "index.html")
	top := html[strings.Index(html, `<header class="top">`):]
	top = top[:strings.Index(top, "</header>")]
	for _, id := range []string{"helpBtn", "newSessBtn", "releaseBtn", "releaseDot", "connectBtn", "accountsBtn", "rulesDot", "roomChip", "roleChip", "reviewBadge", "pmBadge", "viewDash"} {
		if !strings.Contains(top, `id="`+id+`"`) {
			t.Errorf("header lost #%s", id)
		}
	}
	for _, gone := range []string{"👤", "📱", "🔔", `id="langBtn"`} {
		if strings.Contains(top, gone) {
			t.Errorf("header still has %s", gone)
		}
	}
	if !strings.Contains(top, "house-kcmd.png") {
		t.Error("the real house logo must stay")
	}
	if !strings.Contains(top, `>Dashboard<`) {
		t.Error("Dashboard stays untranslated")
	}
}

func TestBadgesSitOnTheButtonCorner(t *testing.T) {
	css := readWebFile(t, "styles.css")
	i := strings.Index(css, "\n.navBadge {")
	if i < 0 {
		t.Fatal("no .navBadge rule")
	}
	rule := css[i : i+strings.Index(css[i:], "}")]
	for _, want := range []string{"position: absolute", "top: -5px", "right: -4px", "justify-content: center", "min-width: 16px", "height: 16px"} {
		if !strings.Contains(rule, want) {
			t.Errorf(".navBadge lacks %q", want)
		}
	}
	if !regexp.MustCompile(`\.views button \{[^}]*position: relative`).MatchString(css) {
		t.Error(".views button must be position: relative for the badge")
	}
	app := readWebFile(t, "app.js")
	if !strings.Contains(app, "badgeText") || !strings.Contains(app, "'9+'") {
		t.Error("badges must show 1-9 or 9+")
	}
}

func TestHelpOpensTheGuidePage(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(app, "/guide?lang=") {
		t.Error("help must open /guide")
	}
	if strings.Contains(app, "row('user-slides'") || strings.Contains(app, "row('admin-slides'") {
		t.Error("the Manual/Slides download buttons moved to the foot of /guide")
	}
}
