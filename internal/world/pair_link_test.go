package world

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// linkRelay is a RelayPairing that can also build a link, as relayclient.PairGate does.
type linkRelay struct {
	fakeRelayPairing
	err   error
	asked []string // relay origins it was asked about
}

func (l *linkRelay) PairLink(ticket, relayOrigin string) (string, error) {
	l.asked = append(l.asked, relayOrigin)
	if l.err != nil {
		return "", l.err
	}
	return "v=1&t=" + ticket + "&r=" + relayOrigin, nil
}

func issueRaw(t *testing.T, e *env, token, origin string) (int, map[string]any) {
	t.Helper()
	code, _, body := pairCall(t, e, "/aiagent/api/connect/pair", token, `{"origin":"`+origin+`"}`, "")
	var env struct {
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal([]byte(body), &env)
	return code, env.Details
}

func TestRelayLinkIsInTheIssueAnswerOnlyWhenTheRelayIsOn(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	code, off := issueRaw(t, e, admin, "https://aiagent.example.com")
	if code != 200 {
		t.Fatal(code)
	}
	// flag off (no RelayPairing): exactly the four fields of before
	if len(off) != 4 || off["id"] == nil || off["code"] == nil || off["expiresAt"] == nil || off["qr"] == nil {
		t.Fatalf("answer with the relay off: %v", linkKeys(off))
	}
	_, _, raw := pairCall(t, e, "/aiagent/api/connect/pair", admin, `{"origin":"https://aiagent.example.com"}`, "")
	if strings.Contains(raw, "relay") {
		t.Fatalf("the relay is off but the answer mentions it: %s", raw)
	}

	// a RelayPairing that cannot build links (or no relay origin configured) adds nothing either
	f := &fakeRelayPairing{}
	e.svc.RelayPairing = f
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	if _, d := issueRaw(t, e, admin, "https://aiagent.example.com"); len(d) != 4 {
		t.Fatalf("a relay without links: %v", linkKeys(d))
	}
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = ""
	if _, d := issueRaw(t, e, admin, "https://aiagent.example.com"); len(d) != 4 || len(l.asked) != 0 {
		t.Fatalf("no relay origin configured: %v %v", linkKeys(d), l.asked)
	}
}

func linkKeys(m map[string]any) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return k
}

func TestRelayLinkIsBuiltFromTheTicketOriginAndConfiguredRelay(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com:8443"
	code, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	if code != 200 {
		t.Fatal(code)
	}
	link, _ := d["relayLink"].(string)
	ticket := l.tickets[0]
	want := "https://aiagent.example.com/#v=1&t=" + ticket + "&r=wss://relay.example.com:8443"
	if link != want {
		t.Fatalf("link %q, want %q", link, want)
	}
	if qr, _ := d["relayQr"].(string); !strings.HasPrefix(qr, "data:image/png;base64,") {
		t.Fatalf("relayQr = %.40q", qr)
	}
	if strings.Contains(link, admin) || strings.Contains(link, "kaw_") {
		t.Fatal("the link carries a token")
	}
	// the page's own origin is what is named, never a hard-coded host
	if strings.Contains(link, "joinanny") {
		t.Fatal("hard-coded host")
	}
	// the link has a ticket of its own: the phone app's QR ticket is a different one, and only the link's is offered
	if strings.Contains(d["code"].(string), "c="+ticket) || strings.Contains(link, strings.TrimPrefix(d["code"].(string), "aiagent://pair?c=")[:20]) {
		t.Fatal("link and QR code must carry different tickets")
	}
	// a loopback http origin (the local test page) keeps its scheme
	_, d = issueRaw(t, e, admin, "http://127.0.0.1:8080")
	if got, _ := d["relayLink"].(string); !strings.HasPrefix(got, "http://127.0.0.1:8080/#v=1&") {
		t.Fatalf("loopback link %q", got)
	}
}

func TestRelayLinkRefusedBuildAddsNoFieldAndNeverBreaksTheCode(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	l := &linkRelay{err: errors.New("bad relay origin")}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	code, d := issueRaw(t, e, admin, "https://aiagent.example.com")
	if code != 200 || d["code"] == nil || d["relayLink"] != nil || d["relayQr"] != nil {
		t.Fatalf("%d %v", code, linkKeys(d))
	}
}

func TestRelayLinkOnlyForAnAdminPage(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	e.svc.AllowSharedUsers = true
	_, user, _ := e.store.AddUser("nok", "")
	l := &linkRelay{}
	e.svc.RelayPairing = l
	e.svc.RelayTestOrigin = "wss://relay.example.com"
	// a user could not confirm the digits (admin only), so no link is made for one
	code, d := issueRaw(t, e, user, "https://aiagent.example.com")
	if code != 200 && code != 403 && code != 404 {
		t.Fatal(code)
	}
	if d["relayLink"] != nil {
		t.Fatalf("a user got a relay link")
	}
	// a second admin page gets its own ticket: nothing of the first one's link
	_, a := issueRaw(t, e, admin, "https://aiagent.example.com")
	_, b := issueRaw(t, e, admin, "https://aiagent.example.com")
	if a["relayLink"] == nil || a["relayLink"] == b["relayLink"] {
		t.Fatal("each ticket has its own link")
	}
	// the link is only in the issue answer: the cancel answer and the device list carry none
	_, _, body := pairCall(t, e, "/aiagent/api/connect/pair/cancel", admin, `{"id":"`+a["id"].(string)+`"}`, "")
	if strings.Contains(body, "relayLink") || strings.Contains(body, "pair_") {
		t.Fatal(body)
	}
}
