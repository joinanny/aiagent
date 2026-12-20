package web

import (
	"strings"
	"testing"
)

// A background job the CLI still lists as done is shown as completed, in its
// own group, and is not put in the ended list. (Pinned by string checks: the
// web logic has no JS runner.)
func TestDoneBackgroundJobIsNotInEndedList(t *testing.T) {
	app := readWebFile(t, "app.js")
	if !strings.Contains(jsFunc(t, app, "cliDone"), "sess.kind === 'bg' && sess.agentState === 'done'") {
		t.Errorf("cliDone must match bg jobs whose agentState is done")
	}
	list := jsFunc(t, app, "renderList")
	if !strings.Contains(list, "!usable(x) && !cliDone(x)") {
		t.Errorf("the ended list must exclude done bg jobs")
	}
	if !strings.Contains(list, "filter(cliDone)") {
		t.Errorf("done bg jobs need their own completed group")
	}
	if !strings.Contains(jsFunc(t, app, "sessionCard"), "cliDone(sess) ? statusLabel.completed") {
		t.Errorf("a done bg job card must read completed")
	}
	if !strings.Contains(jsFunc(t, app, "stateText"), "cliDone(sess)") {
		t.Errorf("stateText must read completed for a done bg job")
	}
}
