//go:build browser

// A tab left open across an upgrade (owner, 2026-12-09: "+ Open session"
// still said "No workspace configured" after v1.28.1 was installed).
//
//	go test -tags browser -run TestStalePageReloadsAfterAnUpgradeInBrowser ./internal/world/ -count=1
package world

import (
	"fmt"
	"net"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestStalePageReloadsAfterAnUpgradeInBrowser(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	usableRooms(t, e)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)

	p.signIn(t, base, root)
	p.waitFor(t, "the live stream", "streamUp()")
	p.eval(t, "window.oldPage = true", nil)

	// the same stream after the service came back as another release:
	// nothing reloads while the version is the same...
	p.eval(t, "stopEvents(), ensureEvents(), true", nil)
	p.waitFor(t, "the stream again", "streamUp()")
	var still bool
	p.eval(t, "window.oldPage === true", &still)
	if !still {
		t.Fatal("the page reloaded without an upgrade")
	}
	// ...and the page loads itself again once it is another
	e.svc.setVersion("9.9.9")
	p.eval(t, "stopEvents(), ensureEvents(), true", nil)
	p.waitFor(t, "the new page", "typeof st === 'object' && !window.oldPage && st.snap && streamUp()")
	// it is still signed in, with the rooms' workspaces in its form
	p.waitFor(t, "the rooms' workspaces", "(st.snap.roomWorkspaces || []).length === 2")
}

// The owner's example-room tab (2026-12-09) showed v1.28's Accounts page —
// per-provider cards and an editable "use my own AI accounts" — on a
// v1.29.0 service: the page had sat on its sign-in screen since before the
// upgrade, and the reload check compared the stream's version with /me's,
// both read after signing in, so both were already the new one. The page
// must know the version that served it.
//
//	go test -tags browser -run TestStaleLoginPageReloadsOnSignInInBrowser ./internal/world/ -count=1
func TestStaleLoginPageReloadsOnSignInInBrowser(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	usableRooms(t, e)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)

	p.signIn(t, base, root)
	p.waitFor(t, "the live stream", "streamUp()")
	// signed out, the tab waits on its sign-in screen across an upgrade
	p.eval(t, "signOut(), window.oldPage = true", nil)
	e.svc.setVersion("9.9.9")
	p.eval(t, fmt.Sprintf(`(() => {
  document.getElementById('loginToken').value = %q
  document.getElementById('loginForm').requestSubmit()
  return true
})()`, root), nil)
	p.waitFor(t, "the new page", "typeof st === 'object' && !window.oldPage && st.snap && st.me && st.me.version === '9.9.9'")
	var v string
	p.eval(t, "pageVersion", &v)
	if v != "9.9.9" {
		t.Fatalf("the new page says it is %q", v)
	}
}
