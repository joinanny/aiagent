package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readOnlyReviews makes the home's review folder what the admin service sees
// under packaging/aiagent@.service (ReadOnlyPaths=~/.claude): it can read the
// pages agents filed there but write nothing into it.
func readOnlyReviews(t *testing.T, home string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(home, ".claude", reviewDir)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func pageMeta(t *testing.T, home, id string) Review {
	t.Helper()
	b, err := os.ReadFile(reviewPath(home, id, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	var r Review
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// The owner's case on example-aiagent-host-2: "Send to the agent" failed with "internal
// error — the review is still open" because the service tried to rewrite the
// page's own file in a folder its unit keeps read-only. The answer is sent,
// recorded in the service's own state, and shown as answered.
func TestReviewSendWorksWhenTheReviewsFolderIsReadOnly(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	readOnlyReviews(t, e.home)

	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 200 {
		t.Fatalf("send with a read-only review folder: %d %v", code, m)
	}
	reply := m["details"].(map[string]any)["reply"].(string)
	if timesTyped(e, reply) != 1 {
		t.Fatal("the answer was not typed into the session")
	}
	got := e.col.Reviews()[0]
	if got.Status != "revise" || got.SentAt == nil || got.DecidedAt == nil || !strings.Contains(got.SentVia, "relay") || got.Reply != reply {
		t.Fatalf("review not shown as answered: %+v", got)
	}
	// the agent's page is untouched; the answer lives in the state dir, 0600
	if p := pageMeta(t, e.home, r.ID); p.Status != "open" {
		t.Fatalf("the page's own file was changed: %+v", p)
	}
	st := filepath.Join(e.store.dir, reviewStateDir, r.ID+".json")
	fi, err := os.Stat(st)
	if err != nil {
		t.Fatalf("no service-side record: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %v, want 0600", fi.Mode().Perm())
	}
	// pressing again never types the answer a second time
	nextWrite(e)
	code, m, _ = e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	if code != 409 || timesTyped(e, reply) != 1 {
		t.Fatalf("second press = %d %v, typed %d times", code, m, timesTyped(e, reply))
	}
}

// Reviews answered before this change carry the answer in their own file and
// have no record in the state dir: they still show it.
func TestAReviewAnsweredInItsOwnFileStillShowsIt(t *testing.T) {
	e := newEnv(t)
	r := reviewFor(t, e, workingJob, "claudeCode")
	at := e.now.Add(-time.Hour)
	r.Status, r.Note, r.DecidedAt = "approved", "ดีแล้ว", &at
	if err := writeReviewMeta(e.home, r); err != nil {
		t.Fatal(err)
	}
	readOnlyReviews(t, e.home)
	got := e.col.Reviews()[0]
	if got.Status != "approved" || got.Note != "ดีแล้ว" || got.DecidedAt == nil {
		t.Fatalf("an answer kept in the page's file is lost: %+v", got)
	}
}

// Nowhere to keep the answer: it is not typed into the session (it would be
// typed again on the next press), and the error says why in Thai, never a
// bare "internal error".
func TestAReviewAnswerThatCannotBeKeptSaysWhyAndIsNotSent(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	readOnlyReviews(t, e.home)
	// the state dir cannot hold the folder: a file sits where it would go
	writeFile(t, filepath.Join(e.store.dir, reviewStateDir), "x")

	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	msg, _ := m["message"].(string)
	if code == 200 || m["code"] == "AIAGENT_INTERNAL" || !strings.HasPrefix(msg, "บันทึกผลรีวิวไม่ได้: ") {
		t.Fatalf("send = %d %v, want the reason in Thai", code, m)
	}
	if n := len(typedTexts(e)); n != 0 {
		t.Fatalf("typed %d answers that could not be recorded", n)
	}
	if got := e.col.Reviews()[0]; got.Status != "open" {
		t.Fatalf("review = %+v, want still open", got)
	}
}

// Typed, then the record failed: the error says it was sent, with its own
// code, so the page does not offer to send it again.
func TestAReviewAnswerSentButNotRecordedSaysItWasSent(t *testing.T) {
	e := workingJobEnv(t)
	tok, _ := e.store.Enable("test")
	r := reviewFor(t, e, workingJob, "claudeCode")
	readOnlyReviews(t, e.home)
	dir := filepath.Join(e.store.dir, reviewStateDir)
	if err := os.MkdirAll(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(dir, 0o555)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	code, m, _ := e.do(t, "POST", "/aiagent/api/reviews/"+r.ID+"/decision", tok, oneItem)
	msg, _ := m["message"].(string)
	if code == 200 || m["code"] != reviewSentUnsavedCode || !strings.HasPrefix(msg, "ส่งให้ agent แล้ว แต่บันทึกผลรีวิวไม่ได้: ") {
		t.Fatalf("send = %d %v", code, m)
	}
	if n := len(typedTexts(e)); n != 1 {
		t.Fatalf("typed %d times, want 1", n)
	}
}

// A queued answer the outbox later refused opens the review again, and an
// unconfirmed one can be sent again, with the folder read-only.
func TestReopenAndResendWorkWhenTheReviewsFolderIsReadOnly(t *testing.T) {
	e := newEnv(t)
	e.col.StateDir = e.store.dir
	r := reviewFor(t, e, workingJob, "claudeCode")
	readOnlyReviews(t, e.home)
	ctx := context.Background()
	queued := func(context.Context, *Review, string) (ReviewSent, error) {
		return ReviewSent{Via: "queued", Queued: true}, nil
	}
	if _, _, err := e.col.DecideReview(ctx, r.ID, "approve", "", nil, queued); err != nil {
		t.Fatalf("decide: %v", err)
	}
	if got := e.col.Reviews()[0]; got.Status != "approved" || got.SentVia != "queued" {
		t.Fatalf("after decide: %+v", got)
	}
	e.col.reopenReview(r.ID)
	if got := e.col.Reviews()[0]; got.Status != "open" || got.DecidedAt != nil || got.SentAt != nil {
		t.Fatalf("after reopen: %+v", got)
	}
	unconfirmed := func(context.Context, *Review, string) (ReviewSent, error) {
		return ReviewSent{Via: "relay aiagent-cccc3333", Delivery: DeliveryUnknown}, nil
	}
	if _, _, err := e.col.DecideReview(ctx, r.ID, "approve", "", nil, unconfirmed); err != nil {
		t.Fatalf("decide again: %v", err)
	}
	acked := func(context.Context, *Review, string) (ReviewSent, error) {
		return ReviewSent{Via: "relay aiagent-cccc3333", Delivery: DeliveryAcked}, nil
	}
	if _, _, err := e.col.ResendReview(ctx, r.ID, acked); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if got := e.col.Reviews()[0]; got.Status != "approved" || got.Delivery != DeliveryAcked {
		t.Fatalf("after resend: %+v", got)
	}
}

// An answered review past its keep time is hidden even when its page cannot
// be removed, and does not come back as open; once it can be removed, its
// record goes with it.
func TestAnOldAnsweredReviewStaysGoneWhenItsPageCannotBeRemoved(t *testing.T) {
	e := newEnv(t)
	e.col.StateDir = e.store.dir
	r := reviewFor(t, e, workingJob, "claudeCode")
	readOnlyReviews(t, e.home)
	if _, _, err := e.col.DecideReview(context.Background(), r.ID, "approve", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(reviewKeep + time.Hour)
	for i := 0; i < 2; i++ {
		if got := e.col.Reviews(); len(got) != 0 {
			t.Fatalf("pass %d: an expired review is listed: %+v", i, got)
		}
	}
	st := filepath.Join(e.store.dir, reviewStateDir, r.ID+".json")
	if _, err := os.Stat(st); err != nil {
		t.Fatalf("the record went while the page stayed: %v", err)
	}
	_ = os.Chmod(filepath.Join(e.home, ".claude", reviewDir), 0o755)
	_ = e.col.Reviews()
	if _, err := os.Stat(reviewPath(e.home, r.ID, ".json")); !os.IsNotExist(err) {
		t.Fatalf("page not pruned: %v", err)
	}
	if _, err := os.Stat(st); !os.IsNotExist(err) {
		t.Fatalf("record not pruned with its page: %v", err)
	}
}
