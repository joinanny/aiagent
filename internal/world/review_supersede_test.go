package world

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func fileRound(t *testing.T, e *env, title, sid, branch string, link ReviewLink, at time.Time) *Review {
	t.Helper()
	var code *ReviewCode
	if branch != "" {
		if err := os.MkdirAll(e.home+"/work/app", 0o755); err != nil {
			t.Fatal(err)
		}
		code = &ReviewCode{Repo: e.home + "/work/app", Branch: branch, Commit: strings.Repeat("a", 40), Base: strings.Repeat("b", 40)}
	}
	r, err := FileReviewLinked(e.home, title, "", sid, "claudeCode", e.home, code, link, []byte("<h2>ข้อ 1</h2>"), at)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reviewByID(t *testing.T, e *env, id string) Review {
	t.Helper()
	for _, r := range e.col.Reviews() {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("review %s is not listed", id)
	return Review{}
}

// The owner's case (2026-12-09): several rounds of the same work each left an
// open page. A new page for the same session, repo and branch replaces the
// open ones, so one page is pending and the earlier ones stay readable.
func TestANewReviewOfTheSameWorkReplacesTheOpenOnes(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	t0 := e.now.Add(-3 * time.Hour)
	r1 := fileRound(t, e, "รอบ 1", "sess-1", "feat/x", ReviewLink{}, t0)
	r2 := fileRound(t, e, "รอบ 2", "sess-1", "feat/x", ReviewLink{}, t0.Add(time.Hour))
	other := fileRound(t, e, "งานอื่น", "sess-1", "feat/y", ReviewLink{}, t0.Add(90*time.Minute))
	r3 := fileRound(t, e, "รอบ 3", "sess-1", "feat/x", ReviewLink{}, t0.Add(2*time.Hour))

	for _, old := range []*Review{r1, r2} {
		got := reviewByID(t, e, old.ID)
		if got.Status != "superseded" || got.SupersededBy != r3.ID {
			t.Fatalf("%s: status %q supersededBy %q, want superseded by %s", old.Title, got.Status, got.SupersededBy, r3.ID)
		}
	}
	if got := reviewByID(t, e, other.ID); got.Status != "open" || got.SupersededBy != "" {
		t.Fatalf("another branch's page was replaced: %+v", got)
	}
	got := reviewByID(t, e, r3.ID)
	if got.Status != "open" || strings.Join(got.Supersedes, ",") != r1.ID+","+r2.ID {
		t.Fatalf("new page: status %q supersedes %v", got.Status, got.Supersedes)
	}
	// only the new page and the other work's wait for the owner
	var pending []string
	for _, it := range pushItems(Snapshot{}, e.col.Reviews()) {
		pending = append(pending, it.Ref)
	}
	if len(pending) != 2 {
		t.Fatalf("pending pushes %v, want the new page and the other branch's", pending)
	}
	// a replaced page is still readable, and cannot be answered
	if _, err := e.col.ReviewPage(r1.ID); err != nil {
		t.Fatalf("replaced page is gone: %v", err)
	}
	_, _, err := e.col.DecideReview(context.Background(), r1.ID, "approve", "", nil, func(context.Context, *Review, string) (ReviewSent, error) {
		t.Fatal("an answer to a replaced page was sent")
		return ReviewSent{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), r3.ID) {
		t.Fatalf("answering a replaced page: %v, want a refusal naming %s", err, r3.ID)
	}
}

// What the owner asked in an earlier round is carried to the new page: each
// needs-fix item and note of the rounds it replaces.
func TestANewReviewCarriesWhatEarlierRoundsAskedToFix(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	t0 := e.now.Add(-2 * time.Hour)
	r1 := fileRound(t, e, "รอบ 1", "sess-1", "feat/x", ReviewLink{}, t0)
	items := []ReviewItem{{Title: "หน้าแรก", Verdict: "approve"}, {Title: "ปุ่มส่ง", Verdict: "revise", Note: "ปุ่มเล็กไป"}}
	if _, _, err := e.col.DecideReview(context.Background(), r1.ID, "", "ดูสีด้วย", items, nil); err != nil {
		t.Fatal(err)
	}
	r2 := fileRound(t, e, "รอบ 2", "sess-1", "feat/x", ReviewLink{}, t0.Add(time.Hour))

	old := reviewByID(t, e, r1.ID)
	if old.Status != "revise" || old.SupersededBy != r2.ID {
		t.Fatalf("answered round: status %q supersededBy %q", old.Status, old.SupersededBy)
	}
	got := reviewByID(t, e, r2.ID)
	if len(got.Supersedes) != 1 || got.Supersedes[0] != r1.ID {
		t.Fatalf("supersedes %v", got.Supersedes)
	}
	want := []ReviewCarried{
		{ReviewID: r1.ID, ReviewTitle: "รอบ 1", Item: "ปุ่มส่ง", Note: "ปุ่มเล็กไป"},
		{ReviewID: r1.ID, ReviewTitle: "รอบ 1", Note: "ดูสีด้วย"},
	}
	a, _ := json.Marshal(got.Carried)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("carried\n got %s\nwant %s", a, b)
	}
	// a third round keeps the list: nothing asked is lost along the chain
	r3 := fileRound(t, e, "รอบ 3", "sess-1", "feat/x", ReviewLink{}, t0.Add(90*time.Minute))
	got = reviewByID(t, e, r3.ID)
	if strings.Join(got.Supersedes, ",") != r1.ID+","+r2.ID || len(got.Carried) != 2 {
		t.Fatalf("third round: supersedes %v carried %+v", got.Supersedes, got.Carried)
	}
	if old := reviewByID(t, e, r1.ID); old.SupersededBy != r3.ID {
		t.Fatalf("first round links to %s, want the newest %s", old.SupersededBy, r3.ID)
	}
}

// An approved page ends its work: a later page starts a new count.
func TestAnApprovedReviewIsNotReplaced(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	t0 := e.now.Add(-2 * time.Hour)
	r1 := fileRound(t, e, "รอบ 1", "sess-1", "feat/x", ReviewLink{}, t0)
	if _, _, err := e.col.DecideReview(context.Background(), r1.ID, "approve", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	r2 := fileRound(t, e, "งานถัดไป", "sess-1", "feat/x", ReviewLink{}, t0.Add(time.Hour))
	if got := reviewByID(t, e, r1.ID); got.Status != "approved" || got.SupersededBy != "" {
		t.Fatalf("approved page: %+v", got)
	}
	if got := reviewByID(t, e, r2.ID); len(got.Supersedes) != 0 {
		t.Fatalf("supersedes %v", got.Supersedes)
	}
}

// --new keeps the earlier pages open; --replaces names one that the session,
// repo and branch would not match; a page with no repo replaces nothing.
func TestReviewReplacesAndNew(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	t0 := e.now.Add(-3 * time.Hour)
	r1 := fileRound(t, e, "รอบ 1", "sess-1", "feat/x", ReviewLink{}, t0)
	r2 := fileRound(t, e, "แยก", "sess-1", "feat/x", ReviewLink{New: true}, t0.Add(time.Hour))
	if got := reviewByID(t, e, r1.ID); got.Status != "open" {
		t.Fatalf("--new replaced the earlier page: %+v", got)
	}
	bare1 := fileRound(t, e, "ไม่มี repo 1", "sess-2", "", ReviewLink{}, t0.Add(61*time.Minute))
	bare2 := fileRound(t, e, "ไม่มี repo 2", "sess-2", "", ReviewLink{}, t0.Add(62*time.Minute))
	if got := reviewByID(t, e, bare1.ID); got.Status != "open" {
		t.Fatalf("a page with no repo was replaced: %+v", got)
	}
	r3 := fileRound(t, e, "รวม", "sess-9", "feat/z", ReviewLink{Replaces: []string{bare2.ID, "r20260101-000000-deadbeef", "../x"}}, t0.Add(2*time.Hour))
	if got := reviewByID(t, e, bare2.ID); got.Status != "superseded" || got.SupersededBy != r3.ID {
		t.Fatalf("--replaces: %+v", got)
	}
	for _, id := range []string{r1.ID, r2.ID, bare1.ID} {
		if got := reviewByID(t, e, id); got.Status != "open" {
			t.Fatalf("%s was replaced by a page that did not name it", got.Title)
		}
	}
	// the replaced state survives the page that replaced it being answered
	if _, _, err := e.col.DecideReview(context.Background(), r3.ID, "approve", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := reviewByID(t, e, bare2.ID); got.Status != "superseded" {
		t.Fatalf("replaced page came back: %+v", got)
	}
}

// The room's service files what `aiagent review` spooled, flags included.
func TestSpooledReviewKeepsReplacesAndNew(t *testing.T) {
	e := newEnv(t)
	b, _ := json.Marshal(SpoolRequest{Title: "x", Page: []byte("<h2>a</h2>"), New: true, Replaces: []string{"r20260101-000000-deadbeef"}})
	r, err := fileSpooledReview(e.home, b, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !r.New || len(r.Replaces) != 1 {
		t.Fatalf("flags lost: %+v", r)
	}
}

// What replaced a page is the service's to say: a page's own file (the
// agent's) cannot claim rounds, a carried list or a replacement.
func TestAReviewFileCannotClaimItsOwnLinks(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now()
	r := fileRound(t, e, "รอบ 1", "sess-1", "feat/x", ReviewLink{}, e.now.Add(-time.Hour))
	r.SupersededBy = "r20260101-000000-deadbeef"
	r.Supersedes = []string{"r20260101-000000-deadbeef"}
	r.Carried = []ReviewCarried{{ReviewID: r.ID, Note: "made up"}}
	if err := writeReviewMeta(e.home, r); err != nil {
		t.Fatal(err)
	}
	if got := reviewByID(t, e, r.ID); got.Status != "open" || got.SupersededBy != "" || got.Supersedes != nil || got.Carried != nil {
		t.Fatalf("links taken from the page's file: %+v", got)
	}
}
