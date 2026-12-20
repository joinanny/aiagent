package world

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// usableRooms serves boss's and vibe's instances: each has one workspace
// whose folder exists, as a real room has (example-aiagent-host, 2026-12-09).
func usableRooms(t *testing.T, e *env) *roomLog {
	t.Helper()
	log := &roomLog{m: map[string][]string{}}
	for _, room := range []string{"boss", "vibe"} {
		instance(t, e.svc.OSUsers, room, func(w http.ResponseWriter, r *http.Request) {
			log.Lock()
			log.m[room] = append(log.m[room], r.Method+" "+strings.TrimPrefix(r.URL.Path, apiPrefix)+" as="+r.Header.Get(AsHeader))
			log.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == apiPrefix+"/snapshot" {
				_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"sessions":[],"workspaces":[{"name":"` + room + `","tmuxSession":"core:` + room + `","dir":"/home/` + room + `/work","dirExists":true,"tmuxAlive":true,"agentCommand":"claude","agentReady":true}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":"SUCCESS","details":{"provider":"claude","displayName":"` + room + `"}}`))
		})
	}
	return log
}

type roomWS struct {
	Room      string `json:"room"`
	Name      string `json:"name"`
	Dir       string `json:"dir"`
	DirExists bool   `json:"dirExists"`
}

func snapRoomWorkspaces(t *testing.T, e *env, tok string) (own []string, rooms []roomWS) {
	t.Helper()
	code, _, body := e.do(t, "GET", apiPrefix+"/snapshot", tok, "")
	if code != 200 {
		t.Fatalf("snapshot = %d %s", code, body)
	}
	var env struct {
		Details struct {
			Workspaces     []Workspace `json:"workspaces"`
			RoomWorkspaces []roomWS    `json:"roomWorkspaces"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatal(err)
	}
	for _, w := range env.Details.Workspaces {
		own = append(own, w.Name)
	}
	return own, env.Details.RoomWorkspaces
}

// The new-session form reads the snapshot. The root admin's own service may
// have no workspace at all (example-aiagent-host: "0 workspace(s)"), so the form said
// "No workspace configured" although every room has one: an admin (root or
// admin-duty) is given the rooms' workspaces to open a session in, each
// named by its room. A plain user is never given another room's.
func TestSnapshotGivesAdminsEveryRoomsWorkspaces(t *testing.T) {
	e, root, boss, vibe, _, _ := roomAdminEnv(t)
	usableRooms(t, e)

	_, rooms := snapRoomWorkspaces(t, e, root)
	want := map[string]bool{"boss/boss": true, "vibe/vibe": true}
	if len(rooms) != len(want) {
		t.Fatalf("root's room workspaces = %+v", rooms)
	}
	for _, w := range rooms {
		if !want[w.Room+"/"+w.Name] || !w.DirExists || w.Dir != "/home/"+w.Room+"/work" {
			t.Fatalf("root's room workspaces = %+v", rooms)
		}
	}

	// admin-duty: its own room's are its workspaces; the other rooms' beside
	own, rooms := snapRoomWorkspaces(t, e, boss)
	if len(own) != 1 || own[0] != "boss" {
		t.Fatalf("boss's own workspaces = %v", own)
	}
	if len(rooms) != 1 || rooms[0].Room != "vibe" || rooms[0].Name != "vibe" {
		t.Fatalf("boss's room workspaces = %+v", rooms)
	}

	// a plain user: its own room only
	if own, rooms := snapRoomWorkspaces(t, e, vibe); len(rooms) != 0 || len(own) != 1 || own[0] != "vibe" {
		t.Fatalf("user sees %v + %+v", own, rooms)
	}
}

// The admin opens the session in the room the workspace belongs to.
func TestAdminOpensASessionInARoomsWorkspace(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	log := usableRooms(t, e)
	next(e)
	code, _ := e.doAs(t, "POST", apiPrefix+"/sessions", root, `{"workspace":"vibe","provider":"claude"}`, map[string]string{AsHeader: "vibe", "Content-Type": "application/json"})
	if code != 200 || !contains(log.saw("vibe"), "POST /sessions as=") {
		t.Fatalf("new session in vibe = %d, vibe saw %v", code, log.saw("vibe"))
	}
}
