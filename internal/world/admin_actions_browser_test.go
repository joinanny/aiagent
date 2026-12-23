//go:build browser

// The requests rooms ask the admin for, as the owner and a room's user see
// them, at a desktop and a phone width.
//
//	SHOTS=/tmp/shots go test -tags browser -run TestAdminActionsInBrowser ./internal/world/ -count=1
package world

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestAdminActionsInBrowser(t *testing.T) {
	e, _, o := osUserEnv(t)
	admin, err := e.store.Enable("t")
	if err != nil {
		t.Fatal(err)
	}
	_, user, err := e.store.AddUser("room-a", "room-a")
	if err != nil {
		t.Fatal(err)
	}
	inst := roomInstance(t, o, "room-a")
	writeMergeRepos(t, e.store.dir, testMergeRepos)
	file := func(branch string) *Review {
		t.Helper()
		repo := filepath.Join(inst.home, "work", "aiagent")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := FileReview(inst.home, "Export "+branch, "Adds the export button", "95126f47-94c8-456d-9334-ab3a9746951d", "claudeCode", inst.home,
			&ReviewCode{Repo: repo, Branch: branch, Commit: actionCommit, Base: strings.Repeat("a", 40)}, []byte("<main><p>The work.</p></main>"), inst.now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	page := file("feat/export-a-rather-long-branch-name-that-must-wrap-on-a-phone")
	// one that failed and one still waiting, for the list
	failed := mustAdd(t, e.svc.actions, actionRequest("room-a", 2, "fix/failed-one"))
	other := mustAdd(t, e.svc.actions, actionRequest("room-a", 3, "feat/to-reject"))
	if _, err := e.svc.actions.approve(failed.ID, actionCommit, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.actions.move(failed.ID, actionFailed, []string{actionApproved}, func(a *AdminAction) { a.FailCode = "pipeline" }); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = e.app.Shutdown() })
	base := "http://" + ln.Addr().String()
	p := startChrome(t)

	width := func(w, h int) {
		p.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": w < 700})
	}
	shot := func(name string) {
		dir := os.Getenv("SHOTS")
		if dir == "" {
			return
		}
		var out struct{ Data string }
		_ = json.Unmarshal(p.call(t, "Page.captureScreenshot", map[string]any{"format": "png"}), &out)
		b, _ := base64.StdEncoding.DecodeString(out.Data)
		if err := os.WriteFile(filepath.Join(dir, name+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// nothing is wider than the window, the dialog and its cards included
	fits := func(what string) {
		t.Helper()
		var wide []string
		p.eval(t, `[...document.querySelectorAll('.actionCard, .actionCard *, #reviewSide')].filter(e => e.offsetParent && (e.getBoundingClientRect().right > innerWidth + 1 || e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).overflowX === 'visible' && e.clientWidth > 0)).map(e => e.tagName + '.' + e.className).slice(0, 8)`, &wide)
		if len(wide) > 0 {
			t.Errorf("%s: wider than its place: %v", what, wide)
		}
	}
	click := func(scope, label string) {
		t.Helper()
		expr := fmt.Sprintf(`[...document.querySelectorAll(%q)].find(b => b.textContent.trim() === %q && !b.disabled && b.offsetParent)`, scope+" button", label)
		p.waitFor(t, "the "+label+" button", expr)
		nextWrite(e) // one write a second is the service's limit, not this test's subject
		p.eval(t, "("+expr+").click(), true", nil)
	}
	statusIs := func(id, want string) {
		t.Helper()
		p.waitFor(t, want, fmt.Sprintf(`(st.actions || []).some(a => a.id === %q && a.status === %q)`, id, want))
	}

	width(1280, 900)
	p.signIn(t, base, admin)
	p.eval(t, "setView('review'), true", nil)
	p.waitFor(t, "the requests", "document.body.innerText.includes('Requests for the admin') && (st.reviews || []).length === 1")
	fits("owner list, desktop")
	shot("owner-list-desktop")

	// pass the page in the dialog: a request for the shown commit appears
	p.eval(t, fmt.Sprintf("openReview(%q), true", page.ID), nil)
	p.waitFor(t, "the commit on screen", fmt.Sprintf("$('reviewSide').innerText.includes(%q)", actionCommit))
	click("#reviewSide", "Copy the message")
	p.waitFor(t, "the new request", fmt.Sprintf("(st.actions || []).some(a => a.reviewId === %q && a.status === 'pending')", page.ID))
	var made string
	p.eval(t, fmt.Sprintf("st.actions.find(a => a.reviewId === %q).id", page.ID), &made)
	p.eval(t, fmt.Sprintf("$('reviewDlg').close(), openReview(%q), true", page.ID), nil)
	p.waitFor(t, "its card", "$('reviewSide').querySelector('.actionCard')")
	fits("owner dialog, desktop")
	shot("owner-dialog-pending-desktop")
	click("#reviewSide", "Approve the MR")
	statusIs(made, "approved")
	writeFile(t, bundlePath(e.store.dir, made), "fetched")
	dispatch(e) // no admin session is pinned: it says why it waits
	p.eval(t, "$('reviewDlg').close(), reloadReviews()", nil)
	p.waitFor(t, "why it waits", "document.body.innerText.includes('No pinned admin session is running')")

	// reject needs a reason; retry asks first
	scope := "#review"
	click(scope, "Reject")
	p.waitFor(t, "the ask for a reason", "$('banner').textContent.includes('Say why first')")
	p.eval(t, `(() => { const ta = [...document.querySelectorAll('#review .actionCard.pending textarea')].find(x => x.offsetParent); ta.value = 'not this week'; ta.dispatchEvent(new Event('input')); return true })()`, nil)
	click(scope, "Reject")
	statusIs(other.ID, "rejected")
	p.eval(t, `(() => { const card = [...document.querySelectorAll('#review .actionCard.failed')].find(x => x.offsetParent); [...card.querySelectorAll('button')].find(b => b.textContent === 'Send again').click(); return true })()`, nil)
	p.waitFor(t, "the question", "$('confirm').open")
	shot("owner-retry-confirm-desktop")
	nextWrite(e)
	p.eval(t, "$('confirmOk').click(), true", nil)
	statusIs(failed.ID, "approved")

	// a page passed earlier without a request: asked for here, then approved
	// with a UAT deploy
	late := file("feat/passed-before-requests-existed")
	if _, _, err := inst.col.DecideReview(context.Background(), late.ID, "approve", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	e.svc.forgetRoomReviews()
	p.eval(t, "$('reviewDlg').close(), st.revAt = 0, reloadReviews()", nil)
	p.waitFor(t, "the passed page", fmt.Sprintf("(st.reviews || []).some(r => r.id === %q && r.status === 'approved')", late.ID))
	p.eval(t, fmt.Sprintf("openReview(%q), true", late.ID), nil)
	p.waitFor(t, "one way to ask", "[...$('reviewSide').querySelectorAll('.handOver')].filter(x => x.offsetParent).length === 1")
	shot("owner-ask-merge-desktop")
	click("#reviewSide", "Make the request")
	p.waitFor(t, "its card in the dialog", "$('reviewSide').querySelector('.actionCard .uatPick input')")
	p.eval(t, "$('reviewSide').querySelector('.uatPick input').click(), true", nil)
	shot("owner-approve-uat-desktop")
	click("#reviewSide", "Approve the MR")
	p.waitFor(t, "the UAT choice kept", fmt.Sprintf("(st.actions || []).some(a => a.reviewId === %q && a.status === 'approved' && a.deployUat)", late.ID))
	p.eval(t, "$('reviewDlg').close(), true", nil)

	// what ended is out of the list until "All" is chosen, and out again after
	choose := func(who, value string) {
		t.Helper()
		p.eval(t, fmt.Sprintf(`(() => { const s = document.querySelector('#review .revFilter'); s.value = %q; s.dispatchEvent(new Event('change')); return true })()`, value), nil)
		p.waitFor(t, who+": the choice "+value, fmt.Sprintf("document.querySelector('#review .revFilter').value === %q", value))
	}
	history := func(who string) {
		t.Helper()
		shown := func(want bool) {
			t.Helper()
			p.waitFor(t, fmt.Sprintf("%s: finished work shown = %v", who, want),
				fmt.Sprintf("!!document.querySelector('#review .revItem.approved') === %v && !!document.querySelector('#review .actionCard.rejected') === %v", want, want))
		}
		shown(false)
		shot(who + "-waiting-only")
		choose(who, "all")
		shown(true)
		// a poll without news leaves the choice alone, or an open one would shut
		p.eval(t, "window.revSel = document.querySelector('#review .revFilter'), render(), render(), true", nil)
		var same bool
		p.eval(t, "window.revSel === document.querySelector('#review .revFilter')", &same)
		if !same {
			t.Errorf("%s: a refresh without news replaced the choice", who)
		}
		fits(who + ", all")
		shot(who + "-all")
		choose(who, "open")
		shown(false)
	}
	p.eval(t, "setView('review'), true", nil)
	history("owner-desktop")

	width(390, 844)
	p.eval(t, "setView('review'), true", nil)
	p.waitFor(t, "the list", "document.querySelector('.actionCard')")
	fits("owner list, phone")
	shot("owner-list-phone")
	history("owner-phone")
	p.eval(t, fmt.Sprintf("openReview(%q), true", page.ID), nil)
	p.waitFor(t, "its card", "$('reviewDlg').open && $('reviewSide').querySelector('.actionCard')?.offsetHeight > 0")
	p.eval(t, "$('reviewSide').querySelector('.actionCard').scrollIntoView({ block: 'center' }), true", nil)
	fits("owner dialog, phone")
	shot("owner-dialog-phone")

	// the room's user sees the cards with no buttons, and can open the page
	for name, size := range map[string][2]int{"desktop": {1280, 900}, "phone": {390, 844}} {
		width(size[0], size[1])
		p.signIn(t, base, user)
		p.eval(t, "setView('review'), true", nil)
		p.waitFor(t, "the requests", "document.querySelector('#review .actionCard')")
		var n int
		p.eval(t, "document.querySelectorAll('.actionCard button, .actionCard textarea').length", &n)
		if n != 0 {
			t.Errorf("%s: a user sees %d controls on the cards", name, n)
		}
		history("user-" + name)
		fits("user list, " + name)
		shot("user-list-" + name)
		p.eval(t, fmt.Sprintf("openReview(%q), true", page.ID), nil)
		p.waitFor(t, "the page", "$('reviewDlg').open && $('reviewSide').innerText.includes('Copy the message')")
		fits("user dialog, " + name)
		shot("user-dialog-" + name)
	}
	// the user passes their own work: the admin gets a request marked as such
	own := file("feat/passed-by-the-room")
	e.svc.forgetRoomReviews()
	width(1280, 900)
	p.eval(t, "$('reviewDlg').close(), st.revAt = 0, reloadReviews()", nil)
	p.waitFor(t, "the open page", fmt.Sprintf("(st.reviews || []).some(r => r.id === %q && r.status === 'open')", own.ID))
	p.eval(t, fmt.Sprintf("openReview(%q), true", own.ID), nil)
	p.waitFor(t, "the page's items read", "$('reviewSide').innerText.includes('Accept and close')")
	shot("user-review-own-desktop")
	click("#reviewSide", "Copy the message")
	p.waitFor(t, "the request", fmt.Sprintf("(st.actions || []).some(a => a.reviewId === %q && a.status === 'pending' && a.passedBy === 'room')", own.ID))
	p.signIn(t, base, admin)
	p.eval(t, "setView('review'), true", nil)
	p.waitFor(t, "the mark on the admin's card", "document.querySelector('#review .actionCard.pending .passedByRoom')")
	fits("owner list with the room's own pass")
	shot("owner-list-passed-by-room")
	click("#review", "Open the review and code changes")
	p.waitFor(t, "its review", "$('reviewDlg').open && $('reviewSide').querySelector('.uatPick')")
	if s := p.consoleText(); strings.Contains(s, "Uncaught") {
		t.Errorf("console: %s", s)
	}
}
