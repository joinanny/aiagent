package web

import (
	"strings"
	"testing"
)

// A send waits for the server, and the server waits up to ~8 s for the
// message to show in the transcript. The chat showed nothing meanwhile, so a
// send looked stuck (owner, 2026-11-23: "ส่งแล้วช้ากว่าจะขึ้น chat มันทำให้ดู
// เหมือนค้างๆ"). The message must appear at once, marked as sending, and stay
// through the chat's own refreshes until the send has answered.
func TestChatShowsAMessageWhileItIsSending(t *testing.T) {
	app := readWebFile(t, "app.js")

	send := jsFunc(t, app, "sendChat")
	mark := strings.Index(send, "st.sending = {")
	draw := strings.Index(send, "drawSending()")
	call := strings.Index(send, "await act(")
	if mark < 0 || draw < 0 || call < 0 || mark > call || draw > call {
		t.Errorf("sendChat must record st.sending and drawSending() before it awaits the send")
	}
	if !strings.Contains(send[call:], "st.sending = null") {
		t.Errorf("sendChat must clear st.sending once the send has answered")
	}

	if !strings.Contains(jsFunc(t, app, "updateChat"), "drawSending(") {
		t.Errorf("updateChat redraws the log; it must draw the sending message again or a refresh removes it")
	}

	draw2 := jsFunc(t, app, "drawSending")
	if !strings.Contains(draw2, "sending") || !strings.Contains(draw2, "st.sel.id") {
		t.Errorf("drawSending must draw only in the chat of the session being sent to")
	}

	css := readWebFile(t, "styles.css")
	if !strings.Contains(css, ".msg.sending") {
		t.Errorf("styles.css must style .msg.sending so it reads as not yet sent")
	}
}

// A message nobody saw arrive must not look like a delivered one.
func TestAnUnconfirmedMessageStaysMarked(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "act"), "=== 'unknown'") {
		t.Errorf("act must show an unconfirmed send as a warning, whatever page sent it")
	}
	if !strings.Contains(jsFunc(t, app, "drawSending"), "s.delivery === 'unknown'") {
		t.Errorf("drawSending must mark an unconfirmed message")
	}
	if !strings.Contains(jsFunc(t, app, "sendChat"), "mine.delivery !== 'unknown'") {
		t.Errorf("sendChat must not clear an unconfirmed message from the chat")
	}
	if !strings.Contains(jsFunc(t, app, "updateChat"), "settleSending(") {
		t.Errorf("updateChat must clear the mark once the transcript shows the message")
	}
}

// A long paste is a token in the box; a draft kept without its text was sent
// after a reload as "[Pasted text #1 +40 lines]" and nothing else.
func TestDraftKeepsWhatAPasteTokenStandsFor(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "saveDraft"), "pastes") || !strings.Contains(jsFunc(t, app, "restoreDraft"), "st.pastes = d.pastes") {
		t.Errorf("the draft must keep the pasted text behind each token")
	}
	// the token goes in through editBox, which fires the box's input event
	// (execCommand does; setRangeText does not, so editBox fires it), and the
	// composer's input handler saves the draft
	if eb := jsFunc(t, app, "editBox"); !strings.Contains(eb, "dispatchEvent(new Event('input'") {
		t.Errorf("setRangeText fires no input event: editBox must fire one so the draft is saved")
	}
	if !strings.Contains(app, "$('askText').addEventListener('input', () => { growText(); saveDraft() })") {
		t.Errorf("the composer's input handler must save the draft")
	}
}

// When a message stays stuck as unconfirmed or failed, the suggestion bar must
// offer badges to resend it or cancel it cleanly so the user is never stuck
// with a permanent warning bubble.
func TestStuckMessageOffersRetryAndCancelSuggestionBadges(t *testing.T) {
	app := readWebFile(t, "app.js")
	stuck := jsFunc(t, app, "stuckMessageOf")
	for _, want := range []string{"s.delivery === 'unknown'", "pendingOf(sid)", "x.state === 'failed'", "x.state === 'unknown'"} {
		if !strings.Contains(stuck, want) {
			t.Errorf("stuckMessageOf must check %q", want)
		}
	}

	chips := jsFunc(t, app, "suggestChips")
	for _, want := range []string{"stuckMessageOf(", "sug retry", "resendStuck(sess, stuck)", "sug cancel", "cancelStuck(sess, stuck)"} {
		if !strings.Contains(chips, want) {
			t.Errorf("suggestChips must render %q for stuck messages", want)
		}
	}

	resend := jsFunc(t, app, "resendStuck")
	for _, want := range []string{"onceFor('stuck:'", "sendId: newSendId()", "resend: true", "drawSending()", "drawSuggest()"} {
		if !strings.Contains(resend, want) {
			t.Errorf("resendStuck must include %q", want)
		}
	}

	cancel := jsFunc(t, app, "cancelStuck")
	for _, want := range []string{"st.sending = null", "/pending/cancel", "drawSending()", "drawSuggest()"} {
		if !strings.Contains(cancel, want) {
			t.Errorf("cancelStuck must include %q", want)
		}
	}

	if !strings.Contains(jsFunc(t, app, "settleSending"), "drawSuggest()") {
		t.Errorf("settleSending must refresh suggestion badges once the stuck message settles")
	}
	if !strings.Contains(jsFunc(t, app, "sendChat"), "drawSuggest()") {
		t.Errorf("sendChat must refresh suggestion badges when a send finishes or stays unconfirmed")
	}

	css := readWebFile(t, "styles.css")
	for _, sel := range []string{".sug.retry", ".sug.cancel"} {
		if !strings.Contains(css, sel) {
			t.Errorf("styles.css must style %s", sel)
		}
	}
}
