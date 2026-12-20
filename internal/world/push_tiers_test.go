package world

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// Owner, 2026-12-09: no kind of push can be turned off; instead each push
// carries a tier (level), and one session's items within two minutes become
// one push that still opens that session.

// pushEnv is an admin's phone, already seen, with items under the test's control.
func pushEnv(t *testing.T) (*env, *fakeRelay, *[]PushItem, time.Time) {
	t.Helper()
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	relay := newFakeRelay(t)
	e.svc.PushRelay = relay.srv.URL
	cur := &[]PushItem{}
	e.svc.pushSource = func(context.Context, Identity) ([]PushItem, error) { return *cur, nil }
	if err := e.svc.addPushDevice(handleA, admin); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	e.svc.pushTickAt(context.Background(), t0) // first seen: nothing waits
	return e, relay, cur, t0
}

func TestEachPushCarriesItsTierAndPage(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	*cur = []PushItem{
		{Kind: "answer", Key: "a|s1", Ref: "s1aaaaaa"},
		{Kind: "waiting", Key: "w|s2", Ref: "s2aaaaaa"},
		{Kind: "review", Key: "r|r1", Ref: "r1-page"},
		{Kind: "done", Key: "d|s4", Ref: "s4aaaaaa"},
	}
	e.svc.pushTickAt(context.Background(), t0.Add(15*time.Second))
	got := map[string]string{}
	for _, m := range relay.take() {
		got[m["kind"]] = m["level"] + "/" + m["page"] + "/" + m["ref"]
		if _, ok := m["count"]; ok {
			t.Errorf("a single item carries no count: %v", m)
		}
	}
	want := map[string]string{
		"answer":  "urgent/session/s1aaaaaa",
		"waiting": "urgent/session/s2aaaaaa",
		"review":  "normal/review/r1-page",
		"done":    "passive/session/s4aaaaaa",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// The first item of a session goes at once; what follows for the same
// session within two minutes is one push at the end of them, with the
// highest tier, a count, and the session as its link. Another session is
// never held for it.
func TestOneSessionsItemsWithinTwoMinutesAreOnePush(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	ctx := context.Background()
	*cur = []PushItem{{Kind: "done", Key: "d|s1|1", Name: "api", Ref: "s1aaaaaa", Look: "dev"}}
	e.svc.pushTickAt(ctx, t0.Add(15*time.Second))
	if got := relay.take(); len(got) != 1 || got[0]["kind"] != "done" {
		t.Fatalf("the first item goes at once: %v", got)
	}
	*cur = []PushItem{{Kind: "done", Key: "d|s1|2", Name: "api", Ref: "s1aaaaaa"}, {Kind: "done", Key: "d|s1|3", Name: "api", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(45*time.Second))
	*cur = append(*cur, PushItem{Kind: "done", Key: "d|s2|1", Name: "web", Ref: "s2aaaaaa"})
	e.svc.pushTickAt(ctx, t0.Add(60*time.Second))
	if got := relay.take(); len(got) != 1 || got[0]["ref"] != "s2aaaaaa" {
		t.Fatalf("within the window only the other session goes: %v", got)
	}
	e.svc.pushTickAt(ctx, t0.Add(2*time.Minute+15*time.Second))
	got := relay.take()
	if len(got) != 1 {
		t.Fatalf("one push at the window's end: %v", got)
	}
	m := got[0]
	if m["kind"] != "done" || m["level"] != "passive" || m["ref"] != "s1aaaaaa" || m["page"] != "session" ||
		m["count"] != "2" || m["text"] != "2 อัปเดต" || m["name"] != "api" {
		t.Fatalf("summary = %v", m)
	}
	e.svc.pushTickAt(ctx, t0.Add(5*time.Minute))
	if got := relay.take(); len(got) != 0 {
		t.Fatalf("nothing is pushed twice: %v", got)
	}
}

// An answer or waiting item is time-sensitive: it is not held behind a
// quieter push of the same session, and goes with what was held.
func TestAnUrgentItemIsNotHeldBehindAQuieterOne(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	ctx := context.Background()
	*cur = []PushItem{{Kind: "done", Key: "d|s1|1", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(15*time.Second))
	relay.take()
	*cur = []PushItem{{Kind: "done", Key: "d|s1|2", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(30*time.Second))
	*cur = []PushItem{{Kind: "done", Key: "d|s1|2", Ref: "s1aaaaaa"}, {Kind: "answer", Key: "a|s1|q", Text: "Deploy?", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(45*time.Second))
	got := relay.take()
	if len(got) != 1 || got[0]["kind"] != "answer" || got[0]["level"] != "urgent" || got[0]["count"] != "2" {
		t.Fatalf("the question goes at once, with what was held: %v", got)
	}
	e.svc.pushTickAt(ctx, t0.Add(3*time.Minute))
	if got := relay.take(); len(got) != 0 {
		t.Fatalf("nothing left to push: %v", got)
	}
}

// A question answered before the window ends is not pushed at its end.
func TestAQuestionAnsweredMeanwhileIsDropped(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	ctx := context.Background()
	*cur = []PushItem{{Kind: "answer", Key: "a|s1|1", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(15*time.Second))
	relay.take()
	*cur = []PushItem{{Kind: "answer", Key: "a|s1|2", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(30*time.Second))
	*cur = nil
	e.svc.pushTickAt(ctx, t0.Add(60*time.Second))
	e.svc.pushTickAt(ctx, t0.Add(2*time.Minute+30*time.Second))
	if got := relay.take(); len(got) != 0 {
		t.Fatalf("an answered question was pushed: %v", got)
	}
}

// Review pages are never merged with each other or with a session.
func TestReviewPagesAreNeverMerged(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	*cur = []PushItem{
		{Kind: "review", Key: "r|r1", Ref: "r1-page"},
		{Kind: "review", Key: "r|r2", Ref: "r2-page"},
		{Kind: "done", Key: "d|s1", Ref: "s1aaaaaa"},
	}
	e.svc.pushTickAt(context.Background(), t0.Add(15*time.Second))
	var refs []string
	for _, m := range relay.take() {
		refs = append(refs, m["ref"])
	}
	sort.Strings(refs)
	if strings.Join(refs, ",") != "r1-page,r2-page,s1aaaaaa" {
		t.Fatalf("pushed %v", refs)
	}
}

// A push the relay could not take is sent again on the next tick.
func TestAFailedPushIsTriedAgain(t *testing.T) {
	e, relay, cur, t0 := pushEnv(t)
	ctx := context.Background()
	relay.status[handleA] = 502
	*cur = []PushItem{{Kind: "waiting", Key: "w|s1", Ref: "s1aaaaaa"}}
	e.svc.pushTickAt(ctx, t0.Add(15*time.Second))
	relay.take()
	relay.status[handleA] = 0
	e.svc.pushTickAt(ctx, t0.Add(30*time.Second))
	if got := relay.take(); len(got) != 1 || got[0]["kind"] != "waiting" {
		t.Fatalf("retry: %v", got)
	}
}

// Scope: the root admin and an admin-duty account are pushed every room's
// sessions; a user token only its own room's.
func TestPushScopeAdminsEveryRoomUsersTheirOwn(t *testing.T) {
	e, root, boss, dev, _, _ := roomAdminEnv(t)
	o := e.svc.OSUsers
	room := func(name, sid string) {
		instance(t, o, name, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case apiPrefix + "/snapshot":
				_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[{"sessionId":"` + sid + `","displayName":"` + name + `","agentState":"blocked","live":true}]}}`))
			case apiPrefix + "/reviews":
				_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"reviews":[]}}`))
			default:
				w.WriteHeader(404)
			}
		})
	}
	room("boss", "b0b0b0b0-0000-0000-0000-000000000001")
	room("vibe", "d0d0d0d0-0000-0000-0000-000000000002")
	refs := func(tok string) string {
		id, ok := e.store.Identify(tok)
		if !ok {
			t.Fatal("token")
		}
		items, err := e.svc.defaultPushSource(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.Ref[:4])
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	for who, tok := range map[string]string{"root admin": root, "admin-duty boss": boss} {
		if got := refs(tok); got != "b0b0,d0d0" {
			t.Errorf("%s is pushed %q, want every room's session (b0b0,d0d0)", who, got)
		}
	}
	if got := refs(dev); got != "d0d0" {
		t.Errorf("user vibe is pushed %q, want only its own room's (d0d0)", got)
	}
}
