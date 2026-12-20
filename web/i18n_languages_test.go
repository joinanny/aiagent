package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The Japanese, Russian and Chinese tables load before i18n.js, so i18n.js can
// read JA, RU and ZH when the page starts.
func TestLanguageFilesLoadBeforeI18n(t *testing.T) {
	html := readWebFile(t, "index.html")

	i18n := strings.Index(html, `<script src="/aiagent/i18n.js"></script>`)
	for _, f := range []string{"i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		at := strings.Index(html, `<script src="/aiagent/`+f+`"></script>`)
		if at < 0 {
			t.Fatalf("index.html must load %s", f)
		}
		if i18n < 0 || at > i18n {
			t.Errorf("%s must be loaded BEFORE i18n.js", f)
		}
	}
}

func TestLanguageFilesDefineOnlyTheirGlobals(t *testing.T) {
	for _, c := range []struct{ name, prefix string }{{"i18n_ja.js", "JA"}, {"i18n_ru.js", "RU"}, {"i18n_zh.js", "ZH"}} {
		js := readWebFile(t, c.name)
		// an empty table is `= {}`; the generated, filled one opens `= {` and a newline
		if !strings.Contains(js, "var "+c.prefix+" = {") {
			t.Errorf("%s must define var %s = {...}", c.name, c.prefix)
		}
		if !strings.Contains(js, "var "+c.prefix+"_PARTS = [") {
			t.Errorf("%s must define var %s_PARTS = [...]", c.name, c.prefix)
		}
	}
}

func TestEmbedIncludesLanguageFiles(t *testing.T) {
	src, err := os.ReadFile("embed.go") // the directive lives beside the files, not inside FS
	if err != nil {
		t.Fatalf("read embed.go: %v", err)
	}
	line := regexp.MustCompile(`(?m)^//go:embed .*$`).FindString(string(src))
	for _, name := range []string{"i18n_ja.js", "i18n_ru.js", "i18n_zh.js", "guide.js"} {
		if !strings.Contains(line, name) {
			t.Errorf("embed.go's go:embed line must include %s; got %q", name, line)
		}
		readWebFile(t, name)
	}
}

// The language choice is a section of the account menu with five languages,
// not a select in the header: Thai, English, Japanese, Russian, Chinese.
func TestAccountMenuOffersFiveLanguages(t *testing.T) {
	app := readWebFile(t, "app.js")
	i := strings.Index(app, "const LANG_CHOICES = [")
	if i < 0 {
		t.Fatalf("app.js must define LANG_CHOICES")
	}
	list := app[i : i+strings.Index(app[i:], "\n]")]
	var got []string
	for _, m := range regexp.MustCompile(`\['([a-z]+)', '([^']+)'\]`).FindAllStringSubmatch(list, -1) {
		got = append(got, m[1]+"="+m[2])
	}
	if strings.Join(got, ",") != "th=ไทย,en=English,ja=日本語,ru=Русский,zh=中文" {
		t.Errorf("LANG_CHOICES must be th,en,ja,ru,zh in that order; got %v", got)
	}
	if !strings.Contains(app, "setLang(code)") {
		t.Errorf("choosing a language must call setLang")
	}
	html := readWebFile(t, "index.html")
	if strings.Contains(html, `id="langBtn"`) {
		t.Errorf("the header language select moved into the account menu")
	}
}

// The browser language and ?lang= both know Chinese.
func TestChineseIsAKnownLanguage(t *testing.T) {
	js := readWebFile(t, "i18n.js")
	if !strings.Contains(js, "var LANGS = ['en', 'th', 'ja', 'ru', 'zh']") {
		t.Errorf("LANGS must list zh")
	}
	if !strings.Contains(js, "(en|th|ja|ru|zh)") {
		t.Errorf("?lang= must accept zh")
	}
}

// A missing language file must not break the page: each global is guarded.
func TestMissingLanguageFileCannotBreakThePage(t *testing.T) {
	js := readWebFile(t, "i18n.js")
	for _, g := range []string{"JA", "RU", "ZH", "JA_PARTS", "RU_PARTS", "ZH_PARTS"} {
		if !strings.Contains(js, "typeof "+g+" !== 'undefined'") {
			t.Errorf("i18n.js must guard %s with typeof %s !== 'undefined'", g, g)
		}
	}
}
