package world

import (
	"encoding/json"
	"strings"
	"testing"
)

func noticeText(t *testing.T, posted string) (path, message string) {
	t.Helper()
	path, body, _ := strings.Cut(posted, " ")
	var m struct{ Message, SendID string }
	if err := json.Unmarshal([]byte(body), &m); err != nil || m.SendID == "" {
		t.Fatalf("posted %q: %v", posted, err)
	}
	return path, m.Message
}

// The room hears how its request ended, once, in fixed words and checked
// values only.
func TestTheRoomIsToldHowItsRequestEnded(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*testing.T, *env, AdminAction)
		want []string
		not  []string
	}{
		"done": {func(t *testing.T, e *env, a AdminAction) {
			if _, err := e.svc.actions.move(a.ID, actionDone, []string{actionSent}, func(r *AdminAction) {
				r.MRIID, r.MergeCommit, r.UAT = 7, strings.Repeat("c", 40), "pending"
			}); err != nil {
				t.Fatal(err)
			}
		}, []string{noticeDone, "repo: aiagent", "branch: feat/x", "MR: !7", "merge commit: " + strings.Repeat("c", 40), "UAT: pending"}, []string{"team/aiagent", "/home/"}},
		"failed": {func(t *testing.T, e *env, a AdminAction) {
			if _, err := e.svc.actions.move(a.ID, actionFailed, []string{actionSent}, func(r *AdminAction) { r.FailCode = "pipeline" }); err != nil {
				t.Fatal(err)
			}
		}, []string{noticeFailed, "repo: aiagent", "branch: feat/x"}, []string{"MR:", "UAT"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, a, room := sendEnv(t)
			dispatch(e)
			c.end(t, e, a)
			dispatch(e)
			dispatch(e)
			if len(room.messages) != 1 {
				t.Fatalf("told %d times: %q", len(room.messages), room.messages)
			}
			path, msg := noticeText(t, room.messages[0])
			if path != apiPrefix+"/sessions/s1/message" {
				t.Errorf("path %q", path)
			}
			for _, want := range append(c.want, "review: "+a.ReviewID) {
				if !strings.Contains(msg, want) {
					t.Errorf("missing %q in:\n%s", want, msg)
				}
			}
			for _, not := range c.not {
				if strings.Contains(msg, not) {
					t.Errorf("has %q in:\n%s", not, msg)
				}
			}
			if actionByID(t, e, a.ID).RoomNotifiedAt == nil {
				t.Error("not marked")
			}
		})
	}
}

func TestARejectionIsToldWithoutItsReason(t *testing.T) {
	e, _, room := sendEnv(t)
	b := mustAdd(t, e.svc.actions, actionRequest("room-a", 2, "feat/y"))
	if _, err := e.svc.actions.reject(b.ID, "a private remark", "admin"); err != nil {
		t.Fatal(err)
	}
	e.runner.relayBusy = true // the first, approved one stays where it is
	dispatch(e)
	if len(room.messages) != 1 {
		t.Fatalf("told %q", room.messages)
	}
	_, msg := noticeText(t, room.messages[0])
	if !strings.Contains(msg, noticeRejected) || !strings.Contains(msg, "branch: feat/y") || strings.Contains(msg, "private") {
		t.Fatalf("msg:\n%s", msg)
	}
}

// A notice that certainly did not arrive is tried again; one that may have is
// not; a send that only the service failed is the admin's to retry, not news.
func TestNoticeIsRetriedOnlyWhenNothingArrived(t *testing.T) {
	e, a, room := sendEnv(t)
	dispatch(e)
	if _, err := e.svc.actions.move(a.ID, actionFailed, []string{actionSent}, func(r *AdminAction) { r.FailCode = failSendUncertain }); err != nil {
		t.Fatal(err)
	}
	dispatch(e)
	if len(room.messages) != 0 {
		t.Fatalf("told of a send problem: %q", room.messages)
	}
	if err := e.svc.actions.edit(a.ID, func(r *AdminAction) { r.FailCode = "merge" }); err != nil {
		t.Fatal(err)
	}
	room.refuse = "AIAGENT_SLOW_DOWN"
	dispatch(e)
	if actionByID(t, e, a.ID).RoomNotifiedAt != nil {
		t.Fatal("marked told although refused before typing")
	}
	room.refuse = ""
	dispatch(e)
	if len(room.messages) != 1 {
		t.Fatalf("told %d", len(room.messages))
	}
	// an answer that says nothing about what was typed
	if err := e.svc.actions.edit(a.ID, func(r *AdminAction) { r.RoomNotifiedAt = nil }); err != nil {
		t.Fatal(err)
	}
	room.refuse = "AIAGENT_RELAY_FAILED"
	dispatch(e)
	room.refuse = ""
	dispatch(e)
	if len(room.messages) != 1 || actionByID(t, e, a.ID).RoomNotifiedAt == nil {
		t.Fatalf("told %d", len(room.messages))
	}
}
