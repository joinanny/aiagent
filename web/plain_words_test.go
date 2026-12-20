package web

import (
	"regexp"
	"strings"
	"testing"
)

// Owner, 2026-12-06: what a person sees when they send a message, and the
// agent carries on by itself, is "ส่ง agent แล้ว", never the machinery
// (headless, relay, tmux, ปลุก / wake).
func TestSendingSpeaksPlainWords(t *testing.T) {
	app := readWebFile(t, "app.js")
	machinery := regexp.MustCompile(`(?i)headless|relay|tmux|ปลุก|claude attach|agcmd`)
	quoted := regexp.MustCompile(`'[^'\n]*'`)
	for _, fn := range []string{"routeName", "drawSending", "sendChat", "switchModel", "openReview", "resendStuck"} {
		body := jsFunc(t, app, fn)
		for _, q := range quoted.FindAllString(body, -1) {
			if machinery.MatchString(q) && !strings.Contains(q, "sessions/") {
				t.Errorf("%s shows %s", fn, q)
			}
		}
	}
	if !strings.Contains(jsFunc(t, app, "drawSending"), "tr('ส่ง agent แล้ว')") {
		t.Error("a sent message must read ส่ง agent แล้ว")
	}
}
