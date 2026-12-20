package world

import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

// roomLog records what each room's instance was asked.
type roomLog struct {
	sync.Mutex
	m map[string][]string
}

func (l *roomLog) saw(room string) []string {
	l.Lock()
	defer l.Unlock()
	return append([]string(nil), l.m[room]...)
}

func (l *roomLog) reset() {
	l.Lock()
	l.m = map[string][]string{}
	l.Unlock()
}

// homeRooms serves boss's and vibe's instances: each lists one session and
// its own workspace.
func homeRooms(t *testing.T, e *env) *roomLog {
	t.Helper()
	log := &roomLog{m: map[string][]string{}}
	o := e.svc.OSUsers
	for _, room := range []string{"boss", "vibe"} {
		instance(t, o, room, func(w http.ResponseWriter, r *http.Request) {
			log.Lock()
			log.m[room] = append(log.m[room], r.Method+" "+strings.TrimPrefix(r.URL.Path, apiPrefix))
			log.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == apiPrefix+"/snapshot" {
				_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[{"sessionId":"` + room + `-sess","displayName":"` + room + `","live":true,"messageVia":"agcmd"}],"workspaces":[{"name":"` + room + `-ws"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"from":"` + room + `"}}`))
		})
	}
	return log
}

// An admin-duty account with no X-Aiagent-As works from its own room (its
// workspaces, new sessions, AI accounts), and still sees and commands every
// session on the machine, as the admin does. This is what its phone gets:
// the app sends no room header.
func TestAdminDutyHomeIsItsOwnRoomWithEverySessionInReach(t *testing.T) {
	e, root, boss, vibe, _, _ := roomAdminEnv(t)
	log := homeRooms(t, e)
	bossPhone := pairDevice(t, e, boss)

	for _, tok := range []string{boss, bossPhone} {
		code, _, body := e.do(t, "GET", apiPrefix+"/snapshot", tok, "")
		if code != 200 || !strings.Contains(body, `"boss-ws"`) || strings.Contains(body, `"api"`) {
			t.Fatalf("home snapshot workspaces: %d %s", code, body)
		}
		if !strings.Contains(body, `"boss-sess"`) || !strings.Contains(body, `"vibe-sess"`) || strings.Count(body, `"boss-sess"`) != 1 {
			t.Fatalf("home snapshot sessions: %s", body)
		}
		i := strings.Index(body, `"sessionId":"vibe-sess"`)
		if b := body[i:]; strings.Contains(b[:strings.Index(b, "}")], `"readOnly":true`) {
			t.Fatalf("another room's session is read-only at home: %s", b)
		}
	}
	// a new session opens in its own room; a send reaches the session's room
	log.reset()
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions", boss, `{"workspace":"boss-ws","provider":"claude"}`); code != 200 || !contains(log.saw("boss"), "POST /sessions") {
		t.Fatalf("new session = %d %s, boss saw %v", code, body, log.saw("boss"))
	}
	next(e)
	if code, _, body := e.do(t, "POST", apiPrefix+"/sessions/vibe-sess/message", bossPhone, `{"message":"hi"}`); code != 200 || !contains(log.saw("vibe"), "POST /sessions/vibe-sess/message") {
		t.Fatalf("cross-room send = %d %s, vibe saw %v", code, body, log.saw("vibe"))
	}
	// its AI accounts are its room's
	log.reset()
	if code, _, _ := e.do(t, "GET", apiPrefix+"/accounts", boss, ""); code != 200 || !contains(log.saw("boss"), "GET /accounts") {
		t.Fatalf("accounts went elsewhere: boss saw %v", log.saw("boss"))
	}
	// pictures are kept where its own sessions can read them
	log.reset()
	next(e)
	if code, _ := e.doAs(t, "POST", apiPrefix+"/uploads", boss, "x", map[string]string{"Content-Type": "image/png"}); code != 200 || !contains(log.saw("boss"), "POST /uploads") {
		t.Fatalf("upload = %d, boss saw %v", code, log.saw("boss"))
	}
	// machine settings stay the main service's
	log.reset()
	if code, _, _ := e.do(t, "GET", apiPrefix+"/policy", boss, ""); code != 200 || len(log.saw("boss")) != 0 {
		t.Fatalf("policy = %d, boss saw %v", code, log.saw("boss"))
	}
	// the root admin is unchanged: the machine's own workspaces
	// (the rooms' are offered beside them, roomWorkspaces)
	if own, _ := snapRoomWorkspaces(t, e, root); !contains(own, "api") || contains(own, "boss-ws") {
		t.Fatalf("root's own workspaces: %v", own)
	}
	// a plain user still cannot cross rooms
	next(e)
	if code, _, _ := e.do(t, "POST", apiPrefix+"/sessions/boss-sess/message", vibe, `{"message":"hi"}`); code != 403 {
		t.Fatalf("a user sent into another room: %d", code)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Phones and QR-signed browsers may sign their own room's AI accounts in and
// out, as the web token does; never another room's, never the root's.
func TestPhonesSignInOnlyTheirOwnRoomsAIAccounts(t *testing.T) {
	e, root, boss, vibe, _, _ := roomAdminEnv(t)
	log := homeRooms(t, e)
	vibePhone := pairDevice(t, e, vibe)
	bossPhone := pairDevice(t, e, boss)
	rootPhone := pairDevice(t, e, root)

	log.reset()
	for _, a := range []string{"login", "code", "cancel", "logout"} {
		e.svc.userWrites = nil
		code, _ := e.doAs(t, "POST", apiPrefix+"/accounts/claude/"+a, vibePhone, `{"code":"abcdefgh12"}`, map[string]string{AsHeader: "boss"})
		if code != 200 {
			t.Fatalf("vibe's phone %s = %d", a, code)
		}
	}
	if len(log.saw("boss")) != 0 || len(log.saw("vibe")) != 4 {
		t.Fatalf("vibe's phone reached boss %v / vibe %v", log.saw("boss"), log.saw("vibe"))
	}
	if code, _, _ := e.do(t, "GET", apiPrefix+"/accounts", bossPhone, ""); code != 200 || !contains(log.saw("boss"), "GET /accounts") {
		t.Fatalf("boss's phone accounts = %d, boss saw %v", code, log.saw("boss"))
	}
	// the root's own accounts stay on the web
	for _, tok := range []string{rootPhone} {
		if code, _, _ := e.do(t, "GET", apiPrefix+"/accounts", tok, ""); code != 403 {
			t.Fatalf("root's phone reached the root's accounts: %d", code)
		}
	}
	// and everything else a phone may not do stays closed
	if code, _, _ := e.do(t, "GET", apiPrefix+"/policy", bossPhone, ""); code != 403 {
		t.Fatalf("boss's phone policy = %d", code)
	}
}
