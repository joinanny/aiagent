package web

import (
	"strings"
	"testing"
)

// Each message sent shows what became of it (owner, 2026-12-09): a chip for
// queued (with its place), sending, delivered, started and failed; a queue bar
// that lists the queued ones to edit or cancel; send again on failed. The
// "sent" live event brings the list up to date, and every text the user or
// the server wrote goes in as a text node.
func TestChatShowsEachSentMessagesStatus(t *testing.T) {
	app := readWebFile(t, "app.js")

	if !strings.Contains(app, "'session', 'sent',") || !strings.Contains(jsFunc(t, app, "onEvent"), "name === 'sent'") {
		t.Error("the page must listen for the sent event and reload the list")
	}
	chip := jsFunc(t, app, "sentChip")
	for _, st := range []string{"queued:", "sending:", "delivered:", "started:", "failed:", "m.position"} {
		if !strings.Contains(chip, st) {
			t.Errorf("sentChip does not handle %s", st)
		}
	}
	item := jsFunc(t, app, "queueItem")
	if !strings.Contains(item, "m.canEdit") || !strings.Contains(item, "m.canCancel") || !strings.Contains(item, "'/edit'") {
		t.Error("the queue list must offer edit and cancel only where the server allows them")
	}
	if !strings.Contains(jsFunc(t, app, "drawOutgoing"), "resendSent(") {
		t.Error("a failed message must offer send again")
	}
	if !strings.Contains(jsFunc(t, app, "queueBarParts"), "tr('คิว ')") {
		t.Error("the queue bar must say how many are queued")
	}
	for _, fn := range []string{"sentChip", "drawOutgoing", "drawQueueBar", "queueBarParts", "queuePreview", "queueItem", "loadSent", "cancelSent", "resendSent"} {
		if body := jsFunc(t, app, fn); strings.Contains(body, "innerHTML") || strings.Contains(body, "mdBody(") {
			t.Errorf("%s must put text in as text nodes", fn)
		}
	}
	if !strings.Contains(jsFunc(t, app, "sendChat"), "mine.messageId") {
		t.Error("sendChat must hand a sent message over to its status chip")
	}
}

// A message to a CLI that logs no queue line (Codex) ends as "unknown" after
// 30 minutes (owner, 2026-12-09): it may well have arrived, so the chip says
// so, and it offers send again and clear like a failed one.
func TestChatShowsAnUnknownSentMessage(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "sentChip"), "unknown: '❔ ' + tr('ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว')") {
		t.Error("sentChip must show unknown as ❔ ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว")
	}
	out := jsFunc(t, app, "drawOutgoing")
	if !strings.Contains(out, "'unknown'") || !strings.Contains(out, "retryable(m)") {
		t.Error("drawOutgoing must list unknown messages and offer send again and clear on them")
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		if !strings.Contains(readWebFile(t, f), "'ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว':") {
			t.Errorf("%s has no translation for the unknown chip", f)
		}
	}
}

// A message that reached the session by another route (a review answer, a
// delegation, the PM's brief, a workspace message) is listed in the same
// chat with the same chip, and says where it came from (owner, 2026-12-09).
// The review page and the workspace send say the status they got.
func TestEveryRouteShowsItsSentStatus(t *testing.T) {
	app := readWebFile(t, "app.js")
	from := jsFunc(t, app, "sentFrom")
	for _, src := range []string{"review:", "delegation:", "pm:", "workspace:"} {
		if !strings.Contains(from, src) {
			t.Errorf("sentFrom does not name source %s", src)
		}
	}
	if !strings.Contains(jsFunc(t, app, "drawOutgoing"), "sentFrom(m)") || !strings.Contains(jsFunc(t, app, "queueItem"), "sentFrom(m)") {
		t.Error("the chat and the queue list must say where each message came from")
	}
	if !strings.Contains(app, "res.status ? ' · ' + sentChip(res).textContent") {
		t.Error("the review page must show the answer's status")
	}
	if !strings.Contains(app, "r.status ? ' · ' + sentChip(r).textContent") {
		t.Error("a workspace send must show its status")
	}
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js"} {
		for _, k := range []string{"'คำตอบรีวิว':", "'งานจาก agent อื่น':", "'ข้อความถึง workspace':"} {
			if !strings.Contains(readWebFile(t, f), k) {
				t.Errorf("%s has no translation for %s", f, k)
			}
		}
	}
}

// The started check sits on the message's first line, beside "You · time"
// (owner, 2026-12-12), not on a line of its own below the text.
func TestStartedChipSitsInTheMessageHeader(t *testing.T) {
	out := jsFunc(t, readWebFile(t, "app.js"), "drawOutgoing")
	if !strings.Contains(out, "querySelector('.who2')") || !strings.Contains(out, "head.append(sentChip(m))") {
		t.Error("the started chip must go in the .who2 header line")
	}
	if !strings.Contains(out, ".msg .who2 .sentChip") {
		t.Error("a redraw must remove the chip from the header before drawing it again")
	}
}

// After Save, Remove or Set active on the API key card the list must show the change at once
// (owner, 2026-12-12: it needed a page refresh because the pressed button kept the focus and the
// "never rebuild under a typing hand" guard skipped the redraw).
func TestAPIKeyCardRedrawsAfterOwnAction(t *testing.T) {
	out := jsFunc(t, readWebFile(t, "app.js"), "drawApiJobs")
	if !strings.Contains(out, "!st.apiForce") || !strings.Contains(out, "st.apiForce = true") {
		t.Error("an own save/remove/switch must force the card to redraw even while it holds the focus")
	}
}
