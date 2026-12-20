package world

import (
	"encoding/json"
	"strings"
	"testing"
)

// H1: the ticket in the relay link is also redeemable over plain HTTP with no token and no owner SAS.
func TestReviewPLLeakedLinkRedeemsOverHTTPWithoutSAS(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	_, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	link := d["relayLink"].(string)
	i := strings.Index(link, "t=pair_")
	ticket := link[i+2 : i+2+48]
	// the attacker only has the link: no token, no SAS
	code, _, body := pairCall(t, e, "/aiagent/pair", "", `{"code":"`+ticket+`"}`, "198.51.100.7")
	if code == 200 {
		t.Fatalf("a leaked relay link was redeemed over HTTP with no SAS and no token: %d %.80s", code, body)
	}
}

// claims of the notes: /tokens/<id>/pair and a user page carry no link; checked with the relay really on.
func TestReviewPLOtherRoutesCarryNoLink(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.AllowSharedUsers = true
	uid, user, _ := e.store.AddUser("nok", "")
	e.svc.RelayPairing = &linkRelay{}
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	code, _, body := pairCall(t, e, "/aiagent/api/tokens/"+uid.ID+"/pair", admin, `{"token":"`+user+`","origin":"https://aiagent.example.com"}`, "")
	if code != 200 || strings.Contains(body, "relay") {
		t.Fatalf("tokens pair: %d %s", code, body)
	}
	c2, d := issueRaw(t, e, user, "https://aiagent.example.com")
	b, _ := json.Marshal(d)
	if c2 != 200 || strings.Contains(string(b), "relay") {
		t.Fatalf("user page: %d %s", c2, b)
	}
	t.Logf("user page status %d keys ok", c2)
}

// M-new: a user token can replace the relay's single offer (new ticket for the user) and so kill the admin's open link.
func TestReviewPLUserTicketReplacesAdminsRelayOffer(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.AllowSharedUsers = true
	_, user, _ := e.store.AddUser("nok", "")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	issueRaw(t, e, admin, "https://aiagent.example.com")
	issueRaw(t, e, user, "https://aiagent.example.com")
	// a real PairGate keeps ONE offer, the newest: the admin's link is dead once a user asks for a code.
	if len(l.tickets) == 2 && l.tickets[0] != l.tickets[1] {
		t.Fatalf("a non-admin issue made a second relay offer (%d offers): the admin's relay link no longer pairs", len(l.tickets))
	}
}
