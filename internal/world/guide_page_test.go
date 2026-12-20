package world

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func guideGet(t *testing.T, e *env, path string) (int, string, map[string]string) {
	t.Helper()
	resp, err := e.app.Test(httptest.NewRequest("GET", path, nil))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), map[string]string{
		"ct": resp.Header.Get("Content-Type"), "csp": resp.Header.Get("Content-Security-Policy"), "cc": resp.Header.Get("Cache-Control"),
	}
}

// The usage page is open to anyone who can reach the service, like the page
// itself, and is invisible while the service is off.
func TestGuidePageIsInvisibleWhileDisabled(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/guide", "/aiagent/guide", "/guide?lang=ja", "/aiagent/guide.js"} {
		code, _, body := e.do(t, "GET", p, "", "")
		if code != 404 || strings.Contains(body, "WEBINIT-SPA") {
			t.Fatalf("%s while disabled: %d %q", p, code, body)
		}
	}
}

func TestGuidePageIsServedInTheChosenLanguage(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	// a word only that language's text has
	want := map[string]string{"en": "Signing in", "th": "เข้าใช้งาน", "ja": "サインイン", "ru": "Вход", "zh": "登录"}
	for lang, word := range want {
		for _, base := range []string{"/guide", "/aiagent/guide"} {
			code, body, h := guideGet(t, e, base+"?lang="+lang)
			if code != 200 {
				t.Fatalf("GET %s?lang=%s = %d", base, lang, code)
			}
			if !strings.Contains(body, `<html lang="`+lang+`">`) || !strings.Contains(body, word) {
				t.Errorf("GET %s?lang=%s is not the %s text (want %q)", base, lang, lang, word)
			}
			if !strings.Contains(h["ct"], "text/html") || h["csp"] != securityHeader || !strings.Contains(h["cc"], "no-transform") {
				t.Errorf("GET %s?lang=%s headers: %v", base, lang, h)
			}
			for _, need := range []string{`id="w1"`, `id="w10"`, `id="guideDownload"`, `id="adminGuide"`, `/aiagent/guide.js`} {
				if !strings.Contains(body, need) {
					t.Errorf("GET %s?lang=%s lacks %s", base, lang, need)
				}
			}
			if strings.Contains(body, "<script>") || strings.Contains(body, ` style="`) {
				t.Errorf("GET %s?lang=%s carries inline script or style that the CSP blocks", base, lang)
			}
		}
	}
}

// A language the guide does not have falls back to English, never to Thai.
func TestGuidePageFallsBackToEnglish(t *testing.T) {
	e := newEnv(t)
	if _, err := e.store.Enable("test"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "?lang=de", "?lang=../index", "?lang=th%00"} {
		code, body, _ := guideGet(t, e, "/guide"+q)
		if code != 200 || !strings.Contains(body, `<html lang="en">`) {
			t.Errorf("GET /guide%s = %d, want the English page", q, code)
		}
	}
}

// The admin part is its own response: admin token only, same fallback.
func TestGuideAdminPartIsForTheAdminOnly(t *testing.T) {
	e := newEnv(t)
	tok, err := e.store.Enable("test")
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, "GET", "/aiagent/api/guide-admin?lang=en", "", ""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	for lang, word := range map[string]string{"en": "Administrator guide", "ja": "管理者", "de": "Administrator guide"} {
		code, _, body := e.do(t, "GET", "/aiagent/api/guide-admin?lang="+lang, tok, "")
		if code != 200 || !strings.Contains(body, word) || !strings.Contains(body, `id="a8"`) {
			t.Errorf("admin part lang=%s: %d (want %q)", lang, code, word)
		}
	}
}
