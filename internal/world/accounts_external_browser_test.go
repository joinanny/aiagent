//go:build browser

// An external room's own Accounts page in a real browser (owner, 2026-12-09:
// example-room saw per-provider "Not signed in" cards, an editable "use my own AI
// accounts" switch and no vault). The user page is the one "AI Account"
// list with "+ เพิ่มบัญชี AI", the switch is visibly locked, and the room's
// own tokens for outside services are there.
//
//	go test -tags browser -run TestExternalUserAccountsPageInBrowser ./internal/world/ -count=1
package world

import (
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestExternalUserAccountsPageInBrowser(t *testing.T) {
	e, _, o := osUserEnv(t)
	e.svc.Duties = &RoomDuties{Path: filepath.Join(t.TempDir(), "room-duties.conf")}
	if _, err := e.store.Enable("t"); err != nil {
		t.Fatal(err)
	}
	_, thum, err := e.store.AddUser("example-room", "example-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Duties.Set("example-room", DutyExternal); err != nil {
		t.Fatal(err)
	}
	instance(t, o, "example-room", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case apiPrefix + "/accounts":
			// what a room answers before the main service locks it
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"room":"example-room","ownAccounts":false,"accounts":[{"provider":"claude","loggedIn":false},{"provider":"codex","loggedIn":false},{"provider":"agy","loggedIn":false}]}}`))
		case apiPrefix + "/vault":
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"entries":[{"id":"0123456789ab","name":"demo-git","provider":"github","purpose":"push my repo","createdAt":"2026-12-09T09:00:00Z"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[],"workspaces":[]}}`))
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)
	p.signIn(t, base, thum)
	p.eval(t, "openAccounts(), true", nil)
	p.waitFor(t, "the accounts", "document.querySelector('#accountsBody .accPick') !== null")
	p.waitFor(t, "the vault", "document.querySelector('#vaultBody .accCard') !== null")
	var out struct {
		List, Add, Locked, LockNote, VaultShown, VaultEntry, VaultJump, AdminHidden bool
		Logins                                                                      int
	}
	p.eval(t, `(() => {
	  const body = document.getElementById('accountsBody')
	  const vault = document.getElementById('vaultBody')
	  const box = body.querySelector('input[type=checkbox]')
	  const jump = document.querySelector('#accJump [data-jump=vaultBody]')
	  return {
	    List: [...body.querySelectorAll('.accCard b')].some(b => b.textContent === tr('AI Account')),
	    Add: [...body.querySelectorAll('button')].some(b => b.textContent === tr('+ เพิ่มบัญชี AI')),
	    Locked: !!box && box.disabled && box.checked,
	    LockNote: body.textContent.includes(tr('ห้อง external: ใช้บัญชี AI ที่ login ไว้เองในห้องเสมอ ไม่ได้รับบัญชีของ root เปลี่ยนไม่ได้ (admin เปลี่ยนบทบาทของห้องก่อน)')),
	    Logins: [...body.querySelectorAll('button')].filter(b => b.textContent === 'Login' && b.offsetParent !== null).length,
	    VaultShown: !vault.hidden,
	    VaultEntry: vault.textContent.includes('demo-git') && !!vault.querySelector('#vaultValue'),
	    VaultJump: !!jump && !jump.hidden,
	    AdminHidden: ['updateBody', 'cliBody', 'tokenBody', 'envBody', 'roomBody'].every(id => document.getElementById(id).hidden)
	  }
	})()`, &out)
	if !out.List || !out.Add || out.Logins != 0 {
		t.Fatalf("not the one AI Account list: %+v", out)
	}
	if !out.Locked || !out.LockNote {
		t.Fatalf("the external switch is not locked: %+v", out)
	}
	if !out.VaultShown || !out.VaultEntry || !out.VaultJump || !out.AdminHidden {
		t.Fatalf("vault section: %+v", out)
	}
}
