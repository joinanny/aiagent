// internal/world/submit.go
//
// Typing a message into an agent CLI and seeing that it left the input box.
//
// Enter after a paste is not always a submit: a CLI that is still starting
// keeps the text and drops the Enter, a trailing backslash turns Enter into a
// newline, and a busy one may take the paste later than any fixed pause. So the
// box is read before and after. The box is only understood for Claude Code;
// for a CLI drawn another way the keys are pressed as before and the
// transcript remains the only evidence.
package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// ErrNotSubmitted: the text was typed but the CLI did not take it. Cleared:
// the box held something other than the text, and was emptied again.
type ErrNotSubmitted struct {
	Msg     string
	Cleared bool
	// Slash is set (slashUnconfirmed, slashAmbiguous) when the message was a
	// "/command" refused because of the CLI's command menu.
	Slash string
	// MayArrive: the CLI showed nothing of the text within the wait, but a busy
	// CLI takes a paste late, so the text may still arrive. Sending it again at
	// once could type it twice (owner, 2026-12-13).
	MayArrive bool
}

func (e *ErrNotSubmitted) Error() string { return e.Msg }

// ErrOnDialog: a question covers the input box, nothing was typed.
type ErrOnDialog struct{}

func (e *ErrOnDialog) Error() string {
	return "the agent is showing a question, and typing there would answer it; answer it first"
}

// ErrTypedIntoDialog: a question opened as the text was typed, the text went
// into its free-text answer, and it could not be taken out again. It is not
// retried: typing it again would put it there twice.
type ErrTypedIntoDialog struct{ Text string }

func (e *ErrTypedIntoDialog) Error() string {
	return "a question opened in the agent CLI as the text was typed, and the text is in its answer field; clear it in the terminal"
}

// Typer types one message into one pane.
type Typer struct {
	// Tmux runs one tmux command and returns its output.
	Tmux  func(args ...string) (string, error)
	Sleep func(time.Duration)
	Pane  string
	// Type puts the text in the pane, without Enter.
	Type func(text string) error
	// Claude marks a pane known to run Claude Code, whose box is waited for:
	// keys pressed before it is drawn are lost in part.
	Claude bool
	// Agy marks a pane running Antigravity (agy / gemini), whose idle input box
	// can print "esc to cancel" without an active dialog (paneOnDialog).
	Agy bool
	// OnCleared, when set, is told what other text was cleared from the box
	// before the message was typed (clearedDraftNote: short and redacted), so
	// it never vanishes silently (owner, 2026-12-08).
	OnCleared func(draft string)
	// Now is the clock (time.Now when nil); the memory of a paste that was
	// given up on (lateGaveUp) is dated with it.
	Now func() time.Time
	// PaneSize, when set, reports the pane as "WxH" for the journal line
	// (PaneSizeFrom): a small detached pane wraps a long message over rows.
	PaneSize func() string
}

// PaneSizeFrom is the PaneSize that asks tmux about pane.
func PaneSizeFrom(tmux func(args ...string) (string, error), pane string) func() string {
	return func() string {
		out, err := tmux("display-message", "-p", "-t", pane, "#{pane_width}x#{pane_height}")
		if err != nil {
			return "?"
		}
		return strings.TrimSpace(out)
	}
}

func (t Typer) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

const (
	submitPoll = 150 * time.Millisecond
	// submitStart: how long a CLI that is starting may take to draw its box.
	submitStart = 8 * time.Second
	// submitClear: how long text somebody else is typing may stay in the box.
	submitClear = 2 * time.Second
	// submitAppear: how long the CLI may take to show the pasted text.
	submitAppear = 5 * time.Second
	// submitAppearMax: how long the wait may be stretched while the screen is
	// still changing (a long, busy session redraws slowly and takes a bracketed
	// paste late), and submitStill how long it must have been still to stop.
	submitAppearMax = 20 * time.Second
	submitStill     = 2 * time.Second
	// submitLateWindow: after a paste was given up on, how long a new send to
	// that pane first waits for it (submitLateWait) before typing again.
	submitLateWindow = 2 * time.Minute
	submitLateWait   = 25 * time.Second
	// submitQuiet: how long a box emptied of a doubled paste must stay empty
	// before the message is typed once.
	submitQuiet = 1500 * time.Millisecond
	// submitLeave: how long after an Enter the text may stay before another.
	submitLeave   = 1500 * time.Millisecond
	submitRetries = 2
	// submitDraftClears: C-u presses that may go to emptying other text
	// left in the box before the message is typed (a press takes one line).
	submitDraftClears = 20
)

// Submit types text and presses Enter, and reports an error unless the input
// box let go of it. Text is typed at most once; only Enter is repeated.
func (t Typer) Submit(text string) error {
	tr := &submitTrace{}
	start := t.now()
	err := t.submit(text, tr)
	tr.log(t, text, err, t.now().Sub(start))
	return err
}

func (t Typer) submit(text string, tr *submitTrace) error {
	// Enter after a backslash is a newline in Claude Code, not a submit.
	if strings.HasSuffix(text, `\`) {
		text += " "
	}
	before, known, dialog := t.look()
	for waited := time.Duration(0); t.Claude && !known && !dialog && waited < submitStart; waited += submitPoll {
		t.Sleep(submitPoll)
		before, known, dialog = t.look()
	}
	if dialog {
		return &ErrOnDialog{}
	}
	if known && before == "" && lateGaveUpRecently(t.Pane, t.now()) {
		// A paste for this pane was given up on a moment ago and may still be
		// on its way: typing now would put the message there twice.
		tr.waitedLate = true
		for waited := time.Duration(0); before == "" && waited < submitLateWait; waited += submitPoll {
			t.Sleep(submitPoll)
			if before, known, dialog = t.look(); dialog {
				return &ErrOnDialog{}
			}
		}
		if before != "" {
			before = t.quietBox(before)
		}
	}
	tr.boxBefore = len([]rune(shown(before)))
	if !known {
		tr.typed = true
		if err := t.Type(text); err != nil {
			return err
		}
		t.Sleep(400 * time.Millisecond)
		return t.enter()
	}
	// Text an earlier try left behind is submitted, never typed again.
	if !holdsMessage(before, text) {
		for waited := time.Duration(0); before != "" && waited < submitClear; waited += submitPoll {
			t.Sleep(submitPoll)
			if before, _, dialog = t.look(); dialog {
				return &ErrOnDialog{}
			}
		}
		// Other text that stays (a picture pasted in the terminal and not
		// sent) is emptied first: typed after it, the box is that text and
		// the message, which is never sent and was cleared and refused
		// (owner, 2026-12-08: "[Image #14]" then a Thai message).
		if before != "" {
			log.Printf("submit: the input box of pane %s holds other text, clearing it before typing: %s", t.Pane, boxDiff(before, text))
			draft := t.boxText()
			emptied, dialog := t.emptyBox(submitDraftClears)
			if dialog {
				return &ErrOnDialog{}
			}
			if !emptied {
				return &ErrNotSubmitted{Msg: "the agent's input box holds other text that could not be cleared; the message was not typed"}
			}
			if t.OnCleared != nil {
				t.OnCleared(clearedDraftNote(draft))
			}
		}
		tr.typed = true
		if err := t.Type(text); err != nil {
			return err
		}
	}
	held, boxed, dialog := t.settled(before, text)
	if dialog {
		// A question opened as the text went in, and may have taken it.
		return t.takeBack(text)
	}
	if !boxed {
		// The text changed the box into something else (shell mode).
		return t.enter()
	}
	if held == "" {
		// A busy CLI takes a paste late: remember it, so the next send to this
		// pane waits for it instead of typing the message a second time.
		noteLateGaveUp(t.Pane, t.now())
		return &ErrNotSubmitted{Msg: "the agent CLI did not take the text (it may be starting or busy); it was not submitted", MayArrive: true}
	}
	lateOnRecord := lateGaveUpOn(t.Pane)
	forgetLateGaveUp(t.Pane)
	if !holdsMessage(held, text) && doubledMessage(held, text) {
		// The message arrived twice (a late paste and its retry): never sent
		// like that, and never thrown away either. Empty the box, check it
		// stays empty, and type the message once.
		tr.doubled = true
		var err error
		if held, err = t.retypeOnce(text, tr); err != nil {
			return err
		}
	}
	// Enter sends whatever the box holds. A box that is not the message — its
	// head lost, or joined to other text — is never sent (owner, 2026-12-04:
	// nine pictures and a Thai line reached the agent as "ng").
	name, slash := slashCommand(text)
	if slash && !holdsMessage(held, text) {
		// the command menu may still be redrawing: read the box again
		for i := 0; i < 3 && !holdsMessage(held, text); i++ {
			t.Sleep(300 * time.Millisecond)
			var d bool
			if held, _, d = t.look(); d {
				return t.takeBack(text)
			}
		}
	}
	if !holdsMessage(held, text) && !slash && lateOnRecord {
		// A paste given up on earlier (even past the window) landed with this
		// one, so the box is that text and the message. The message is known in
		// full: empty the box and type it once (owner, 2026-12-13: the box
		// held the old message and the start of the edited resend).
		log.Printf("submit: the input box of pane %s is not the message (%s) and a late paste was given up on there, emptying it and typing once: %s", t.Pane, mismatchKind(held, text), boxDiff(held, text))
		var err error
		if held, err = t.retypeOnce(text, tr); err != nil {
			return err
		}
	}
	if !holdsMessage(held, text) {
		log.Printf("submit: the input box of pane %s is not the message (%s), clearing it: %s", t.Pane, mismatchKind(held, text), boxDiff(held, text))
		err := t.clearBox(text)
		if ns, ok := err.(*ErrNotSubmitted); ok && slash {
			ns.Slash = slashUnconfirmed
		}
		return err
	}
	// Enter runs the menu's selected row: never a command other than typed.
	if slash {
		if why := t.slashRefusal(name); why != "" {
			log.Printf("submit: the command menu of pane %s would not run %s as typed (%s), clearing the box", t.Pane, name, why)
			err := t.clearBox(text)
			if ns, ok := err.(*ErrNotSubmitted); ok {
				ns.Slash = why
			}
			return err
		}
	}
	for try := 0; ; try++ {
		// A dialog that opened meanwhile would take the Enter as its answer.
		if _, _, dialog := t.look(); dialog {
			if try > 0 {
				return nil // the text left the box and opened it
			}
			return &ErrNotSubmitted{Msg: "a question opened in the agent CLI before the text was submitted"}
		}
		if err := t.enter(); err != nil {
			return err
		}
		for waited := time.Duration(0); waited < submitLeave; waited += submitPoll {
			t.Sleep(submitPoll)
			now, known, dialog := t.look()
			if dialog || known && !strings.HasPrefix(now, strings.TrimRight(held, `\`)) {
				return nil
			}
			if !known {
				return nil // another screen: the CLI acted on the text
			}
		}
		if try == submitRetries {
			return &ErrNotSubmitted{Msg: "the text is still in the agent's input box and was not submitted"}
		}
	}
}

// settled waits for the typed text to show up in the box and stop changing. The
// text is empty when it never did; boxed is false when the box itself is gone.
//
// The wait is submitAppear, stretched up to submitAppearMax while the screen is
// still changing: a long, busy session redraws slowly and takes a paste late.
func (t Typer) settled(before, text string) (held string, boxed, dialog bool) {
	last, gone := "", 0
	lastScreen, lastChange := "", time.Duration(0)
	for waited := time.Duration(0); waited < submitAppear || waited < submitAppearMax && waited-lastChange < submitStill; waited += submitPoll {
		t.Sleep(submitPoll)
		now, known, dialog, screen := t.lookScreen()
		if screen != lastScreen {
			lastScreen, lastChange = screen, waited
		}
		if dialog {
			return "", true, true
		}
		if !known {
			if gone++; gone == 4 {
				return "", false, false
			}
			continue
		}
		gone = 0
		if now != "" && now == last && (now != before || holdsMessage(now, text)) {
			return now, true, false
		}
		last = now
	}
	return "", true, false
}

// takeBack handles a dialog that opened while the text was being typed. A
// busy CLI takes a paste late, so the screen can be read as idle, the paste
// sent, and the paste land in an AskUserQuestion dialog drawn meanwhile,
// where it goes into the free-text answer (room gon, 2026-11-28: an admin
// message became the answer to the agent's question). When the row holds
// exactly this text it is deleted again with the keys clearText uses, and the
// send is reported as held by the dialog: nothing of it is left, so it may be
// typed again once the dialog closes. Text it cannot take out is reported as
// ErrTypedIntoDialog. Any other dialog, or a row holding other text, is left
// alone: the text may be in the input box under the dialog, or taken.
func (t Typer) takeBack(text string) error {
	read := func() (string, error) { return t.Tmux("capture-pane", "-e", "-p", "-t", t.Pane) }
	notSent := &ErrNotSubmitted{Msg: "a question opened in the agent CLI as the text was typed; it was not submitted"}
	// the paste may still be on its way: give it the time a paste gets
	var a *AskDialog
	for waited := time.Duration(0); ; waited += submitPoll {
		screen, err := read()
		if err != nil {
			return notSent
		}
		a = parseAsk(screen)
		if a != nil && a.TextOption > 0 && a.cursor == "opt:"+strconv.Itoa(a.TextOption) && rowIs(askRow(a), text) {
			break
		}
		if a == nil || a.TextOption == 0 || askRow(a) != "" || waited >= submitAppear {
			return notSent
		}
		t.Sleep(submitPoll)
	}
	tabs := make([]string, len(a.Tabs))
	for i, tb := range a.Tabs {
		tabs[i] = tb.Header
	}
	d := &askDriver{read: read, sleep: t.Sleep, req: AskRequest{Tabs: tabs},
		key: func(k string) error { _, err := t.Tmux("send-keys", "-t", t.Pane, k); return err }}
	if _, err := d.clearText(a); err != nil {
		return &ErrTypedIntoDialog{Text: text}
	}
	return &ErrOnDialog{}
}

// rowIs: the free-text row shows this text and nothing else (a long one may
// be cut short with "…").
func rowIs(row, text string) bool {
	if row == "" {
		return false
	}
	return sameText(row, Redact(text)) || sameText(row, text)
}

// clearBox empties an input box that holds something other than the message
// it was typed into, and reports the message as not submitted.
func (t Typer) clearBox(text string) error {
	if emptied, _ := t.emptyBox(strings.Count(text, "\n")*2 + 6); emptied {
		return &ErrNotSubmitted{Msg: "the agent's input box held other text than the message, so it was cleared and nothing was submitted", Cleared: true}
	}
	return &ErrNotSubmitted{Msg: "the agent's input box holds other text than the message; it was not submitted"}
}

// emptyBox presses C-u at most presses times, one at a time: Claude Code
// deletes a paste chip, or one line, per press (measured on 2.1.325 through
// `claude attach`). It stops at a dialog, where keys would answer it.
func (t Typer) emptyBox(presses int) (emptied, dialog bool) {
	for i := 0; i < presses; i++ {
		if _, err := t.Tmux("send-keys", "-t", t.Pane, "C-u"); err != nil {
			return false, false
		}
		t.Sleep(submitPoll)
		box, known, dialog := t.look()
		if dialog || !known {
			return false, dialog
		}
		if box == "" {
			return true, false
		}
	}
	return false, false
}

func (t Typer) enter() error {
	_, err := t.Tmux("send-keys", "-t", t.Pane, "Enter")
	return err
}

// boxText is the input box as drawn, rows joined by one space ("" when the
// screen shows no box): what clearedDraftNote describes.
func (t Typer) boxText() string {
	screen, err := t.Tmux("capture-pane", "-e", "-p", "-t", t.Pane)
	if err != nil {
		return ""
	}
	_, spaced, _ := readBox(screen)
	return spaced
}

// clearedDraftMax is how many runes of a cleared text the sender is shown.
const clearedDraftMax = 40

// clearedDraftNote is what the sender is told was cleared from the box: one
// line, redacted, at most clearedDraftMax runes and "…". Nothing after a
// secret is shown: the box may have wrapped it over two rows, and its tail
// on the next row is not recognised as one.
func clearedDraftNote(box string) string {
	s := Redact(strings.Join(strings.Fields(box), " "))
	if i := strings.Index(s, "redacted»"); i >= 0 {
		end := i + len("redacted»")
		if end < len(s) {
			return truncateRunes(s[:end], clearedDraftMax) + "…"
		}
	}
	return truncateRunes(s, clearedDraftMax)
}

// ClearedDraftPrefix starts the line agcmd prints when it cleared other text
// from the box; the service reads it back (clearedDraftFrom).
const ClearedDraftPrefix = "cleared-draft: "

// clearedDraftFrom is the cleared-text note on agcmd's output, or "".
func clearedDraftFrom(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if d, ok := strings.CutPrefix(strings.TrimSpace(l), strings.TrimSpace(ClearedDraftPrefix)); ok {
			return truncateRunes(strings.TrimSpace(d), clearedDraftMax)
		}
	}
	return ""
}

// sendNote carries what one send did besides typing, to the reply that
// answers it: set by withSendNote, filled down the send path.
type sendNote struct {
	mu           sync.Mutex
	clearedDraft string
}

type sendNoteKey struct{}

// withSendNote gives ctx a note that the send path can fill.
func withSendNote(ctx context.Context) (context.Context, *sendNote) {
	n := &sendNote{}
	return context.WithValue(ctx, sendNoteKey{}, n), n
}

// noteClearedDraft records on ctx's note, if it has one, what was cleared.
func noteClearedDraft(ctx context.Context, draft string) {
	if n, ok := ctx.Value(sendNoteKey{}).(*sendNote); ok && draft != "" {
		n.mu.Lock()
		n.clearedDraft = draft
		n.mu.Unlock()
	}
}

// ClearedDraft is what was cleared from the box, "" when nothing was.
func (n *sendNote) ClearedDraft() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.clearedDraft
}

// look reads the input box and whether a dialog is open.
func (t Typer) look() (box string, known, dialog bool) {
	box, known, dialog, _ = t.lookScreen()
	return box, known, dialog
}

// lookScreen is look, and the screen it read.
func (t Typer) lookScreen() (box string, known, dialog bool, screen string) {
	screen, err := t.Tmux("capture-pane", "-e", "-p", "-t", t.Pane)
	if err != nil {
		return "", false, false, ""
	}
	box, known = inputBox(screen)
	return box, known, paneOnDialog(sgrRE.ReplaceAllString(screen, ""), t.Agy), screen
}

// quietBox reads the box until it has not changed for submitPoll twice over
// (a paste still landing is not finished), and returns it.
func (t Typer) quietBox(box string) string {
	for i := 0; i < int(submitAppear/submitPoll); i++ {
		t.Sleep(submitPoll)
		now, known, dialog := t.look()
		if dialog || !known || now == box {
			return now
		}
		box = now
	}
	return box
}

// doubledMessage: the box is the message repeated two times or more, which is
// what a paste taken late and its retry leave there.
func doubledMessage(box, text string) bool {
	m, b := shown(text), shown(box)
	if m == "" || len(b) <= len(m) || len(b)%len(m) != 0 {
		return false
	}
	return b == strings.Repeat(m, len(b)/len(m))
}

// retypeOnce empties a box that holds the message more than once, waits for it
// to stay empty (a third paste may still be landing, which is then the message
// to submit if it is exactly one copy), and types the message once more. The
// message is known in full, so nothing of the user's is lost; the box is read
// back after each step.
func (t Typer) retypeOnce(text string, tr *submitTrace) (string, error) {
	for round := 0; round < 3; round++ {
		emptied, dialog := t.emptyBox(strings.Count(text, "\n")*2 + 6 + 2*len([]rune(shown(text)))/40)
		if dialog {
			return "", &ErrOnDialog{}
		}
		if !emptied {
			return "", &ErrNotSubmitted{Msg: "the agent's input box held the message more than once and could not be emptied; it was not submitted"}
		}
		tr.cleared = true
		for waited := time.Duration(0); waited < submitQuiet; waited += submitPoll {
			t.Sleep(submitPoll)
		}
		box, known, dialog := t.look()
		if dialog {
			return "", t.takeBack(text)
		}
		if !known {
			return "", &ErrNotSubmitted{Msg: "the agent's input box could not be read after it was emptied; it was not submitted"}
		}
		if box != "" {
			// another paste landed meanwhile
			box = t.quietBox(box)
			if holdsMessage(box, text) {
				return box, nil
			}
			continue
		}
		tr.typed = true
		if err := t.Type(text); err != nil {
			return "", err
		}
		held, boxed, dialog := t.settled("", text)
		switch {
		case dialog:
			return "", t.takeBack(text)
		case !boxed || held == "":
			noteLateGaveUp(t.Pane, t.now())
			return "", &ErrNotSubmitted{Msg: "the agent CLI did not take the text (it may be starting or busy); it was not submitted", MayArrive: true}
		case holdsMessage(held, text):
			return held, nil
		}
		// still not exactly one copy: empty it and look again
	}
	return "", &ErrNotSubmitted{Msg: "the agent's input box still held the message more than once; it was emptied and nothing was submitted", Cleared: true}
}

// lateGaveUp remembers, per pane, when a paste was given up on without the box
// showing it. It lives in this process: the service types through its own
// Typers, so the retry that follows meets it.
var (
	lateMu     sync.Mutex
	lateGaveUp = map[string]time.Time{}
)

func noteLateGaveUp(pane string, at time.Time) {
	lateMu.Lock()
	defer lateMu.Unlock()
	if len(lateGaveUp) > 256 {
		clear(lateGaveUp)
	}
	lateGaveUp[pane] = at
}

// lateGaveUpOn: a paste for this pane was given up on and has not been seen
// since, however long ago.
func lateGaveUpOn(pane string) bool {
	lateMu.Lock()
	defer lateMu.Unlock()
	_, ok := lateGaveUp[pane]
	return ok
}

func forgetLateGaveUp(pane string) {
	lateMu.Lock()
	defer lateMu.Unlock()
	delete(lateGaveUp, pane)
}

func lateGaveUpRecently(pane string, now time.Time) bool {
	lateMu.Lock()
	defer lateMu.Unlock()
	at, ok := lateGaveUp[pane]
	age := now.Sub(at)
	return ok && age >= 0 && age <= submitLateWindow
}

// submitTrace is what one Submit did, for the journal line it ends with.
type submitTrace struct {
	boxBefore  int
	typed      bool
	waitedLate bool
	doubled    bool
	cleared    bool
}

// log writes one line per Submit: lengths and a short hash of the text, never
// the text. size is the pane as tmux reports it, rows the number of rows the
// box spans on that screen (more than one when a long message wraps).
func (tr *submitTrace) log(t Typer, text string, err error, took time.Duration) {
	sum := sha256.Sum256([]byte(shown(text)))
	outcome := "submitted"
	if err != nil {
		outcome = "error: " + trimErr(err.Error())
		if ns, ok := err.(*ErrNotSubmitted); ok {
			outcome = fmt.Sprintf("not submitted (cleared=%t may_arrive=%t): %s", ns.Cleared, ns.MayArrive, trimErr(ns.Msg))
		}
	}
	size, rows := "?", 0
	if t.Tmux != nil {
		if t.PaneSize != nil {
			size = t.PaneSize()
		}
		if screen, e := t.Tmux("capture-pane", "-e", "-p", "-t", t.Pane); e == nil {
			_, _, _, rows = readBoxRows(screen)
		}
	}
	log.Printf("submit: pane=%s text=%d runes sha=%s box_before=%d runes typed=%t waited_for_late_paste=%t doubled_repaired=%t cleared=%t pane_size=%s box_rows_now=%d took=%s result=%s",
		t.Pane, len([]rune(shown(text))), hex.EncodeToString(sum[:4]), tr.boxBefore, tr.typed, tr.waitedLate, tr.doubled, tr.cleared, size, rows, took.Round(time.Millisecond), outcome)
}

// mismatchKind names why a box is not the message, for the journal: doubled
// (the message twice or more), chip (a pasted picture in front) or other.
func mismatchKind(box, text string) string {
	switch {
	case doubledMessage(box, text):
		return "doubled"
	case strings.HasPrefix(box, "[Image#"):
		return "chip"
	}
	return "other"
}

var (
	sgrRE     = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	pastedRE  = regexp.MustCompile(`^\[Pastedtext#\d+(?:\+(\d+)lines)?\]$`)
	boxRuleRE = regexp.MustCompile(`^─{8,}`)
	// imageChipRE is a pasted picture in the box, white space removed
	imageChipRE = regexp.MustCompile(`^\[Image#\d+\]$`)
	imagePathRE = regexp.MustCompile(`(?i)^\S+\.(png|jpe?g|gif|webp)$`)
)

// inputBox is the text a Claude Code input box holds, without white space. The
// suggestion drawn dim in an empty box is not text. ok is false when the
// screen shows no such box.
func inputBox(screen string) (text string, ok bool) {
	text, _, ok = readBox(screen)
	return text, ok
}

// readBox is inputBox, and the box as drawn with its rows joined by a space.
func readBox(screen string) (text, spaced string, ok bool) {
	text, spaced, ok, _ = readBoxRows(screen)
	return text, spaced, ok
}

// readBoxRows is readBox, and the number of screen rows the box spans.
func readBoxRows(screen string) (text, spaced string, ok bool, rows int) {
	var all, bright []string
	dim := false
	for _, l := range strings.Split(screen, "\n") {
		var a, b strings.Builder
		pos := 0
		add := func(s string) {
			a.WriteString(s)
			if !dim {
				b.WriteString(s)
			}
		}
		for _, m := range sgrRE.FindAllStringSubmatchIndex(l, -1) {
			add(l[pos:m[0]])
			dim = sgrDim(l[m[2]:m[3]], dim)
			pos = m[1]
		}
		add(l[pos:])
		all, bright = append(all, a.String()), append(bright, b.String())
	}
	bottom := -1
	for i := len(all) - 1; i >= 0; i-- {
		if !boxRuleRE.MatchString(strings.TrimSpace(all[i])) {
			continue
		}
		if bottom < 0 {
			bottom = i
			continue
		}
		if i+1 >= bottom || !strings.HasPrefix(strings.TrimSpace(all[i+1]), "❯") {
			return "", "", false, 0
		}
		squash := func(ls []string) string {
			s := strings.Join(strings.Fields(strings.Join(ls, " ")), "")
			return strings.TrimPrefix(s, "❯")
		}
		box, full := squash(bright[i+1:bottom]), squash(all[i+1:bottom])
		// a drawn cursor takes the dim off the suggestion's first letter
		if len([]rune(box)) == 1 && len([]rune(full)) > 1 {
			return "", "", true, bottom - i - 1
		}
		spaced := strings.TrimSpace(strings.TrimPrefix(strings.Join(strings.Fields(strings.Join(bright[i+1:bottom], " ")), " "), "❯"))
		return box, spaced, true, bottom - i - 1
	}
	return "", "", false, 0
}

// sgrDim follows the dim attribute through one SGR sequence.
func sgrDim(params string, dim bool) bool {
	f := strings.Split(params, ";")
	for i := 0; i < len(f); i++ {
		switch f[i] {
		case "", "0", "22":
			dim = false
		case "2":
			dim = true
		case "38", "48", "58": // a colour: 5;n or 2;r;g;b
			if i+1 < len(f) && f[i+1] == "5" {
				i += 2
			} else if i+1 < len(f) && f[i+1] == "2" {
				i += 4
			}
		}
	}
	return dim
}

// holdsMessage reports that the box already holds exactly this message, in
// full or as the block a long paste is folded into.
func holdsMessage(box, text string) bool {
	if box == "" {
		return false
	}
	if b := shown(box); b != "" && b == shown(text) {
		return true
	}
	// a pasted path to a picture is attached, and shows as "[Image #1]"
	if imageChipRE.MatchString(box) && imagePathRE.MatchString(text) {
		return true
	}
	m := pastedRE.FindStringSubmatch(box)
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1])
	return n == strings.Count(text, "\n")
}

// shown is s as the input box is read back from the screen: no white space,
// and none of the characters tmux 3.6 does not draw, such as a zero-width
// space, a joiner or a skin tone, and composed as the screen composes it: an
// "e" and a combining accent come back as "é" (measured with Claude Code
// 2.1.332 in tmux 3.6 on example-aiagent-host-2, 2026-12-05). Enter sends what the CLI
// holds, not what is drawn.
func shown(s string) string {
	return norm.NFC.String(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Variation_Selector, r) || (r >= 0x1F3FB && r <= 0x1F3FF) {
			return -1
		}
		return r
	}, s))
}

// boxDiff says, for the journal, where a box read back differs from the
// message: lengths, and a short redacted stretch of each from the first
// difference, so the next mismatch can be read without the screen.
func boxDiff(box, text string) string {
	b, m := []rune(shown(box)), []rune(shown(text))
	i := 0
	for i < len(b) && i < len(m) && b[i] == m[i] {
		i++
	}
	near := func(r []rune) string {
		from := max(0, i-12)
		return truncateRunes(Redact(string(r[from:min(len(r), i+28)])), 60)
	}
	return fmt.Sprintf("box %d runes, message %d runes, first difference at %d: box %q, message %q",
		len(b), len(m), i, near(b), near(m))
}

// submit is Submit for the service's own tmux (the relay).
//
// The text goes in as one bracketed paste, never as typed keys: Claude Code
// takes a burst of more than 800 typed characters for an unbracketed paste and
// keeps only the part that came after its first read, so a message with nine
// attachment lines reached the agent as "15ab6f9.png", "ng" or "g" (owner,
// 2026-12-04). A bracketed paste arrives whole, multi-line and Thai intact,
// folded into "[Pasted text #1 +N lines]" when it is long.
func (c *Collector) submit(ctx context.Context, pane, text string) error {
	tmux := func(args ...string) (string, error) { return c.tmux(ctx, args...) }
	return Typer{Tmux: tmux, Sleep: c.sleep, Pane: pane, Type: func(s string) error {
		return c.pasteToPane(ctx, pane, s)
	}, PaneSize: PaneSizeFrom(tmux, pane), OnCleared: func(d string) { noteClearedDraft(ctx, d) }}.Submit(text)
}
