//go:build browser

// The new-session form of an admin on an --os-users host (owner, 2026-12-09:
// "+ Open session" showed only "No workspace configured").
//
//	go test -tags browser -run TestNewSessionFormListsRoomsInBrowser ./internal/world/ -count=1
package world

import (
	"net"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestNewSessionFormListsRoomsInBrowser(t *testing.T) {
	e, root, boss, _, _, _ := roomAdminEnv(t)
	log := usableRooms(t, e)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)

	options := func() string {
		p.eval(t, "document.getElementById('newSessBtn').click(), true", nil)
		var opts string
		p.eval(t, "Array.from(document.querySelectorAll('#nsWs option')).map(o => (o.dataset.room || '') + ':' + o.value).join('|')", &opts)
		return opts
	}

	// the root admin, whose own service has no usable workspace
	p.signIn(t, base, root)
	p.waitFor(t, "the rooms' workspaces", "(st.snap.roomWorkspaces || []).length === 2")
	if got := options(); got != "boss:boss|vibe:vibe" {
		t.Fatalf("root's form = %q", got)
	}
	var disabled bool
	p.eval(t, "document.getElementById('nsGo').disabled", &disabled)
	if disabled {
		t.Fatal("root cannot open a session in a room")
	}
	// it opens in the chosen room
	log.reset()
	next(e)
	p.eval(t, "document.getElementById('nsWs').value = 'vibe', document.getElementById('newSessForm').requestSubmit(), true", nil)
	p.waitFor(t, "the form to close", "!document.getElementById('newSessDlg').open")
	if !contains(log.saw("vibe"), "POST /sessions as=") || contains(log.saw("boss"), "POST /sessions as=") {
		t.Fatalf("vibe saw %v, boss saw %v", log.saw("vibe"), log.saw("boss"))
	}

	// an admin-duty account: its own room first, then the others
	p.signIn(t, base, boss)
	p.waitFor(t, "the rooms' workspaces", "(st.snap.roomWorkspaces || []).length === 1")
	if got := options(); got != ":boss|vibe:vibe" {
		t.Fatalf("boss's form = %q", got)
	}
}
