package world

import (
	"context"
	"errors"
	"testing"
	"time"
)

// One failed `claude agents` (a slow start of its node process, a daemon
// being replaced) used to empty the agent view for ten seconds: a done or
// parked background job, which has no process, left the list, and a send
// to it in that window was "no open session". The last good list is kept
// for a while instead.
func TestAFailedAgentViewReadKeepsBackgroundJobsListed(t *testing.T) {
	const id = "cdcd3434-0000-0000-0000-000000000000"
	e := newEnv(t)
	e.runner.agentsJSON = `[{"id":"cdcd3434","sessionId":"` + id + `","name":"my-app job","kind":"background","state":"done"}]`
	find := func() (Session, bool) {
		for _, s := range e.col.Snapshot(context.Background()).Sessions {
			if s.SessionID == id {
				return s, true
			}
		}
		return Session{}, false
	}
	if _, ok := find(); !ok {
		t.Fatal("job not listed at first")
	}
	e.runner.agentsErr = errors.New("signal: killed")
	e.now = e.now.Add(daemonTTL + time.Second)
	e.col.invalidate() // a send does this before it looks the session up
	got, ok := find()
	if !ok || got.Kind != "bg" || got.AgentState != "done" {
		t.Fatalf("after a failed read: listed=%v %+v", ok, got)
	}
	// a list that cannot be read for long is not trusted forever
	e.now = e.now.Add(daemonStale + time.Second)
	e.col.invalidate()
	if _, ok := find(); ok {
		t.Fatal("a stale list was kept past daemonStale")
	}
}
