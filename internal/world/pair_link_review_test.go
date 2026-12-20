package world

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// linkTicket pulls the relay ticket out of the link and the phone ticket out of the QR code.
func linkAndPhoneTickets(t *testing.T, d map[string]any) (relay, phone string) {
	t.Helper()
	link, _ := d["relayLink"].(string)
	i := strings.Index(link, "t=pair_")
	if i < 0 {
		t.Fatalf("no ticket in the link %q", link)
	}
	relay = link[i+2 : i+2+48]
	code, _ := d["code"].(string)
	phone = strings.TrimPrefix(code, "aiagent://pair?c=")[:48]
	return
}

func TestReviewPL_H1_LinkTicketIsRelayOnlyPhoneTicketStillWorksOverHTTP(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	if rt == pt {
		t.Fatal("the link and the QR share a ticket")
	}
	// the HTTP answer for the link's ticket is the one answer for an unknown ticket
	unknown := "pair_" + strings.Repeat("B", 43)
	c1, _, b1 := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+rt+`"}`, "198.51.100.7")
	c2, _, b2 := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+unknown+`"}`, "198.51.100.8")
	if c1 != 404 || c1 != c2 || b1 != b2 {
		t.Fatalf("relay ticket over HTTP: %d %s, unknown: %d %s", c1, b1, c2, b2)
	}
	// that attempt did not burn it: the relay path still takes it, once
	if mint, ok := e.svc.TakePairTicket(rt); !ok || mint == nil {
		t.Fatal("an HTTP attempt burned the relay ticket")
	}
	if _, ok := e.svc.TakePairTicket(rt); ok {
		t.Fatal("the relay ticket was taken twice")
	}
	// the phone ticket works over HTTP exactly as before, once
	if c, _, b := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+pt+`"}`, "198.51.100.9"); c != 200 || !strings.Contains(b, `"token"`) {
		t.Fatalf("phone ticket: %d %s", c, b)
	}
	if c, _, _ := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+pt+`"}`, "198.51.100.9"); c != 404 {
		t.Fatalf("phone ticket twice: %d", c)
	}
}

func TestReviewPL_H1_OnlyTheLinkTicketIsOffered(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	if len(l.tickets) != 1 || l.tickets[0] != rt || l.tickets[0] == pt {
		t.Fatalf("offers %v, relay ticket %s", l.tickets, rt)
	}
}

func TestReviewPL_H1_CancelEndsBothTicketsAndTellsTheRelay(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	// another token's cancel changes nothing
	pairCall(t, e, "/aiagent/api/connect/pair/cancel", "kaw_"+strings.Repeat("x", 43), `{"id":"`+d["id"].(string)+`"}`, "")
	if len(l.withdrawn) != 0 {
		t.Fatalf("a foreign cancel withdrew %v", l.withdrawn)
	}
	pairCall(t, e, "/aiagent/api/connect/pair/cancel", admin, `{"id":"`+d["id"].(string)+`"}`, "")
	if _, ok := e.svc.TakePairTicket(rt); ok {
		t.Fatal("the relay ticket survived the cancel")
	}
	if c, _, _ := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+pt+`"}`, "198.51.100.9"); c != 404 {
		t.Fatalf("the phone ticket survived the cancel: %d", c)
	}
	if len(l.withdrawn) != 2 {
		t.Fatalf("the relay was told %v, want both ids", l.withdrawn)
	}
}

func TestReviewPL_H1_PhoneRedeemEndsTheDialogsRelayTicket(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	if c, _, _ := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+pt+`"}`, "198.51.100.9"); c != 200 {
		t.Fatalf("redeem %d", c)
	}
	if _, ok := e.svc.TakePairTicket(rt); ok {
		t.Fatal("the link's ticket outlived the phone's redeem of the same dialog")
	}
}

func TestReviewPL_ExpiryEndsBothTickets(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.RelayPairing = &linkRelay{}
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	now := e.now
	e.svc.pair.now = func() time.Time { return now }
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	now = now.Add(pairTTL + time.Second)
	if _, ok := e.svc.TakePairTicket(rt); ok {
		t.Fatal("an expired relay ticket was taken")
	}
	if c, _, _ := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+pt+`"}`, "198.51.100.9"); c != 404 {
		t.Fatalf("an expired phone ticket redeemed: %d", c)
	}
}

func TestReviewPL_L4_NoOtherRouteCarriesALinkOrATicket(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.AllowSharedUsers = true
	uid, user, _ := e.store.AddUser("nok", "")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	rt, pt := linkAndPhoneTickets(t, d)
	// the relay's offer is the admin's: a user's code and an admin's code for a user's token add none
	issueRaw(t, e, user, "https://aiagent.example.com")
	_, _, tb := pairCall(t, e, "/aiagent/api/tokens/"+uid.ID+"/pair", admin, `{"token":"`+user+`","origin":"https://aiagent.example.com"}`, "")
	if len(l.tickets) != 1 || l.tickets[0] != rt {
		t.Fatalf("offers %v: only the admin dialog's relay ticket may be offered", l.tickets)
	}
	for _, path := range []string{"/aiagent/api/connect/devices", "/aiagent/api/me", "/aiagent/api/connect/devices?scope=all"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set(TokenHeader, admin)
		resp, err := e.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		for _, secret := range []string{rt[5:], pt[5:], "relayLink", "relayQr"} {
			if strings.Contains(string(b), secret) {
				t.Errorf("%s carries %.12s...", path, secret)
			}
		}
	}
	if strings.Contains(tb, "relayLink") || strings.Contains(tb, "relayQr") {
		t.Fatalf("tokens pair carries a link: %s", tb)
	}
	// a user page: no link and no QR, and the answer is the plain four fields
	c, ud := issueRaw(t, e, user, "https://aiagent.example.com")
	if c != 200 || len(ud) != 4 || ud["relayQr"] != nil || ud["relayLink"] != nil {
		t.Fatalf("user page: %d %v", c, linkKeys(ud))
	}
}

func TestReviewPL_M1_MeNamesTheServersRelayIDOnlyWhenTheRelayIsOn(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	get := func() string {
		req := httptest.NewRequest("GET", "/aiagent/api/me", nil)
		req.Header.Set(TokenHeader, admin)
		resp, err := e.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if strings.Contains(get(), "relayServerId") {
		t.Fatal("/me names a relay id with the relay off")
	}
	e.svc.RelayServerID = "abcdefghijklmnopqrstuvwxyz"
	if !strings.Contains(get(), `"relayServerId":"abcdefghijklmnopqrstuvwxyz"`) {
		t.Fatal("/me does not name the relay id")
	}
}
