package web

import (
	"regexp"
	"strings"
	"testing"
)

// The Japanese, Russian and Chinese tables are generated from translated JSON (machine
// translation, beta). A Thai text that the English table knows but they do not
// would show in English on those pages with nothing saying so, so every key of
// the English table must have an entry, and no translated value may carry Thai.
func TestJapaneseAndRussianCoverEveryEnglishKey(t *testing.T) {
	keyRE := regexp.MustCompile(`(?m)^\s*'((?:[^'\\]|\\.)*)':`)
	en := map[string]bool{}
	for _, m := range keyRE.FindAllStringSubmatch(readWebFile(t, "i18n.js"), -1) {
		en[m[1]] = true
	}
	if len(en) < 1000 {
		t.Fatalf("expected the English table to have 1000+ keys, found %d", len(en))
	}
	thai := regexp.MustCompile(`[\x{0E00}-\x{0E7F}]`)
	valRE := regexp.MustCompile(`(?m)^\s*'(?:[^'\\]|\\.)*':\s*'((?:[^'\\]|\\.)*)',?$`)

	for _, lang := range []struct{ file, name string }{{"i18n_ja.js", "Japanese"}, {"i18n_ru.js", "Russian"}, {"i18n_zh.js", "Chinese"}} {
		src := readWebFile(t, lang.file)
		have := map[string]bool{}
		for _, m := range keyRE.FindAllStringSubmatch(src, -1) {
			have[m[1]] = true
		}
		missing := 0
		for k := range en {
			if !have[k] {
				missing++
				if missing <= 5 {
					t.Errorf("%s has no entry for %q", lang.name, k)
				}
			}
		}
		if missing > 5 {
			t.Errorf("%s is missing %d keys in all", lang.name, missing)
		}
		stray := 0
		for _, m := range valRE.FindAllStringSubmatch(src, -1) {
			if thai.MatchString(m[1]) {
				stray++
			}
		}
		if stray > 0 {
			t.Errorf("%s has %d translated values that still contain Thai letters", lang.name, stray)
		}
		if !strings.Contains(src, "_PARTS = [") {
			t.Errorf("%s has no server-message parts table", lang.name)
		}
	}
}
