package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var guideLangs = []string{"en", "th", "ja", "ru", "zh"}

func countOf(s, re string) int { return len(regexp.MustCompile(re).FindAllString(s, -1)) }

func idsOf(s string) string {
	var ids []string
	for _, m := range regexp.MustCompile(`id="([a-zA-Z0-9]+)"`).FindAllStringSubmatch(s, -1) {
		ids = append(ids, m[1])
	}
	return strings.Join(ids, ",")
}

// English is the source of truth; every other language has the same sections,
// in the same order, with the same table rows and list items.
func TestGuideLanguagesHaveTheSameStructure(t *testing.T) {
	for _, prefix := range []string{"guide/", "guide/admin."} {
		en := readWebFile(t, prefix+"en.html")
		if countOf(en, "<h3") < 8 {
			t.Fatalf("%sen.html has %d sections", prefix, countOf(en, "<h3"))
		}
		for _, l := range guideLangs[1:] {
			s := readWebFile(t, prefix+l+".html")
			for _, re := range []string{"<h3", "<tr", "<li", "<table", "<p", "<pre", "<svg"} {
				if a, b := countOf(en, re), countOf(s, re); a != b {
					t.Errorf("%s%s.html has %d of %q, English has %d", prefix, l, b, re, a)
				}
			}
			if a, b := idsOf(en), idsOf(s); a != b {
				t.Errorf("%s%s.html ids %q differ from English %q", prefix, l, b, a)
			}
		}
	}
}

// Thai letters belong to the Thai text only; the other languages carry none.
func TestGuideLanguagesAreNotLeftInThai(t *testing.T) {
	thai := regexp.MustCompile(`[\x{0E00}-\x{0E7F}]`)
	for _, prefix := range []string{"guide/", "guide/admin."} {
		for _, l := range []string{"en", "ja", "ru", "zh"} {
			// the language's own name, ไทย, is written in Thai in every language
			if thai.MatchString(strings.ReplaceAll(readWebFile(t, prefix+l+".html"), "ไทย", "")) {
				t.Errorf("%s%s.html contains Thai letters", prefix, l)
			}
		}
		if !thai.MatchString(readWebFile(t, prefix+"th.html")) {
			t.Errorf("%sth.html has no Thai", prefix)
		}
	}
}

func TestGuidePagesObeyTheCSP(t *testing.T) {
	for _, prefix := range []string{"guide/", "guide/admin."} {
		for _, l := range guideLangs {
			s := readWebFile(t, prefix+l+".html")
			if strings.Contains(s, "<script>") || strings.Contains(s, ` style="`) || strings.Contains(s, "onclick=") {
				t.Errorf("%s%s.html carries inline script or style", prefix, l)
			}
		}
	}
	for _, l := range guideLangs {
		s := readWebFile(t, "guide/"+l+".html")
		if !strings.Contains(s, `<html lang="`+l+`">`) {
			t.Errorf("guide/%s.html lang attribute", l)
		}
		// every icon the page uses is in its own sprite
		sprite := s[strings.Index(s, `<svg id="iconSprite"`):]
		for _, m := range regexp.MustCompile(`<use href="#(ic-[a-z-]+)"`).FindAllStringSubmatch(s, -1) {
			if !strings.Contains(sprite, `id="`+m[1]+`"`) {
				t.Errorf("guide/%s.html uses %s that its sprite lacks", l, m[1])
			}
		}
	}
	a := readWebFile(t, "guide/admin.en.html")
	if !strings.Contains(a, `class="tocAdmin"`) || !strings.Contains(a, `class="adminMain"`) {
		t.Error("the admin part needs its toc and its main block")
	}
}

func TestEmbedHasGuideAndChinese(t *testing.T) {
	for _, n := range []string{"guide.js", "i18n_zh.js", "guide/en.html", "guide/admin.en.html"} {
		if _, err := fs.Stat(FS, n); err != nil {
			t.Errorf("embed lacks %s: %v", n, err)
		}
	}
}
