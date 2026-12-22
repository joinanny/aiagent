package world

import (
	"context"
	"strings"
	"testing"
)

// A request waiting for approval is pushed to admins, under the review kind
// the phone app already opens, with nothing the room wrote but the branch.
func TestPendingAdminActionIsPushedToAdminsOnly(t *testing.T) {
	e, _, userA, a, b := pendingActions(t)
	if _, err := e.svc.actions.reject(b.ID, "no", "admin"); err != nil {
		t.Fatal(err)
	}
	items := func(id Identity) []PushItem {
		t.Helper()
		all, err := e.svc.defaultPushSource(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		var out []PushItem
		for _, it := range all {
			if strings.HasPrefix(it.Key, "aa|") {
				out = append(out, it)
			}
		}
		return out
	}
	got := items(Identity{Role: RoleAdmin})
	if len(got) != 1 {
		t.Fatalf("admin = %+v", got)
	}
	it := got[0]
	if it.Kind != "review" || it.Key != "aa|"+a.ID || it.Ref != a.ReviewID || it.Name != "room-a" || it.Text != "รออนุมัติ MR: aiagent feat/a" {
		t.Fatalf("item = %+v", it)
	}
	user, _ := e.store.Identify(userA)
	if got := items(user); len(got) != 0 {
		t.Fatalf("user = %+v", got)
	}
}
