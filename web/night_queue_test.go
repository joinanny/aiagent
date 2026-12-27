package web

import (
	"regexp"
	"strings"
	"testing"
)

// The night queue card sits on the Job tab, only for the
// admin, and every word on it is in every language once.
func TestTheNightQueueCardIsTranslatedAndTheAdminsOwn(t *testing.T) {
	app := readWebFile(t, "app.js")
	card := jsFunc(t, app, "nightQueueCard")
	if !strings.Contains(card, "!q || isUser() || st.as") {
		t.Error("the card must not show to a user or while viewing a room")
	}
	// Owner, 2026-12-27: the queue is work to hand out, so it sits on the Job
	// tab above the task board, not among the pages waiting for review.
	if strings.Contains(jsFunc(t, app, "reviewList"), "nightQueueCard") {
		t.Error("the card is still in the Review list")
	}
	jobs := jsFunc(t, app, "renderTasks")
	if n := strings.Count(jobs, "nightQueueCard()"); n != 2 {
		t.Errorf("the Job tab draws the card %d times, want once with the task board and once where the board is off", n)
	}
	if !strings.Contains(jobs, ".nightQueue input[type=text], .nightQueue textarea") {
		t.Error("a poll must not rebuild the card under the person typing in the Job tab")
	}
	if strings.Contains(jsFunc(t, app, "renderTaskReview"), "st.night") {
		t.Error("the Review tab must not depend on the queue any more")
	}
	keys := regexp.MustCompile(`tr\('((?:[^'\\]|\\.)*)'\)`).FindAllStringSubmatch(card, -1)
	if len(keys) < 25 {
		t.Fatalf("found %d strings", len(keys))
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		dict := readWebFile(t, f)
		for _, k := range keys {
			if n := strings.Count(dict, "\n  '"+k[1]+"':"); n != 1 {
				t.Errorf("%s has %q %d times", f, k[1], n)
			}
		}
	}
}
