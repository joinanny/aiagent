//go:build browser

package relayclient

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// M2: signing out with the pairing dialog open must end the code and its relay link on the server.
func TestReviewPLSignOutWithDialogOpenEndsTheLink(t *testing.T) {
	base := startWorker(t)
	f := newWorldFix(t)
	f.svc.RelayTestOrigin = base
	ctx, cancel := context.WithCancel(context.Background())
	rt, err := StartNoise(ctx, Options{URL: base, StateDir: t.TempDir()}, FiberApp(f.app, "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	rt.Pairing.Backend = f.svc
	f.svc.RelayPairing = rt.Pairing
	f.svc.RelayServerID = rt.ServerID()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = f.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = f.app.ShutdownWithTimeout(2 * time.Second) })
	page := "http://" + ln.Addr().String()
	waitUntil(t, "the server to reach the Worker", 40*time.Second, func() bool { return rt.Client.cur.Load() != nil })

	owner := startChrome(t)
	owner.signIn(t, page, f.rootTok)
	owner.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	owner.waitFor(t, "the switch", "document.getElementById('relayTestSwitch')")
	owner.eval(t, `(() => { document.getElementById('relayTestSwitch').click(); return true })()`, nil)
	owner.eval(t, `(() => { document.getElementById('helpBtn').click(); return true })()`, nil)
	owner.eval(t, `(() => { document.getElementById('connectBtn').click(); return true })()`, nil)
	owner.waitFor(t, "the relay step", "document.getElementById('relayOwnerLink')")
	var link string
	owner.eval(t, `document.getElementById('relayOwnerLink').value`, &link)
	i := strings.Index(link, "t=pair_")
	if i < 0 {
		t.Fatalf("no ticket in link")
	}
	ticket := link[i+2 : i+2+48]
	owner.eval(t, `(() => { signOut(); return true })()`, nil)
	// the cancel must reach the server before the token is gone: the ticket is no longer there to take
	waitUntil(t, "the sign-out to end the code on the server", 10*time.Second, func() bool {
		return !rt.Pairing.hasOffer(ticket)
	})
	// and, as before, it cannot be redeemed over plain HTTP either
	req, _ := http.NewRequest("POST", page+"/aiagent/pair", strings.NewReader(fmt.Sprintf(`{"code":"%s"}`, ticket)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == 200 {
		t.Fatalf("after sign-out (dialog open) the pairing ticket of the link still redeems: %d", resp.StatusCode)
	}
}
