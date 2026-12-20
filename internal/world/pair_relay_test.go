package world

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRelayPairing records what the world tells the relay and answers a confirm as told.
type fakeRelayPairing struct {
	mu        sync.Mutex
	tickets   []string
	expires   []time.Time
	sasSeen   []string
	confirms  error
	withdrawn []string
}

func (f *fakeRelayPairing) OfferPairTicket(ticket string, expires time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets = append(f.tickets, ticket)
	f.expires = append(f.expires, expires)
}

func (f *fakeRelayPairing) WithdrawPairTicket(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawn = append(f.withdrawn, id)
}

func (f *fakeRelayPairing) ConfirmPairSAS(sas string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sasSeen = append(f.sasSeen, sas)
	return f.confirms
}

func TestRelayOfferIsMadeForTheAdminsDialogTicketOnly(t *testing.T) {
	e := newEnv(t)
	f := &fakeRelayPairing{}
	e.svc.RelayPairing = f
	e.svc.AllowSharedUsers = true
	admin, _ := e.store.Enable("test")
	uid, user, _ := e.store.AddUser("nok", "")
	_, t1 := issuePair(t, e, admin)
	// the admin's own pairing code for a user token it holds goes through the offer too
	code, _, body := pairCall(t, e, "/aiagent/api/tokens/"+uid.ID+"/pair", admin, `{"token":"`+user+`","origin":"https://aiagent.example.com"}`, "")
	if code != 200 {
		t.Fatalf("token pair: %d %s", code, body)
	}
	// the admin's own dialog offers its ticket; the ticket made for a user's token is HTTP only (no offer), so it
	// cannot take the open slot of the admin's dialog
	if len(f.tickets) != 1 || f.tickets[0] != t1 {
		t.Fatalf("offers = %v", f.tickets)
	}
	if left := time.Until(f.expires[0]); left < 9*time.Minute || left > 10*time.Minute+time.Second {
		t.Fatalf("offered expiry in %v", left)
	}
}

func TestNoRelayPairingMeansNoOfferAndNoConfirmRoute(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	issuePair(t, e, admin) // must not panic with the hook unset
	code, _, body := pairCall(t, e, "/aiagent/api/connect/pair/confirm", admin, `{"sas":"123456"}`, "")
	if code != 404 {
		t.Fatalf("confirm without a relay: %d %s", code, body)
	}
}

func TestTakePairTicketIsTheSameSingleUseAsHTTPRedeem(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")

	t.Run("relay take then http redeem", func(t *testing.T) {
		_, ticket := issuePair(t, e, admin)
		mint, ok := e.svc.TakePairTicket(ticket)
		if !ok || mint == nil {
			t.Fatal("a live ticket was not taken")
		}
		if code, _, _ := redeem(t, e, ticket, "203.0.113.1"); code != 404 {
			t.Fatalf("http redeem after the relay took the ticket: %d", code)
		}
		if _, ok := e.svc.TakePairTicket(ticket); ok {
			t.Fatal("the ticket was taken twice")
		}
	})
	t.Run("http redeem then relay take", func(t *testing.T) {
		_, ticket := issuePair(t, e, admin)
		if code, _, body := redeem(t, e, ticket, "203.0.113.1"); code != 200 {
			t.Fatalf("redeem: %d %s", code, body)
		}
		if _, ok := e.svc.TakePairTicket(ticket); ok {
			t.Fatal("the relay took a ticket that HTTP had already redeemed")
		}
	})
	t.Run("unknown, malformed and expired", func(t *testing.T) {
		for _, bad := range []string{"", "pair_x", "pair_" + strings.Repeat("A", 43), "not a ticket"} {
			if _, ok := e.svc.TakePairTicket(bad); ok {
				t.Fatalf("%q was taken", bad)
			}
		}
		now := time.Now()
		e.svc.pair.now = func() time.Time { return now }
		_, ticket := issuePair(t, e, admin)
		e.svc.pair.now = func() time.Time { return now.Add(pairTTL + time.Second) }
		if _, ok := e.svc.TakePairTicket(ticket); ok {
			t.Fatal("an expired ticket was taken")
		}
	})
	t.Run("a revoked page token opens nothing", func(t *testing.T) {
		_, user, _ := e.store.AddUser("pim", "")
		_, ticket := issuePair(t, e, user)
		if err := e.store.Disable("test"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = e.store.Enable("test") }()
		if _, ok := e.svc.TakePairTicket(ticket); ok {
			t.Fatal("a ticket of a token that is gone was taken")
		}
	})
}

func TestRelayMintIsTheRedeemPathWithTheScopeOfThePage(t *testing.T) {
	e := newEnv(t)
	e.svc.AllowSharedUsers = true
	admin, _ := e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	for _, tok := range []string{admin, user} {
		_, ticket := issuePair(t, e, tok)
		mint, ok := e.svc.TakePairTicket(ticket)
		if !ok {
			t.Fatal("take failed")
		}
		id, token, err := mint("relay abcd1234", "", "")
		if err != nil {
			t.Fatalf("mint: %v", err)
		}
		page, _ := e.store.Identify(tok)
		phone, ok := e.store.Identify(token)
		if token == tok || !ok || phone.DeviceID != id || phone.Role != page.Role || phone.UserID != page.UserID {
			t.Fatalf("minted %+v (%v) for a page of %+v", phone, ok, page)
		}
	}
	// the redeem path writes an audit line, here with the relay as the origin, never the ticket or token
	b, err := os.ReadFile(e.auditFP)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "aiagent-pair@relay") {
		t.Fatalf("no audit line for the relay mint: %s", b)
	}
}

func TestRelayMintRefusedWhenThePageTokenIsGoneByConfirmTime(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	_, ticket := issuePair(t, e, admin)
	mint, ok := e.svc.TakePairTicket(ticket)
	if !ok {
		t.Fatal("take failed")
	}
	if err := e.store.Disable("test"); err != nil { // the owner turned the service off while the SAS was pending
		t.Fatal(err)
	}
	if _, _, err := mint("relay x", "", ""); err == nil {
		t.Fatal("a token was minted for a page token that no longer exists")
	}
}

func TestRelayMintRefusedInSharedModeForAUser(t *testing.T) {
	e := newEnv(t)
	_, _ = e.store.Enable("test")
	_, user, _ := e.store.AddUser("nok", "")
	_, ticket := issuePair(t, e, user)
	mint, ok := e.svc.TakePairTicket(ticket)
	if !ok {
		t.Fatal("take failed")
	}
	if _, _, err := mint("relay x", "", ""); err == nil {
		t.Fatal("shared mode minted a user's phone, as the HTTP redeem refuses")
	}
}

func TestConfirmRouteIsAdminOnlyAndOneShape(t *testing.T) {
	e := newEnv(t)
	f := &fakeRelayPairing{}
	e.svc.RelayPairing = f
	admin, _ := e.store.Enable("test")
	e.svc.AllowSharedUsers = true
	_, user, _ := e.store.AddUser("nok", "")
	_, phone, _ := e.store.AddDevice(Identity{Role: RoleAdmin}, DeviceInfo{Name: "p"})
	const path = "/aiagent/api/connect/pair/confirm"

	if code, _, _ := pairCall(t, e, path, "", `{"sas":"123456"}`, ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	for name, tok := range map[string]string{"user": user, "paired phone": phone} {
		if code, _, _ := pairCall(t, e, path, tok, `{"sas":"123456"}`, ""); code != 403 && code != 404 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if len(f.sasSeen) != 0 {
		t.Fatalf("a non-admin reached the relay: %v", f.sasSeen)
	}
	for _, bad := range []string{`{}`, `{"sas":"12345"}`, `{"sas":"12345a"}`, `{"sas":"1234567"}`, `nope`} {
		if code, _, _ := pairCall(t, e, path, admin, bad, ""); code != 400 {
			t.Fatalf("body %q: %d", bad, code)
		}
	}
	if len(f.sasSeen) != 0 {
		t.Fatalf("a malformed SAS reached the relay: %v", f.sasSeen)
	}
	code, cc, body := pairCall(t, e, path, admin, `{"sas":"123456"}`, "")
	if code != 200 || !strings.Contains(cc, "no-store") || len(f.sasSeen) != 1 || f.sasSeen[0] != "123456" {
		t.Fatalf("confirm: %d %q %s %v", code, cc, body, f.sasSeen)
	}
	if strings.Contains(body, "token") {
		t.Fatalf("the confirm answer must not carry a token: %s", body)
	}
	f.confirms = errors.New("sas mismatch")
	code, _, body = pairCall(t, e, path, admin, `{"sas":"654321"}`, "")
	if code != 404 || !strings.Contains(body, "AIAGENT_PAIR_INVALID") || strings.Contains(body, "mismatch") {
		t.Fatalf("a refused confirm must answer the one generic way: %d %s", code, body)
	}
}
