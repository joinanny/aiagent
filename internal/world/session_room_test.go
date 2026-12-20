package world

import "testing"

// The main collector reads every /home/<user> too, so a room's Codex session
// reaches the admin's list with Owner = the room but RepoID = its project (not
// the room). The web must still send that session's Codex model change to the
// room: Room names it, whatever the repo is called.
func TestMarkRolesNamesTheRoomOfASessionInAnotherHome(t *testing.T) {
	e, _, _ := osUserEnv(t)
	own := e.svc.Collector.serviceHome()
	ss := []Session{
		{SessionID: "own-1", Owner: e.svc.ownRoom(), RepoID: "proj", home: own},
		{SessionID: "room-1", Owner: "vibe-a", RepoID: "proj", home: "/home/vibe-a"},
		{SessionID: "mate-1", Owner: "vibe-b", RepoID: "vibe-b"}, // teammates(): no home after JSON
	}
	e.svc.markRoles(ss)
	got := []string{ss[0].Room, ss[1].Room, ss[2].Room}
	if want := []string{"", "vibe-a", "vibe-b"}; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("rooms = %v, want %v", got, want)
	}
}

// Without --os-users there are no rooms to forward to.
func TestMarkRolesNoRoomWithoutOSUsers(t *testing.T) {
	e := newEnv(t)
	ss := []Session{{SessionID: "room-1", Owner: "vibe-a", RepoID: "proj", home: "/home/vibe-a"}}
	e.svc.markRoles(ss)
	if ss[0].Room != "" {
		t.Fatalf("room = %q without os users", ss[0].Room)
	}
}
