package web

import (
	"strings"
	"testing"
)

// The composer takes Markdown and plain-text files as well as pictures and
// zips. A text file is never rendered: it is a tile with its name, and the
// message names it as a text file so the agent reads the path.
func TestComposerAttachesText(t *testing.T) {
	app := readWebFile(t, "app.js")
	const textAccept = ".md,.markdown,.txt,text/markdown,text/plain"
	picker := 0
	for _, line := range strings.Split(app, "\n") {
		if strings.Contains(line, "type: 'file', accept: 'image/png") {
			picker++
			if !strings.Contains(line, textAccept) {
				t.Errorf("every file picker must offer text files: %s", strings.TrimSpace(line))
			}
		}
	}
	if picker < 3 {
		t.Errorf("expected the three file pickers in app.js, found %d", picker)
	}

	if !strings.Contains(app, "function isTextFile (f)") || !strings.Contains(app, "function isTextPath (p)") {
		t.Errorf("app.js must decide a text file by name and type with isTextFile and isTextPath")
	}
	add := jsFunc(t, app, "addFiles")
	for _, want := range []string{"isTextFile(f)", "kind: 'text'", "uploadFile(a.blob, a.kind === 'zip' || a.kind === 'text', a.kind === 'text' ? textHint(a.name) : '')"} {
		if !strings.Contains(add, want) {
			t.Errorf("addFiles is missing %q", want)
		}
	}
	if strings.Count(app, "isTextFile(f)") < 2 {
		t.Errorf("both filters (addFiles and the review note picker addPics) must accept text files")
	}
	if up := jsFunc(t, app, "uploadFile"); !strings.Contains(up, "raw ? blob : await shrink(blob)") || !strings.Contains(up, "'X-Upload-Hint'") {
		t.Errorf("uploadFile must send a text file as it is and pass the hint header")
	}
	if !strings.Contains(app, "function textHint (") {
		t.Errorf("textHint must map .md and .markdown to md and anything else to txt")
	}
	if tile := jsFunc(t, app, "attTile"); !strings.Contains(tile, "a.kind === 'text'") || strings.Contains(tile, "innerHTML") {
		t.Errorf("a text attachment must be drawn as a name tile, never rendered")
	}
	if !strings.Contains(app, "tr('ไฟล์ข้อความแนบ ') + (++texts) + ': ' + f.path") {
		t.Errorf("attachLines must name a text file in its own message line")
	}
	if !strings.Contains(app, "if (isTextPath(p)) { a.kind = 'text'") {
		t.Errorf("a restored text attachment must come back as a text tile, not an image")
	}
	const toast = "รับเฉพาะ PNG, JPEG, GIF, WebP, zip และไฟล์ข้อความ .md / .txt (ไม่เกิน 50 MB, ข้อความไม่เกิน 1 MB) รวมไม่เกิน 10 ไฟล์"
	if n := strings.Count(app, toast); n < 2 {
		t.Errorf("both refusal toasts must name the text rule, found %d", n)
	}
}

// The new Thai strings are in the English table, so an English page reads them.
func TestTextAttachmentStringsHaveEnglish(t *testing.T) {
	i18n := readWebFile(t, "i18n.js")
	for _, want := range []string{"'ไฟล์ข้อความแนบ ': 'Attached text file '"} {
		if !strings.Contains(i18n, want) {
			t.Errorf("i18n.js is missing %q", want)
		}
	}
}
