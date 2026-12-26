package web

import (
	"regexp"
	"strings"
	"testing"
)

// The night queue card sits with the requests in the Review list, only for the
// admin, and every word on it is in every language once.
func TestTheNightQueueCardIsTranslatedAndTheAdminsOwn(t *testing.T) {
	app := readWebFile(t, "app.js")
	card := jsFunc(t, app, "nightQueueCard")
	if !strings.Contains(card, "!q || isUser() || st.as") {
		t.Error("the card must not show to a user or while viewing a room")
	}
	if !strings.Contains(jsFunc(t, app, "reviewList"), "nightQueueCard()") {
		t.Error("reviewList lacks the card")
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
