package world

import (
	"strings"
	"testing"
)

// TestReviewPagesAreAlwaysLight: an agent's dark-mode rules never apply, in
// the web page or the app, so half-done dark styles cannot draw white on white.
func TestReviewPagesAreAlwaysLight(t *testing.T) {
	page := []byte(`<html><head><style>code{color:#222} @media (prefers-color-scheme: dark){code{color:#fff}} @media (PREFERS-COLOR-SCHEME:DARK){p{color:#fff}}</style></head><body><p>x</p></body></html>`)
	out := string(withReviewFrame(page))
	if strings.Contains(strings.ToLower(out), "prefers-color-scheme: dark") || strings.Contains(strings.ToLower(out), "prefers-color-scheme:dark") {
		t.Fatalf("a dark query survived: %s", out)
	}
	if !strings.Contains(out, `<head><meta name="color-scheme" content="light">`) {
		t.Fatalf("the page does not say it is light: %s", out)
	}
	if !strings.Contains(out, "aiagentReview") {
		t.Fatal("the verdict script is gone")
	}
	// a page with no head still gets it
	if out := string(withReviewFrame([]byte(`<p>x</p>`))); !strings.HasPrefix(out, `<meta name="color-scheme" content="light">`) {
		t.Fatalf("no head: %s", out)
	}
}

// TestReviewPagesGetMali: a review page with no font of its own is set in
// Mali, embedded as data: URLs (the frame's CSP allows font-src data: only);
// the base style comes before the agent's own CSS so that CSS can override it,
// and code stays monospace.
func TestReviewPagesGetMali(t *testing.T) {
	page := []byte(`<html><head><style>h2{font-family:Georgia}</style></head><body><h2>x</h2><code>c</code></body></html>`)
	out := string(withReviewFrame(page))
	for _, want := range []string{"@font-face", "font-family:'Mali'", "data:font/woff2;base64,", "font-weight:600", "font-weight:700", "U+0E01-0E5B"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, "url(/") || strings.Contains(out, "url('/") {
		t.Error("a font URL would be blocked by the frame's CSP; it must be a data: URL")
	}
	base, own := strings.Index(out, "@font-face"), strings.Index(out, "h2{font-family:Georgia}")
	if base < 0 || own < 0 || base > own {
		t.Errorf("the base style must come before the agent's CSS (base %d, own %d)", base, own)
	}
	if !strings.Contains(out, "h2{font-family:Georgia}") {
		t.Error("the agent's own font rule was changed")
	}
	if strings.Contains(out, "code{font-family") || strings.Contains(out, "pre{font-family") {
		t.Error("code must keep the browser's monospace")
	}
	// a page without a head gets it too
	if out := string(withReviewFrame([]byte(`<p>x</p>`))); !strings.Contains(out, "@font-face") {
		t.Error("no head: no Mali")
	}
	// everything is Mali, forced, except code; controls inherit; no fake bold
	for _, want := range []string{
		"button,input,select,textarea,option{font:inherit}",
		"font-family:'Mali',",
		"!important",
		":not(pre):not(code):not(kbd):not(samp)",
		"font-synthesis:style",
		"@font-face{font-family:'Mali';font-style:normal;font-weight:700",
		"aiagent-verdict",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if !strings.Contains(out, "'aiagent-verdict'") && !strings.Contains(out, "aiagent-verdict") {
		t.Error("the verdict buttons carry no class")
	}
	if strings.Contains(out, "font:700 15px system-ui") {
		t.Error("the verdict buttons still use the system font inline")
	}
}

// Readability base and the verdict buttons' light / solid states.
func TestReviewPagesReadable(t *testing.T) {
	out := string(withReviewFrame([]byte(`<html><head></head><body><table><tr><td>1</td></tr></table></body></html>`)))
	for _, want := range []string{
		"line-height:1.7", "max-width:72ch", "body{", "h2{", "border-bottom", "blockquote{border-left",
		"table{display:block;overflow-x:auto", "border-collapse:collapse", "tr:nth-child(even)", "th{", "font-variant-numeric:tabular-nums",
		"pre{", "overflow-x:auto", "a{", "text-decoration:underline",
		"button.aiagent-verdict.ok{", "button.aiagent-verdict.fix{",
		"button.aiagent-verdict.ok[aria-pressed=true]", "button.aiagent-verdict.fix[aria-pressed=true]",
		"content:'\\2713\\00a0'", "content:'\\270E\\00a0'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	// the base style comes before the agent's CSS so inline and page styles win
	// (only font-family is forced)
	st := out[strings.Index(out, `<style id="aiagent-mali">`):]
	st = st[:strings.Index(st, "</style>")]
	if strings.Count(st, "!important") != 1 {
		t.Errorf("only the font-family rule may be !important, got %d", strings.Count(st, "!important"))
	}
}
