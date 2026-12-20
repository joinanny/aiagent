package world

import (
	"os"
	"strings"
	"testing"
)

// H2.1: admin viewing a room (X-Aiagent-As) -> the confirm body goes to that room's instance.
func TestReview_H2_1_ConfirmWithAsHeaderIsForwardedToTheRoom(t *testing.T) {
	e, root, _, _, _, _ := roomAdminEnv(t)
	log := homeRooms(t, e)
	e.svc.RelayPairing = &fakeRelayPairing{}
	if localPath("/connect/pair/confirm") {
		t.Log("localPath includes confirm")
	}
	code, _ := e.doAs(t, "POST", apiPrefix+"/connect/pair/confirm", root, `{"sas":"123456"}`, map[string]string{AsHeader: "vibe"})
	_ = code
	if saw := log.saw("vibe"); len(saw) != 0 {
		t.Fatalf("the room instance 'vibe' was sent %v (body carries the SAS); local answer expected", saw)
	}
}

// M3a (world side): an HTTP redeem and a cancel both withdraw the offer; L3: the confirm leaves an audit line
// without the digits.
func TestReview_M3_RedeemAndCancelWithdrawTheOffer(t *testing.T) {
	e := newEnv(t)
	f := &fakeRelayPairing{}
	e.svc.RelayPairing = f
	admin, _ := e.store.Enable("test")
	d1, t1 := issuePair(t, e, admin)
	if code, _, _ := redeem(t, e, t1, ""); code != 200 {
		t.Fatalf("redeem %d", code)
	}
	d2, _ := issuePair(t, e, admin)
	if c, _, _ := pairCall(t, e, "/aiagent/api/connect/pair/cancel", admin, `{"id":"`+d2.ID+`"}`, ""); c != 200 {
		t.Fatalf("cancel %d", c)
	}
	if len(f.withdrawn) != 2 || f.withdrawn[0] != d1.ID || f.withdrawn[1] != d2.ID {
		t.Fatalf("withdrawn = %v, want %s then %s", f.withdrawn, d1.ID, d2.ID)
	}
	// a failed redeem or another token's cancel withdraws nothing
	_, user, _ := e.store.AddUser("nok", "")
	d3, _ := issuePair(t, e, admin)
	pairCall(t, e, "/aiagent/api/connect/pair/cancel", user, `{"id":"`+d3.ID+`"}`, "")
	if len(f.withdrawn) != 2 {
		t.Fatalf("a foreign cancel withdrew: %v", f.withdrawn)
	}
}

func TestReview_L3_ConfirmIsAudited(t *testing.T) {
	e := newEnv(t)
	e.svc.RelayPairing = &fakeRelayPairing{}
	admin, _ := e.store.Enable("test")
	pairCall(t, e, "/aiagent/api/connect/pair/confirm", admin, `{"sas":"482915"}`, "")
	b, err := os.ReadFile(e.auditFP)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "aiagent.pairConfirm") || strings.Contains(string(b), "482915") {
		t.Fatalf("audit: %s", b)
	}
}
