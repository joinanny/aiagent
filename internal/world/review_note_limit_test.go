package world

import (
	"context"
	"strings"
	"testing"
)

// Owner, 2026-12-15: a long Thai review note was refused with "หมายเหตุยาวเกินไป".
// The limit is 4000 CHARACTERS, but the code counted BYTES, and a Thai letter is
// three bytes, so a note over about 1300 Thai characters was refused.
func TestReviewNoteLimitCountsCharactersNotBytes(t *testing.T) {
	e := newEnv(t)
	now := e.now
	fixedUsageClock(t, now)
	queued := func(context.Context, *Review, string) (ReviewSent, error) {
		return ReviewSent{Via: "queued", Queued: true}, nil
	}
	mk := func(title string) string {
		r, err := FileReview(e.home, title, "", "s1", "claudeCode", "", nil, []byte("<h2>a</h2><p>x</p>"), now)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	thai := strings.Repeat("ก", 2000) // 2000 characters, 6000 bytes
	if _, _, err := e.col.DecideReview(t.Context(), mk("one"), "revise", thai, nil, queued); err != nil {
		t.Fatalf("a whole-page note of 2000 Thai characters was refused: %v", err)
	}
	items := []ReviewItem{{Title: "a", Verdict: "revise", Note: strings.Repeat("ก", 2000)}}
	if _, _, err := e.col.DecideReview(t.Context(), mk("two"), "", "", items, queued); err != nil {
		t.Fatalf("a section note of 2000 Thai characters was refused: %v", err)
	}
	over := strings.Repeat("ก", 4001)
	if _, _, err := e.col.DecideReview(t.Context(), mk("three"), "revise", over, nil, queued); err == nil {
		t.Fatalf("a note of 4001 characters was accepted, want AIAGENT_NOTE_TOO_LONG")
	}
	items[0].Note = over
	if _, _, err := e.col.DecideReview(t.Context(), mk("four"), "", "", items, queued); err == nil {
		t.Fatalf("a section note of 4001 characters was accepted, want AIAGENT_NOTE_TOO_LONG")
	}
}
