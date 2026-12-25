package web

import (
	"strings"
	"testing"
)

// The pairing dialog offers "Pair phone (relay)" for a v2 relay link without the browser's own "Relay (test)"
// switch, says when the host's relay switch is off and offers to turn it on, and keeps the 6-digit entry.
func TestPairPhoneRelayBox(t *testing.T) {
	app := readWebFile(t, "app.js")
	for _, want := range []string{
		"relayLinkIsV2(p.relayLink)",
		"'/relay/status'",
		"'/relay/enable'",
		"relayPhoneSwitch(",
		"'/connect/pair/confirm'",
		"relayOwnerSas",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
	if !strings.Contains(app, "!v2 && !relayTestOn()") {
		t.Error("a v2 link must show without the browser's Relay (test) switch; v1 still needs it")
	}
	keys := []string{
		"จับคู่โทรศัพท์ (รีเลย์)",
		"สแกน QR นี้ด้วยแอป AI Agent World (เมนูสแกน QR) โทรศัพท์จะแสดงเลข 6 หลัก พิมพ์ที่ช่องด้านล่าง",
		"รีเลย์ของเครื่องนี้ปิดอยู่ โทรศัพท์จะต่อเข้ามาไม่ได้",
		"เปิดรีเลย์",
		"รีเลย์ของเครื่องนี้เปิดอยู่",
		"เปิดรีเลย์ไม่ได้: ",
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for _, k := range keys {
			if !strings.Contains(src, "'"+k+"':") {
				t.Errorf("%s has no translation for %q", f, k)
			}
		}
	}
	for _, k := range keys {
		if !strings.Contains(app, "'"+k+"'") {
			t.Errorf("app.js does not use %q", k)
		}
	}
}
