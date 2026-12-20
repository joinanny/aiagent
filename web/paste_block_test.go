package web

import (
	"strings"
	"testing"
)

// A long paste in a composer is one block, as in Claude Code's
// "[Pasted text #N +M lines]": one Backspace or Delete takes the whole block
// out, never one character of its token (owner, 2026-12-08: "ถ้าลบอะไรเพียง
// ตัวเดียวให้ auto delete ทั้งชุด paste"). A token cut by one character was
// no longer expanded and went to the agent as broken text.
const pasteJSStub = `
function tr (s) { return s }
const st = {}
const document = { execCommand: () => false }
class Event { constructor (t) { this.type = t } }
function box (value, s, e) {
  return { value, selectionStart: s, selectionEnd: e === undefined ? s : e, inputs: 0,
    focus () {}, dispatchEvent () { this.inputs++ },
    setSelectionRange (a, b) { this.selectionStart = a; this.selectionEnd = b },
    setRangeText (t, a, b) { this.value = this.value.slice(0, a) + t + this.value.slice(b); this.selectionStart = this.selectionEnd = a + t.length } }
}
function paste (ta, text) {
  const e = { defaultPrevented: false, clipboardData: { getData: () => text }, preventDefault () { this.defaultPrevented = true } }
  foldPaste(e, ta)
  return e.defaultPrevented
}
function key (ta, k) {
  const e = { key: k, defaultPrevented: false, preventDefault () { this.defaultPrevented = true } }
  pasteBlockKey(e, ta)
  return e.defaultPrevented
}
`

func TestALongPasteIsOneBlockThatOneKeyDeletes(t *testing.T) {
	var got map[string]any
	runChipJSWith(t, pasteJSStub, []string{"foldPaste", "editBox", "pasteBlockKey", "expandPastes"}, `
const long = 'บรรทัด 1\nบรรทัด 2\nบรรทัด 3'
const out = {}
// a short paste stays text the browser pastes itself
let ta = box('', 0)
out.short = paste(ta, 'สองบรรทัด\nสั้นๆ')
out.wide = paste(box('', 0), 'x'.repeat(201))
st.pasteSeq = 0; st.pastes = {}
// a long one is a token, and the message carries the whole text
ta = box('ดู ', 3)
out.folded = paste(ta, long)
out.value = ta.value
out.sent = expandPastes(ta.value)
// Backspace at the end of the token takes all of it
out.back = key(ta, 'Backspace')
out.afterBack = ta.value
// Delete in front of it, and Backspace inside it, do the same
ta = box('ก[Pasted text #1 +3 lines]ข', 1)
out.del = key(ta, 'Delete'); out.afterDel = ta.value
ta = box('[Pasted text #1 +3 lines]', 5)
key(ta, 'Backspace'); out.inside = ta.value
// a selection that cuts into a token takes the token with it
ta = box('abc[Pasted text #1 +3 lines]', 1, 6)
key(ta, 'Backspace'); out.sel = ta.value
// ordinary text and a token nobody pasted are left to the browser
ta = box('abc', 3)
out.plain = key(ta, 'Backspace')
ta = box('[Pasted text #9 +3 lines]', 25)
out.foreign = key(ta, 'Backspace')
console.log(JSON.stringify(out))`, &got)
	want := map[string]any{
		"short": false, "wide": true, "folded": true,
		"value": "ดู [Pasted text #1 +3 lines]", "sent": "ดู บรรทัด 1\nบรรทัด 2\nบรรทัด 3",
		"back": true, "afterBack": "ดู ",
		"del": true, "afterDel": "กข", "inside": "", "sel": "a",
		"plain": false, "foreign": false,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %#v, want %#v", k, got[k], w)
		}
	}
}

// Every composer that sends to an agent folds long pastes and deletes them
// as one block, and does it through the browser's editing so Ctrl+Z undoes it.
func TestEveryComposerFoldsLongPastes(t *testing.T) {
	app := readWebFile(t, "app.js")
	if n := strings.Count(app, "foldPaste(e, "); n < 3 {
		t.Errorf("foldPaste is wired into %d composers, want the main one, the monitor's and the sheet's", n)
	}
	if n := strings.Count(app, "pasteBlockKey(e, "); n < 3 {
		t.Errorf("pasteBlockKey is wired into %d composers, want 3", n)
	}
	if !strings.Contains(jsFunc(t, app, "editBox"), "execCommand(") {
		t.Error("editBox must edit through document.execCommand so the browser can undo it")
	}
}
