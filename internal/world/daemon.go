// internal/aiagent/daemon.go
//
// `claude agents --json --all` is Claude Code's supported scripting view of
// the same list its agent view shows (Needs input / Working / Completed). It
// also lists background sessions the daemon has parked (no process right
// now) that `claude attach <id>` reopens — invisible to the pid registry.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"time"
)

// Agent-view states, as Claude Code reports them.
const (
	StatusNeedsInput = "needsInput" // agent view: "Needs input"
	StatusCompleted  = "completed"  // agent view: "Completed"
)

type daemonEntry struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
}

// daemonTTL: `claude agents` costs ~150 ms (it starts a node process);
// agent-view state changes slowly, so reuse it across snapshots.
const daemonTTL = 10 * time.Second

// daemonStale is how long the last good list stands in for one that could
// not be read.
const daemonStale = 2 * time.Minute

func (c *Collector) daemonList(ctx context.Context) []daemonEntry {
	c.daemonMu.Lock()
	if c.daemonCache != nil && c.now().Sub(c.daemonAt) < daemonTTL {
		v := c.daemonCache
		c.daemonMu.Unlock()
		return v
	}
	c.daemonMu.Unlock()
	v, err := c.daemonFetch(ctx)
	c.daemonMu.Lock()
	defer c.daemonMu.Unlock()
	now := c.now()
	c.daemonAt = now
	if err != nil {
		// A job with no process (done, parked) is known only from this list:
		// one failed read must not take it off the List or make a send to it
		// "no open session". The last good list stands in for a while.
		log.Printf("claude agents: %v", err)
		if c.daemonCache != nil && now.Sub(c.daemonOK) < daemonStale {
			return c.daemonCache
		}
		c.daemonCache = []daemonEntry{}
		return nil
	}
	if v == nil {
		v = []daemonEntry{}
	}
	c.daemonCache, c.daemonOK = v, now
	return v
}

func (c *Collector) daemonFetch(ctx context.Context) ([]daemonEntry, error) {
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out, err := c.Runner.Run(cctx, c.ClaudeBin(), "agents", "--json", "--all")
	if err != nil {
		return nil, err
	}
	var list []daemonEntry
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil // nothing listed
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// mergeDaemon applies agent-view state to known sessions and adds parked
// background sessions of the service user's home.
func (c *Collector) mergeDaemon(ctx context.Context, sessions []Session) []Session {
	list := c.daemonList(ctx)
	if len(list) == 0 {
		return sessions
	}
	home := c.serviceHome()
	index := map[string]int{}
	for i, s := range sessions {
		if s.RuntimeType == "claudeCode" {
			index[s.SessionID] = i
		}
	}
	for _, e := range list {
		if e.Kind != "background" || e.SessionID == "" {
			continue
		}
		// a job with no process is reported under its first session id
		// (jobsession.go); it is the session it writes now
		e.SessionID = currentJobSession(home, e.ID, e.SessionID)
		i, ok := index[e.SessionID]
		// a running process behind it: the registry found it alive
		hasProcess := ok && sessions[i].Live && sessions[i].LiveEvidence != "claudeDaemon"
		if !ok {
			s := Session{
				SessionID:    e.SessionID,
				RuntimeType:  "claudeCode",
				ProviderID:   "anthropic",
				DisplayName:  e.Name,
				Owner:        "root",
				Cwd:          e.Cwd,
				RepoID:       repoID(e.Cwd),
				Live:         true,
				LiveEvidence: "claudeDaemon",
				ActivityType: ActivityIdle,
				Kind:         "bg",
				home:         home,
				Usage:        Usage{Source: "notCounted"},
			}
			if h := filepathBase(home); h != "" {
				s.Owner = h
			}
			if e.StartedAt > 0 {
				t := time.UnixMilli(e.StartedAt).UTC()
				s.StartedAt = &t
			}
			if tp := c.claudeTranscript(home, e.SessionID); tp != "" {
				c.applyClaudeTranscript(tp, &s, false)
			}
			sessions = append(sessions, s)
			i = len(sessions) - 1
			index[e.SessionID] = i
		}
		s := &sessions[i]
		s.Kind = "bg"
		if s.jobID == "" && shortIDPattern.MatchString(e.ID) {
			s.jobID = e.ID
		}
		if s.home == "" {
			s.home = home
		}
		if e.Name != "" {
			s.DisplayName = e.Name
		}
		s.AgentState = e.State
		// `claude stop` ends the process but the agent view keeps the job as
		// "done" (it can be resumed): with no process behind it, it is not
		// online, and it leaves the village and the online list
		s.Live = e.State != "done" || hasProcess
		if s.LiveEvidence == "none" {
			s.LiveEvidence = "claudeDaemon"
		}
		switch e.State {
		case "working":
			s.Status = StatusRunning
			if s.ActivityType == ActivityIdle {
				s.ActivityType = ActivityPlanning
			}
		case "blocked":
			s.Status, s.ActivityType = StatusNeedsInput, ActivityIdle
		case "done":
			// "done" is the job's last finished turn, and it stays until the
			// job reports again. A turn the transcript shows open is newer.
			if s.turnInProgress {
				s.Status = StatusRunning
				if s.ActivityType == ActivityIdle {
					s.ActivityType = ActivityPlanning
				}
				break
			}
			s.Status, s.ActivityType = StatusCompleted, ActivityIdle
		}
	}
	return sessions
}
