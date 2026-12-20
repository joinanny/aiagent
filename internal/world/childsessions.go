// internal/world/childsessions.go
//
// Child sessions: a session another session opened, for its own work. It is
// folded under the session that opened it the way a sub-agent is: it is not a
// row of the list, a villager, a Dashboard row or a push of its own; its
// parent says how many it opened and lists each with a few facts. The session
// itself is still a session (it can be opened, messaged, stopped by id).
//
// A session's parent is the AIAGENT_PARENT_SESSION variable it was started
// with, read from
//
//   - its tmux session's environment (`tmux new-session -e
//     AIAGENT_PARENT_SESSION=<id> …`; delegate's new_session sets it), which
//     works on every host, and
//   - on Linux, its agent process's own environment (/proc/<pid>/environ).
//     macOS does not let one process read another's environment.
//
// What is learnt is kept (session-parents.json), so a child that has ended is
// still counted under its parent on the Dashboard.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	ParentSessionEnv   = "AIAGENT_PARENT_SESSION"
	sessionParentsFile = "session-parents.json"
	sessionParentsMax  = 1000
	childListMax       = 12
)

var parentIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)

// ChildSession is what a parent shows of a session it opened.
type ChildSession struct {
	SessionID   string     `json:"sessionId"`
	Name        string     `json:"name"`
	Agent       string     `json:"agent"`
	Status      string     `json:"status"`
	Live        bool       `json:"live"`
	Title       string     `json:"title,omitempty"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	LastEventAt *time.Time `json:"lastEventAt,omitempty"`
}

// ChildTally counts a parent's child sessions.
type ChildTally struct {
	Running int `json:"running"`
	Done    int `json:"done"`
}

type parentPane struct {
	session string
	created string
	pid     int
}

// markParents sets ParentSession on the sessions started with one, or put
// under one by the admin (adopt.go), and remembers it. The parent is named by
// its full id: a short one (the id `claude attach` knows a background job by,
// which an admin session passes on) is looked up among the sessions.
func (c *Collector) markParents(ctx context.Context, sessions []Session, pt procTable) {
	var panes []parentPane
	panesRead := false
	adopted := c.adoptions()
	for i := range sessions {
		ss := &sessions[i]
		parent, chosen := adopted[ss.SessionID]
		if !chosen && ss.Live && ss.Pid > 1 {
			parent = c.procParentEnv(ss.Pid)
			if parent == "" {
				if !panesRead {
					panes, panesRead = c.tmuxPanes(ctx), true
				}
				for _, p := range panes {
					if p.pid > 1 && pt.descendsFrom(ss.Pid, p.pid) {
						parent = c.tmuxParentEnv(ctx, p)
						break
					}
				}
			}
		}
		parent = resolveParent(sessions, parent)
		if parent != "" && parent != ss.SessionID && parentIDRE.MatchString(parent) {
			ss.ParentSession = parent
		}
	}
	c.rememberParents(sessions, adopted)
}

// resolveParent names a parent by the full id of the session it is: the id
// itself, or the one session whose id or background job starts with it (eight
// characters at least). Anything else is returned as it is.
func resolveParent(sessions []Session, parent string) string {
	if len(parent) < 8 {
		return parent
	}
	found := ""
	for i := range sessions {
		ss := &sessions[i]
		if ss.SessionID == parent {
			return parent
		}
		if strings.HasPrefix(ss.SessionID, parent) || ss.jobShort() == parent {
			if found != "" && found != ss.SessionID {
				return parent // two match: name none
			}
			found = ss.SessionID
		}
	}
	if found == "" {
		return parent
	}
	return found
}

// procParentEnv reads the variable from /proc/<pid>/environ (Linux).
func (c *Collector) procParentEnv(pid int) string {
	if c.ProcRoot == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(c.ProcRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	for _, kv := range bytes.Split(b, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte(ParentSessionEnv+"=")); ok {
			return string(v)
		}
	}
	return ""
}

func (c *Collector) tmuxPanes(ctx context.Context) []parentPane {
	if c.TmuxPath == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := c.Runner.Run(ctx, c.TmuxPath, "list-panes", "-a", "-F", "#{session_name}\t#{session_created}\t#{pane_pid}")
	if err != nil {
		return nil
	}
	var panes []parentPane
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p := strings.Split(line, "\t")
		if len(p) != 3 {
			continue
		}
		pid, err := strconv.Atoi(p[2])
		if err != nil {
			continue
		}
		panes = append(panes, parentPane{session: p[0], created: p[1], pid: pid})
	}
	return panes
}

// tmuxParentEnv reads the variable from the tmux session's environment, once
// per tmux session (a name reused later is a new session: its created time
// differs).
func (c *Collector) tmuxParentEnv(ctx context.Context, p parentPane) string {
	key := p.session + "\x00" + p.created
	if v, ok := c.tmuxParents[key]; ok {
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	v := ""
	out, err := c.Runner.Run(ctx, c.TmuxPath, "show-environment", "-t", "="+p.session, ParentSessionEnv)
	if err == nil {
		if s, ok := strings.CutPrefix(strings.TrimSpace(string(out)), ParentSessionEnv+"="); ok {
			v = s
		}
	}
	if c.tmuxParents == nil || len(c.tmuxParents) > 500 {
		c.tmuxParents = map[string]string{}
	}
	c.tmuxParents[key] = v
	return v
}

func (c *Collector) sessionParentsPath() string {
	return filepath.Join(c.stateDir(), sessionParentsFile)
}

// SessionParents maps every child session seen to its parent. A session the
// admin moved back to the list maps to "".
func (c *Collector) SessionParents() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(c.sessionParentsPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	for id, p := range c.adoptions() {
		if p == "" || m[id] == "" {
			m[id] = p
		}
	}
	return m
}

func (c *Collector) rememberParents(sessions []Session, adopted map[string]string) {
	if c.stateDir() == "" {
		return
	}
	m := c.learntParents()
	changed := false
	for _, ss := range sessions {
		if p, ok := adopted[ss.SessionID]; ok && p == "" {
			if _, had := m[ss.SessionID]; had {
				delete(m, ss.SessionID)
				changed = true
			}
			continue
		}
		if ss.ParentSession == "" {
			continue
		}
		if m[ss.SessionID] != ss.ParentSession {
			m[ss.SessionID] = ss.ParentSession
			changed = true
		}
	}
	if !changed {
		return
	}
	if len(m) > sessionParentsMax {
		// rare; start over with the ones running now
		m = map[string]string{}
		for _, ss := range sessions {
			if ss.ParentSession != "" {
				m[ss.SessionID] = ss.ParentSession
			}
		}
	}
	b, _ := json.Marshal(m)
	tmp := c.sessionParentsPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, c.sessionParentsPath())
	}
}

// learntParents is what the variable named, as remembered.
func (c *Collector) learntParents() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(c.sessionParentsPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func childOf(ss Session) ChildSession {
	status := ss.Status
	if !ss.Live {
		status = "finished"
	}
	return ChildSession{SessionID: ss.SessionID, Name: sessionLabel(&ss), Agent: agentOf(&ss), Status: status, Live: ss.Live,
		Title: ss.Title, StartedAt: ss.StartedAt, LastEventAt: ss.LastEventAt}
}

// topOf follows a session's parents up to the session at the top: the one
// with none. child says it has a parent at all. A listed session's own
// ParentSession speaks first (an admin moving it back to the list clears it);
// a session not listed or not running has the remembered one.
func topOf(sessions []Session, parents map[string]string, id string) (top string, child bool) {
	own := map[string]string{}
	for i := range sessions {
		if p := sessions[i].ParentSession; p != "" {
			own[sessions[i].SessionID] = p
		}
	}
	seen := map[string]bool{id: true}
	top = id
	for range sessionParentsMax {
		p, ok := own[top]
		if !ok {
			p = parents[top]
		}
		p = resolveParent(sessions, p)
		if p == "" || seen[p] {
			break
		}
		seen[p] = true
		top, child = p, true
	}
	return top, child
}

// foldChildren takes every session with a parent out of the list and the
// ended list: none is a row, a card, a village figure or a push of its own
// (owner, 2026-12-06). It is shown on the session at the top of its parents
// when that one is listed, otherwise nowhere; its own page still opens.
func foldChildren(snap Snapshot, parents map[string]string) Snapshot {
	at := map[string]int{}
	for i, ss := range snap.Sessions {
		at[ss.SessionID] = i
	}
	parentIdx := func(child string) (int, bool, bool) {
		top, isChild := topOf(snap.Sessions, parents, child)
		i, ok := at[top]
		return i, ok && isChild, isChild
	}
	kids := map[int][]ChildSession{}
	kept := make([]Session, 0, len(snap.Sessions))
	var folded []Session
	for _, ss := range snap.Sessions {
		i, shown, isChild := parentIdx(ss.SessionID)
		if !isChild {
			kept = append(kept, ss)
			continue
		}
		if shown {
			kids[i] = append(kids[i], childOf(ss))
		}
		folded = append(folded, ss)
	}
	var ended []EndedSession
	for _, e := range snap.EndedSessions {
		i, shown, isChild := parentIdx(e.SessionID)
		if !isChild {
			ended = append(ended, e)
			continue
		}
		if shown {
			kids[i] = append(kids[i], ChildSession{SessionID: e.SessionID, Name: e.DisplayName, Agent: e.Provider, Status: "finished"})
		}
	}
	byID := map[string][]ChildSession{}
	for i, k := range kids {
		byID[snap.Sessions[i].SessionID] = k
	}
	for i := range kept {
		k := byID[kept[i].SessionID]
		if len(k) == 0 {
			continue
		}
		t := &ChildTally{}
		for _, ch := range k {
			if ch.Live {
				t.Running++
			} else {
				t.Done++
			}
		}
		if len(k) > childListMax {
			k = k[:childListMax]
		}
		kept[i].Children, kept[i].ChildTally = k, t
	}
	snap.Sessions = kept
	snap.FoldedSessions = folded
	snap.EndedSessions = ended
	return snap
}
