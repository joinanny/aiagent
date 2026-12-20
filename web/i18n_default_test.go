package web

import (
	"strings"
	"testing"
)

// The page speaks English unless the person says otherwise or the browser is
// Thai (owner, 2026-11-30: "UI ปรับเป็น Eng เป็นหลักครับ"). A choice already saved
// in this browser always wins over both, so nobody who picked Thai is moved.
func TestPageDefaultsToEnglishUnlessTheBrowserIsThai(t *testing.T) {
	js := readWebFile(t, "i18n.js")

	if !strings.Contains(js, "var LANG = 'en'") {
		t.Errorf("i18n.js must start from English: var LANG = 'en'")
	}
	if strings.Contains(js, "var LANG = 'th'") {
		t.Errorf("i18n.js must no longer start from Thai")
	}

	nav := strings.Index(js, "navigator.language")
	saved := strings.Index(js, "localStorage.getItem(LANG_KEY)")
	if nav < 0 {
		t.Fatalf("i18n.js must look at navigator.language for the browser's language")
	}
	if saved < 0 || nav > saved {
		t.Errorf("the browser's language must be read BEFORE the saved choice, so the saved choice overrides it")
	}
	if !strings.Contains(js, "var LANGS = ['en', 'th', 'ja', 'ru', 'zh']") {
		t.Errorf("i18n.js must list the five languages: var LANGS = ['en', 'th', 'ja', 'ru', 'zh']")
	}
}

// Japanese and Russian browsers get their own language, and a saved choice
// still overrides the browser in all four languages.
func TestJapaneseAndRussianBrowsersGetTheirLanguageAndSavedChoiceWins(t *testing.T) {
	js := readWebFile(t, "i18n.js")

	nav := strings.Index(js, "navigator.language")
	if nav < 0 {
		t.Fatalf("i18n.js must read navigator.language")
	}
	seg := js[nav:]
	if end := strings.Index(seg, "try {"); end > 0 {
		seg = seg[:end]
	}
	if !strings.Contains(seg, "LANGS.indexOf(") {
		t.Errorf("the browser language must be accepted only when it is in LANGS (ja and ru included); got: %q", seg)
	}

	if !strings.Contains(js, "if (LANGS.indexOf(saved) >= 0) LANG = saved") {
		t.Errorf("a saved choice in any of LANGS must win over the browser")
	}
	if !strings.Contains(js, `/[?&]lang=(en|th|ja|ru|zh)\b/`) {
		t.Errorf("?lang= must accept en, th, ja, ru and zh")
	}
}
