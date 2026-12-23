package web

import (
	"strings"
	"testing"
)

// When a review's own session cannot be reached the admin picks a running one
// of the same room, admins first.
func TestReviewTakersAreRunningSessionsOfTheSameRoom(t *testing.T) {
	var got []string
	runChipJSWith(t, "", []string{"reviewTakers"}, `const all = [
	  { sessionId: 'a', live: true, messageVia: 'relay' }, { sessionId: 'admin', live: true, messageVia: 'relay', role: 'admin' },
	  { sessionId: 'dead', live: false, messageVia: 'relay' }, { sessionId: 'mute', live: true }, { sessionId: 'ro', live: true, messageVia: 'relay', readOnly: true },
	  { sessionId: 'gon', live: true, messageVia: 'relay', room: 'gon' }]
	console.log(JSON.stringify([{}, { owner: 'gon' }, { owner: 'lew' }].map(r => reviewTakers(r, all).map(x => x.sessionId).join(','))))`, &got)
	if want := "admin,a|gon|"; strings.Join(got, "|") != want {
		t.Errorf("reviewTakers = %q, want %q", strings.Join(got, "|"), want)
	}
	dlg := jsFunc(t, readWebFile(t, "app.js"), "openReview")
	if n := strings.Count(dlg, "sendTo: sendIt ? sendTo : ''"); n != 2 {
		t.Errorf("openReview sends sendTo %d times, want 2", n)
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		if !strings.Contains(readWebFile(t, f), "'หรือส่งให้ session ที่รันอยู่แทน'") {
			t.Errorf("%s lacks the picker's words", f)
		}
	}
}
