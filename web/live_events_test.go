package web

import (
	"strings"
	"testing"
)

// The page polled /snapshot and friends every few seconds and redrew
// everything, and the place the owner was reading jumped (owner, 2026-11-29).
// It now follows GET /api/events with a real browser EventSource: first
// POSTing /api/events/ticket with X-Aiagent-Token for a single-use ticket,
// opening EventSource with ?ticket=, closing on error so the browser never
// retries a used ticket, refetching only what an event names, and falling back
// to the poll while the stream is down.
func TestPageFollowsTheLiveStream(t *testing.T) {
	app := readWebFile(t, "app.js")
	run := jsFunc(t, app, "runEvents")
	if !strings.Contains(run, "fetch('/aiagent/api/events/ticket'") || !strings.Contains(run, "method: 'POST'") || !strings.Contains(run, "headers: authHeaders()") {
		t.Errorf("runEvents must POST /aiagent/api/events/ticket with authHeaders() (the X-Aiagent-Token header, and X-Aiagent-As)")
	}
	if !strings.Contains(run, "new EventSource('/aiagent/api/events?ticket=' + encodeURIComponent(ticket))") {
		t.Errorf("runEvents must open a real browser EventSource with the one-time ticket")
	}
	for _, evName := range []string{"'hello'", "'snapshot'", "'session'", "'reviews'", "'tasks'", "'pm'", "'policy'", "'error'"} {
		if !strings.Contains(run, evName) {
			t.Errorf("runEvents must listen for %s on the EventSource", evName)
		}
	}
	if !strings.Contains(run, "es.addEventListener(") || !strings.Contains(run, "es.close()") {
		t.Errorf("runEvents must handle events via addEventListener and close the EventSource on error so it never auto-reconnects with a used ticket")
	}
	if strings.Contains(app, "getReader()") || strings.Contains(app, "ReadableStream") || strings.Contains(app, "TextDecoder") {
		t.Errorf("the old fetch/ReadableStream SSE reader should be removed now that EventSource is used")
	}
	if !strings.Contains(run, "Math.pow(2, ev.fails)") || !strings.Contains(run, "setTimeout(poll, pollMs)") {
		t.Errorf("a dropped stream must reconnect with backoff and put the normal poll back")
	}
	if !strings.Contains(jsFunc(t, app, "stopEvents"), "st.ev.es.close()") {
		t.Errorf("stopEvents must close the open EventSource")
	}
	if !strings.Contains(authHeadersFn(t, app), "'X-Aiagent-Token'") {
		t.Errorf("authHeaders must carry X-Aiagent-Token")
	}

	on := jsFunc(t, app, "onEvent")
	for _, want := range []string{"'hello'", "'snapshot'", "'reviews'", "'tasks'", "'pm'", "'policy'", "'session'", "updateChat()"} {
		if !strings.Contains(on, want) {
			t.Errorf("onEvent must handle %s", want)
		}
	}
	if !strings.Contains(on, "st.sel.id === d.id") {
		t.Errorf("a session event refetches only the open chat it names")
	}

	poll := jsFunc(t, app, "poll")
	if !strings.Contains(poll, "ensureEvents()") || !strings.Contains(poll, "streamUp() ? safetyMs : pollMs") {
		t.Errorf("poll must open the stream and slow to the safety poll while it is up")
	}
	if !strings.Contains(app, "const safetyMs = 60000") {
		t.Errorf("the safety poll is 60 s")
	}
	// viewing a room as admin is a different stream
	if !strings.Contains(jsFunc(t, app, "ensureEvents"), "st.ev.as === st.as") {
		t.Errorf("ensureEvents must reconnect when st.as changes")
	}
	if !strings.Contains(jsFunc(t, app, "showLogin"), "stopEvents()") {
		t.Errorf("signing out must close the stream")
	}
}

// EventSource opens with a single-use ticket from POST /events/ticket; the
// real access token (st.token) must never be placed in any URL.
func TestEventSourceUsesTicketAndNeverPutsTokenInURL(t *testing.T) {
	app := readWebFile(t, "app.js")
	run := jsFunc(t, app, "runEvents")
	if !strings.Contains(run, "new EventSource('/aiagent/api/events?ticket=' + encodeURIComponent(ticket))") {
		t.Errorf("app.js must open EventSource with ?ticket=")
	}
	for _, bad := range []string{
		"?token=",
		"&token=",
		"encodeURIComponent(st.token)",
		"+ st.token",
		"${st.token}",
	} {
		if strings.Contains(app, bad) {
			t.Errorf("app.js must never put the token in a URL (found %q)", bad)
		}
	}
	if strings.Contains(run, "st.token") {
		t.Errorf("runEvents must not reference st.token directly; send it only via authHeaders() on POST /events/ticket")
	}
}

// A refresh keeps the reader's place: the list keeps unchanged nodes, the
// inspector keeps its chat, and the chat appends instead of rebuilding.
func TestRefreshKeepsTheReadersPlace(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "renderList"), "patch(box,") {
		t.Errorf("renderList must patch the list, not rebuild it")
	}
	if !strings.Contains(jsFunc(t, app, "patch"), "box.scrollTop = top") {
		t.Errorf("patch must keep the box's scroll")
	}
	insp := jsFunc(t, app, "renderInspector")
	if !strings.Contains(insp, "replaceWith(keepLog)") || !strings.Contains(insp, "updateChat(!keepLog)") {
		t.Errorf("a redrawn panel of the same session must keep its chat log and not jump to the foot")
	}
	chat := jsFunc(t, app, "updateChat")
	if strings.Contains(chat, "msgs.map(") || !strings.Contains(chat, "drawMessages(log, msgs)") || !strings.Contains(chat, "!log.querySelector('.msg')") {
		t.Errorf("updateChat must not rebuild the whole log")
	}
	if !strings.Contains(chat, "chatEdit(log, () => drawMessages(log, msgs))") || !strings.Contains(jsFunc(t, app, "chatEdit"), "if (log._follow) log.scrollTop = log.scrollHeight") {
		t.Errorf("the chat follows new messages only for a reader at the bottom")
	}
	draw := jsFunc(t, app, "drawMessages")
	if !strings.Contains(draw, "log.append(msgNode(m))") || !strings.Contains(draw, "log.scrollTop = Math.max(0, log.scrollTop - (before - log.scrollHeight))") {
		t.Errorf("drawMessages must append new messages and keep the place when old ones leave the window")
	}
}

// The owner could not tell the live stream from the poll: both showed nothing
// (the mark hides while all is well), so a stream that never came up through
// the tunnel looked the same as one that did (owner, 2026-11-29). The mark now
// says so while the page is only polling. A hidden tab gives its stream back,
// so tabs left open elsewhere do not hold the token's few stream slots.
func TestPageShowsWhenItIsOnlyPolling(t *testing.T) {
	app := readWebFile(t, "app.js")
	conn := jsFunc(t, app, "renderConn")
	if !strings.Contains(conn, "'conn ok poll'") || !strings.Contains(conn, "tr('ไม่สด · อัปเดตทุก 4 วิ')") {
		t.Errorf("renderConn must say the page is polling when the stream is not up")
	}
	if !strings.Contains(conn, "st.ev.fails > 0") {
		t.Errorf("the poll mark waits for a failed attempt, so a page load does not flash it")
	}
	if !strings.Contains(jsFunc(t, app, "ensureEvents"), "document.hidden") {
		t.Errorf("a hidden tab must not open a stream")
	}
	if !strings.Contains(app, "if (document.hidden) stopEvents()") {
		t.Errorf("a tab that goes hidden must close its stream")
	}
	css := readWebFile(t, "styles.css")
	if !strings.Contains(css, ".conn.ok.poll") {
		t.Errorf("styles.css must style the poll mark")
	}
}

// Tasks, PM and policy are on the live stream now too, so while the stream is
// up no view keeps a 4-second poll timer, and each event refetches only the
// resource that changed.
func TestLiveStreamStopsFourSecondPollingForEveryView(t *testing.T) {
	app := readWebFile(t, "app.js")
	poll := jsFunc(t, app, "poll")
	if !strings.Contains(poll, "st.timer = setTimeout(poll, document.hidden ? 30000 : streamUp() ? safetyMs : pollMs)") {
		t.Errorf("poll must use safetyMs whenever streamUp() is true, for every view")
	}
	for _, viewCheck := range []string{"const board =", "!board", "st.view === 'map'", "st.view === 'review'"} {
		if strings.Contains(poll, viewCheck) {
			t.Errorf("poll must not keep any view on the 4-second timer while the stream is live (found %q)", viewCheck)
		}
	}
	// Only poll() itself, runEvents()'s disconnect fallback and relayEventsStatus() (the same fallback for the
	// Relay (test) stream, V6 slice W3) may arm pollMs.
	if n := strings.Count(app, "pollMs"); n != 4 {
		t.Errorf("expected pollMs only in its const, poll(), runEvents() and relayEventsStatus() fallbacks (4 uses), found %d", n)
	}
	if !strings.Contains(jsFunc(t, app, "relayEventsStatus"), "setTimeout(poll, pollMs)") {
		t.Errorf("a relay stream that is down must put the poll back to its normal pace")
	}

	on := jsFunc(t, app, "onEvent")
	for _, pair := range [][2]string{
		{"'snapshot'", "refreshSnapshot"},
		{"'reviews'", "reloadReviews"},
		{"'tasks'", "refreshTasks"},
		{"'pm'", "refreshPM"},
		{"'policy'", "refreshPolicy"},
	} {
		if !strings.Contains(on, pair[0]) || !strings.Contains(on, pair[1]) {
			t.Errorf("onEvent must route %s to %s instead of a full poll", pair[0], pair[1])
		}
	}
	// Each event handler refetches only its own endpoint.
	for _, tc := range []struct {
		fn, want string
		forbid   []string
	}{
		{"refreshSnapshot", "api('/snapshot')", []string{"/reviews", "/tasks", "/pm", "/policy", "loadBoard"}},
		{"reloadReviews", "api('/reviews')", []string{"/snapshot", "/tasks", "/pm", "/policy", "loadBoard"}},
		{"refreshTasks", "fetchTasks()", []string{"/snapshot", "/reviews", "/pm", "/policy", "loadBoard"}},
		{"refreshPM", "fetchPM()", []string{"/snapshot", "/reviews", "/tasks", "/policy", "loadBoard"}},
		{"refreshPolicy", "fetchPolicy()", []string{"/snapshot", "/reviews", "/tasks", "/pm", "loadBoard"}},
	} {
		body := jsFunc(t, app, tc.fn)
		if !strings.Contains(body, tc.want) {
			t.Errorf("%s must call %s", tc.fn, tc.want)
		}
		for _, bad := range tc.forbid {
			if strings.Contains(body, bad) {
				t.Errorf("%s must not fetch %s", tc.fn, bad)
			}
		}
	}

	// Redrawing overview or the task board must use cached data instead of
	// refetching /policy or /tasks on every snapshot render.
	if strings.Contains(jsFunc(t, app, "policyBox"), "api('/policy')") {
		t.Errorf("policyBox must read st.policy instead of fetching /policy on every render")
	}
	if strings.Contains(jsFunc(t, app, "renderTasks"), "api('/tasks')") {
		t.Errorf("renderTasks must read st.tasks instead of fetching /tasks on every render")
	}
}

func authHeadersFn(t *testing.T, app string) string {
	t.Helper()
	i := strings.Index(app, "function authHeaders")
	if i < 0 {
		t.Fatal("authHeaders not found")
	}
	return app[i : i+strings.Index(app[i:], "\n")]
}
