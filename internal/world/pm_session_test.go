package world

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// regexpHost matches a host name or an IPv4 address written out in text.
func regexpHost() *regexp.Regexp {
	return regexp.MustCompile(`\b[a-z0-9-]+(\.[a-z0-9-]+)*\.(com|net|org|io|dev|app|co|local|lan|internal|cloud|xyz)\b|\b\d{1,3}(\.\d{1,3}){3}\b`)
}

const (
	pmAPIID   = "11111111-aaaa-4000-8000-000000000001"
	pmWebID   = "22222222-aaaa-4000-8000-000000000002"
	pmAdminID = "33333333-aaaa-4000-8000-000000000003"
)

// pmSessionAt registers a live interactive Claude session whose cwd is cwd,
// the same way the collector finds the sessions of this machine.
func pmSessionAt(t *testing.T, e *env, pid, id, cwd string) {
	t.Helper()
	fakeProc(t, e.proc, pid, "999")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", pid+".json"),
		`{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"`+cwd+`","startedAt":1762251600000,"kind":"interactive","status":"idle"}`)
}

// newPMSessionEnv is a machine with three configured workspaces (api, web and
// a protected admin one), a live session in each, and an admin and a user token.
func newPMSessionEnv(t *testing.T) (*env, string, string) {
	t.Helper()
	e := newEnv(t)
	admin, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("lew", "lew")
	if err != nil {
		t.Fatal(err)
	}
	e.col.Workspaces = append(e.col.Workspaces, workspaceEntry{name: "admin", session: "admin", dir: "/home/dev/admin", provider: "claude", protected: true})
	pmSessionAt(t, e, "4101", pmAPIID, "/home/dev/api")
	pmSessionAt(t, e, "4102", pmWebID, "/home/dev/web")
	pmSessionAt(t, e, "4103", pmAdminID, "/home/dev/admin")
	return e, admin, user
}

// fakeDelivery records what the PM delivery seam was asked to send.
func fakeDelivery(e *env, fail error) *[]string {
	sent := &[]string{}
	e.svc.pmDeliver = func(_ context.Context, id, text string) error {
		*sent = append(*sent, id+"|"+text)
		return fail
	}
	return sent
}

// setPM makes one call to the route. Writes are spaced one second apart per
// identity (writeSpacing), so the helper waits that long after each one.
func setPM(t *testing.T, e *env, tok, id string, on bool) (int, map[string]any) {
	t.Helper()
	defer time.Sleep(writeSpacing)
	code, m, _ := e.do(t, "POST", "/aiagent/api/pm/session", tok, fmt.Sprintf(`{"sessionId":%q,"on":%t}`, id, on))
	return code, m
}

func TestPMSessionIsAdminOnly(t *testing.T) {
	e, _, user := newPMSessionEnv(t)
	sent := fakeDelivery(e, nil)
	if code, _ := setPM(t, e, user, pmAPIID, true); code != 403 {
		t.Fatalf("user set PM: %d, want 403", code)
	}
	if got := e.svc.LoadPolicy().PMSession; got != "" {
		t.Errorf("policy PMSession = %q after a refused user call; want empty", got)
	}
	if len(*sent) != 0 {
		t.Errorf("a refused user call delivered %v", *sent)
	}
}

func TestPMSessionRefusesUnknownProtectedAndMalformed(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	sent := fakeDelivery(e, nil)
	cases := []struct {
		name, id string
		want     int
	}{
		{"unknown session", "44444444-aaaa-4000-8000-000000000004", 404},
		{"protected workspace session", pmAdminID, 409},
		{"empty id", "", 400},
		{"path-like id", "../etc", 400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if code, m := setPM(t, e, admin, c.id, true); code != c.want {
				t.Fatalf("%s: %d %v, want %d", c.name, code, m, c.want)
			}
			if got := e.svc.LoadPolicy().PMSession; got != "" {
				t.Errorf("PMSession = %q after refusal; want empty", got)
			}
		})
	}
	if len(*sent) != 0 {
		t.Errorf("refused sessions were delivered to: %v", *sent)
	}
}

// A session that lives in a room user's account is never the PM: the brief
// would reach that user with the admin's workers in it. The lookup is a fake
// here (a real room needs an OS-user instance on a socket).
func TestPMRoomSessionIsRefusedByTheLookup(t *testing.T) {
	inRoom := func(_ context.Context, id string) string {
		if id == pmAPIID {
			return "lew"
		}
		return ""
	}
	var ae *APIError
	if err := pmRoomRefusal(context.Background(), inRoom, pmAPIID); !errors.As(err, &ae) || ae.Status != 409 {
		t.Fatalf("room session: %v, want a 409 APIError", err)
	}
	if err := pmRoomRefusal(context.Background(), inRoom, pmWebID); err != nil {
		t.Fatalf("the admin's own session was refused: %v", err)
	}
}

func TestPMSessionRefusesARoomUsersSession(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	sent := fakeDelivery(e, nil)
	e.svc.pmRoomOf = func(_ context.Context, id string) string {
		if id == pmAPIID {
			return "lew"
		}
		return ""
	}
	if code, m := setPM(t, e, admin, pmAPIID, true); code != 409 {
		t.Fatalf("room session as PM: %d %v, want 409", code, m)
	}
	if got := e.svc.LoadPolicy().PMSession; got != "" {
		t.Errorf("PMSession = %q after a room refusal; want empty", got)
	}
	if len(*sent) != 0 {
		t.Errorf("a room session was sent the brief: %v", *sent)
	}
	if code, m := setPM(t, e, admin, pmWebID, true); code != 200 {
		t.Fatalf("the admin's own session as PM: %d %v, want 200", code, m)
	}
}

func TestPMSessionIsAtMostOne(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	fakeDelivery(e, nil)
	if code, m := setPM(t, e, admin, pmAPIID, true); code != 200 {
		t.Fatalf("first PM: %d %v", code, m)
	}
	if code, m := setPM(t, e, admin, pmWebID, true); code != 200 {
		t.Fatalf("second PM: %d %v", code, m)
	}
	if got := e.svc.LoadPolicy().PMSession; got != pmWebID {
		t.Fatalf("PMSession = %q; want the later one %q", got, pmWebID)
	}
	// turning off a session that is not the PM changes nothing
	if code, _ := setPM(t, e, admin, pmAPIID, false); code != 200 {
		t.Fatalf("off for a non-PM session: %d", code)
	}
	if got := e.svc.LoadPolicy().PMSession; got != pmWebID {
		t.Errorf("PMSession = %q after turning off another session; want %q", got, pmWebID)
	}
	if code, _ := setPM(t, e, admin, pmWebID, false); code != 200 {
		t.Fatalf("off for the PM: %d", code)
	}
	if got := e.svc.LoadPolicy().PMSession; got != "" {
		t.Errorf("PMSession = %q after turning the PM off; want empty", got)
	}
}

func TestPMSessionBriefListsWorkersOnly(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	sent := fakeDelivery(e, nil)
	if code, m := setPM(t, e, admin, pmAPIID, true); code != 200 {
		t.Fatalf("set PM: %d %v", code, m)
	}
	b, err := os.ReadFile(filepath.Join(e.store.dir, "pm", "brief.md"))
	if err != nil {
		t.Fatalf("brief not written: %v", err)
	}
	brief := string(b)
	if len(b) > pmBriefMax {
		t.Errorf("brief is %d bytes, cap is %d", len(b), pmBriefMax)
	}
	for _, want := range []string{"- api ", "- web ", "- docs "} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief does not list worker %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "- admin ") {
		t.Errorf("brief lists the protected workspace as a worker:\n%s", brief)
	}
	for _, secret := range []string{"/home/dev", pmAPIID, "token", "secret", ".ssh", "protected.json", "/.local/state", e.store.dir} {
		if strings.Contains(brief, secret) {
			t.Errorf("brief leaks %q:\n%s", secret, brief)
		}
	}
	if len(*sent) != 1 {
		t.Fatalf("delivered %d messages; want 1: %v", len(*sent), *sent)
	}
	id, text, _ := strings.Cut((*sent)[0], "|")
	if id != pmAPIID {
		t.Errorf("message went to %q; want the PM %q", id, pmAPIID)
	}
	// the only state path the message may name is the brief file itself
	if n := strings.Count(text, e.store.dir); n != 1 || !strings.Contains(text, filepath.Join(e.store.dir, "pm", "brief.md")) {
		t.Errorf("PM message names the state directory %d times; want exactly the brief path: %q", n, text)
	}
	if strings.Contains(text, "protected.json") || strings.Contains(text, "/.local/state") {
		t.Errorf("PM message leaks a state path: %q", text)
	}
	for _, want := range []string{"brief.md", "agcmd dispatch", "sub-agents"} {
		if !strings.Contains(text, want) {
			t.Errorf("PM message %q does not mention %q", text, want)
		}
	}
	if len(text) > 400 {
		t.Errorf("PM message is %d bytes; it should be short", len(text))
	}
}

// The cap is checked on the brief builder directly: a machine with 300 workers
// takes longer to snapshot than the HTTP test client waits for.
func TestPMBriefIsCapped(t *testing.T) {
	e, _, _ := newPMSessionEnv(t)
	for i := 0; i < 300; i++ {
		e.col.Workspaces = append(e.col.Workspaces, workspaceEntry{
			name: fmt.Sprintf("worker-%03d-%s", i, strings.Repeat("x", 40)), session: fmt.Sprintf("w%03d", i), dir: fmt.Sprintf("/home/dev/w%03d", i), provider: "claude",
		})
	}
	if err := e.svc.writePMBrief(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.store.dir, "pm", "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > pmBriefMax {
		t.Errorf("brief is %d bytes with 300 workers, cap is %d", len(b), pmBriefMax)
	}
	if !strings.Contains(string(b), "more workers not listed") {
		t.Errorf("a capped brief should say how many workers were left out")
	}
}

func TestPMSessionDeliveryFailureIsReported(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	fakeDelivery(e, errors.New("tmux refused"))
	code, m := setPM(t, e, admin, pmAPIID, true)
	if code != 200 {
		t.Fatalf("set PM with a failed delivery: %d %v", code, m)
	}
	details, _ := m["details"].(map[string]any)
	if details["delivered"] != false {
		t.Errorf("delivered = %v; want false", details["delivered"])
	}
	if got := e.svc.LoadPolicy().PMSession; got != pmAPIID {
		t.Errorf("PMSession = %q; the PM is set even when the message could not be typed", got)
	}
}

func TestPMSessionBadgeIsAdminOnly(t *testing.T) {
	e, admin, user := newPMSessionEnv(t)
	fakeDelivery(e, nil)
	if code, _ := setPM(t, e, admin, pmAPIID, true); code != 200 {
		t.Fatal("set PM")
	}
	pmFlag := func(raw map[string]any) map[string]bool {
		out := map[string]bool{}
		details, _ := raw["details"].(map[string]any)
		list, _ := details["sessions"].([]any)
		for _, x := range list {
			s := x.(map[string]any)
			id, _ := s["sessionId"].(string)
			pm, has := s["pm"].(bool)
			out[id] = has && pm
		}
		return out
	}
	_, adminSnap, _ := e.do(t, "GET", "/aiagent/api/snapshot", admin, "")
	if got := pmFlag(adminSnap); !got[pmAPIID] || got[pmWebID] {
		t.Errorf("admin snapshot pm flags = %v; want only %s", got, pmAPIID)
	}
	_, userSnap, raw := e.do(t, "GET", "/aiagent/api/snapshot", user, "")
	if strings.Contains(raw, `"pm":true`) {
		t.Errorf("user snapshot carries a pm flag: %s", raw)
	}
	if got := pmFlag(userSnap); got[pmAPIID] {
		t.Errorf("user snapshot marks the PM session")
	}
	code, detail, _ := e.do(t, "GET", "/aiagent/api/sessions/"+pmAPIID, admin, "")
	if code != 200 {
		t.Fatalf("admin detail: %d", code)
	}
	if s, _ := detail["details"].(map[string]any)["session"].(map[string]any); s["pm"] != true {
		t.Errorf("admin detail pm = %v; want true", s["pm"])
	}
}

func TestPMSessionChangeIsAudited(t *testing.T) {
	e, admin, _ := newPMSessionEnv(t)
	fakeDelivery(e, nil)
	if code, _ := setPM(t, e, admin, pmAPIID, true); code != 200 {
		t.Fatal("set PM")
	}
	b, err := os.ReadFile(e.auditFP)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "aiagent.pmSession") {
		t.Errorf("audit log has no aiagent.pmSession record:\n%s", b)
	}
}

// The web shows the badge and the admin button, and the strings are pinned
// the way the neighbouring web tests pin theirs: Thai in app.js, English in i18n.js.
func TestPMSessionWebIsWired(t *testing.T) {
	app, err := fs.ReadFile(uiFS, "app.js")
	if err != nil {
		t.Fatal(err)
	}
	i18n, err := fs.ReadFile(uiFS, "i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"'/pm/session'", "'ตั้งเป็น PM'", "'เลิกเป็น PM'", "sess.pm", "pmBadge("} {
		if !strings.Contains(string(app), want) {
			t.Errorf("app.js does not contain %s", want)
		}
	}
	for _, want := range []string{"'ตั้งเป็น PM': 'Make PM'", "'เลิกเป็น PM': 'Stop being PM'"} {
		if !strings.Contains(string(i18n), want) {
			t.Errorf("i18n.js does not translate: %s", want)
		}
	}
}

// The base PM skill ships with the other skills and names no real project,
// host, or person.
func TestPMBaseSkillIsNeutral(t *testing.T) {
	root := filepath.Join("..", "..", "packaging", "skills")
	skill, err := os.ReadFile(filepath.Join(root, "pm-base", "SKILL.md"))
	if err != nil {
		t.Fatalf("pm-base skill missing: %v", err)
	}
	for _, want := range []string{"worktree", "done", "quota", "admin"} {
		if !strings.Contains(strings.ToLower(string(skill)), want) {
			t.Errorf("pm-base skill does not cover %q", want)
		}
	}
	forbidden := []string{"littledays", "example-assistant", "wobbloo", "aiagentmobile", "joinanny", "hotkhwan", "/users/", "/home/"}
	hostLike := regexpHost()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		low := strings.ToLower(string(b))
		for _, f := range forbidden {
			if strings.Contains(low, f) {
				t.Errorf("%s mentions %q", p, f)
			}
		}
		if strings.Contains(low, "@") {
			t.Errorf("%s contains an address", p)
		}
		for _, h := range hostLike.FindAllString(low, -1) {
			if h != "example.com" {
				t.Errorf("%s names host %q", p, h)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
