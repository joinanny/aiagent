//go:build browser

// The Accounts page in a real browser (owner, 2026-12-09): a lone "null"
// stood above the Claude card on a machine without rooms, and the page is now
// one "AI Account" list of what is signed in, with "+ เพิ่มบัญชี AI".
//
//	go test -tags browser -run TestAccountsListInBrowser ./internal/world/ -count=1
package world

import (
	"net"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestAccountsListInBrowser(t *testing.T) {
	e := newEnv(t)
	root, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)
	p.signIn(t, base, root)
	p.waitFor(t, "the page", "typeof st === 'object' && st.snap")
	p.eval(t, "openAccounts(), true", nil)
	p.waitFor(t, "the accounts", "document.querySelector('#accountsBody .accCard') !== null")
	var out struct {
		Nulls   int    `json:"nulls"`
		Add     bool   `json:"add"`
		Cards   int    `json:"cards"`
		Shown   int    `json:"shown"`
		Picked  string `json:"picked"`
		Console string `json:"console"`
	}
	p.eval(t, `(() => {
	  const body = document.getElementById('accountsBody')
	  const nulls = [...body.childNodes].filter(n => n.nodeType === 3 && n.textContent.trim() === 'null').length
	  const add = [...body.querySelectorAll('button')].some(b => b.textContent === tr('+ เพิ่มบัญชี AI'))
	  return { nulls, add, cards: body.querySelectorAll('.accCard').length, shown: 0, picked: '', console: body.textContent.slice(0, 300) }
	})()`, &out)
	if out.Nulls != 0 {
		t.Fatalf("the Accounts page shows %d stray null text node(s)", out.Nulls)
	}
	if !out.Add {
		t.Fatalf("no + เพิ่มบัญชี AI button: %+v", out)
	}
	// picking a provider shows its card, with its Login
	p.eval(t, `(() => { const b = [...document.querySelectorAll('#accountsBody .accPick button')][0]; b.click(); return true })()`, nil)
	p.waitFor(t, "the picked provider's card", "st.accAdd !== '' && [...document.querySelectorAll('#accountsBody .accCard b')].some(b => b.textContent === accountName[st.accAdd])")
}
