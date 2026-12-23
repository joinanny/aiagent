package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// What a room asks the admin to do next (a merge request) is shown to the
// admin with its buttons, and to the room's user read only.
func TestAdminActionButtonsFollowStatusAndRole(t *testing.T) {
	var got []string
	runChipJSWith(t, "", []string{"adminActionButtons"}, `console.log(JSON.stringify(
	  ['pending', 'approved', 'sent', 'doing', 'done', 'failed', 'rejected', 'superseded'].map(status => adminActionButtons({ status }, false).join(','))
	    .concat(adminActionButtons({ status: 'pending' }, true).join(','))))`, &got)
	want := []string{"approve,reject", "close", "retry,close", "retry,close", "", "retry,close", "", "", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("adminActionButtons = %q, want %q", got, want)
	}
}

// A closed or finished request leaves the admin's list at once (it stays on its
// review); a room's user still sees how the last ones ended.
func TestOnlyOpenRequestsStayInTheAdminsList(t *testing.T) {
	var got []string
	runChipJSWith(t, "", []string{"shownRequests"}, `const all = ['pending', 'approved', 'sent', 'doing', 'failed', 'done', 'rejected', 'superseded', 'done'].map(status => ({ status }))
	console.log(JSON.stringify([false, true].map(user => shownRequests(all, user).map(a => a.status).join(','))))`, &got)
	if want := "pending,approved,sent,doing,failed|pending,approved,sent,doing,failed,done,rejected,superseded"; strings.Join(got, "|") != want {
		t.Errorf("shownRequests = %q, want %q", strings.Join(got, "|"), want)
	}
}

func TestAdminActionWiringInTheApp(t *testing.T) {
	app := readWebFile(t, "app.js")
	dlg := jsFunc(t, app, "openReview")
	// what the page showed goes with both ways of answering
	if n := strings.Count(dlg, "expectCommit: shownCommit"); n != 2 {
		t.Errorf("openReview sends expectCommit %d times, want 2", n)
	}
	for _, want := range []string{"shownCommit", "adminActionCard(", "decisionNote("} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview is missing %q", want)
		}
	}
	card := jsFunc(t, app, "adminActionCard")
	for _, want := range []string{"adminActionButtons(", "a.commit", "/approve", "/reject", "/retry", "confirmBox("} {
		if !strings.Contains(card, want) {
			t.Errorf("adminActionCard is missing %q", want)
		}
	}
	for _, want := range []string{"act('/admin-actions', { reviewId: r.id, commit: shownCommit }", "askMerge,\n    handOver"} {
		if !strings.Contains(dlg, want) {
			t.Errorf("openReview is missing %q", want)
		}
	}
	if !strings.Contains(card, "uat: uat.checked") {
		t.Error("the UAT choice is not sent")
	}
	if p := jsFunc(t, app, "takerPicker"); !strings.Contains(jsFunc(t, app, "reviewList"), "takerPicker(actions)") || !strings.Contains(p, "act('/admin-actions/session', { sessionId: sel.value }") {
		t.Error("nothing lets the admin choose among several pinned sessions")
	}
	if !strings.Contains(jsFunc(t, app, "reviewList"), "adminActionCard(") {
		t.Error("the review list shows the requests")
	}
	for _, fn := range []string{"reloadReviews", "poll"} {
		if !strings.Contains(jsFunc(t, app, fn), "loadAdminActions()") {
			t.Errorf("%s does not read the requests", fn)
		}
	}
}

func TestAdminActionWordsAreTranslated(t *testing.T) {
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for _, key := range []string{
			"คำขอให้ admin ทำต่อ", "อนุมัติ MR", "ไม่อนุมัติ", "เหตุผลที่ไม่อนุมัติ", "รออนุมัติ MR", "อนุมัติแล้ว รอส่งให้ admin",
			"ส่งให้ session admin แล้ว", "ไม่อนุมัติแล้ว", "สร้างรายการรออนุมัติ MR แล้ว", "review ผ่านแล้ว แต่ไม่มีรายการ MR: ", "ส่งคำสั่งอีกครั้ง?", "admin กำลังทำ", "ปิดรายการ", "เหตุผลที่ปิดรายการ", "ขอ MR ของงานที่ผ่านแล้ว", "สร้างรายการขอ MR", "หลัง merge ให้ deploy ขึ้น UAT ด้วย", "หน้านี้ยังไม่ผ่านการตรวจ", "กำลังส่งให้ session admin อยู่ รอสักครู่",
			// the server's reasons, translated whole (serverText)
			"อ่านหน้าตรวจจากห้องไม่ได้", "หน้านี้ถูกตอบไปก่อนแล้ว", "หน้านี้ไม่ได้ผูกกับ commit (agent ส่งโดยไม่มี --repo)",
			"commit บนจอไม่ตรงกับของหน้าตรวจ", "repo นี้ไม่อยู่ในรายการที่อนุญาตให้ห้องนี้ merge (merge-repos.json)",
			"branch ต้องขึ้นต้นด้วย feat/ fix/ chore/ hotfix/ refactor/ docs/ และยาวไม่เกิน 80 ตัว", "ห้องนี้มีรายการรออนุมัติเต็มแล้ว (20) ให้อนุมัติหรือปฏิเสธของเดิมก่อน",
		} {
			if !strings.Contains(src, "'"+key+"': ") {
				t.Errorf("%s has no translation for %q", f, key)
			}
		}
	}
}

// Every Thai text the server can answer with here has a translation, whole or
// as a part (serverText).
func TestAdminActionServerTextsAreTranslated(t *testing.T) {
	lit := regexp.MustCompile(`"([^"\n]*[\x{0E00}-\x{0E7F}][^"\n]*)"`)
	files, err := filepath.Glob("../internal/world/admin_action*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	var dicts []string
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		dicts = append(dicts, readWebFile(t, f))
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range lit.FindAllStringSubmatch(string(b), -1) {
			for i, d := range dicts {
				if !strings.Contains(d, "'"+m[1]) {
					t.Errorf("%s: %q is not in dictionary %d", filepath.Base(f), m[1], i)
				}
			}
		}
	}
}
