// internal/aiagent/subagents.go
//
// Sub-agents a Claude Code session spawned (Agent/Task tool). Claude Code
// keeps each one next to the parent transcript:
//
//	<project>/<sessionId>/subagents/agent-<id>.jsonl      its transcript
//	<project>/<sessionId>/subagents/agent-<id>.meta.json  type, description, finished
//
// They are shown as helpers, view-only: the web never types to a sub-agent.
package world

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SubAgent is one helper of a session.
type SubAgent struct {
	ID           string     `json:"id"`
	Type         string     `json:"type"`
	Description  string     `json:"description"`
	Status       string     `json:"status"` // running | done | stale
	ActivityType string     `json:"activityType"`
	LastTool     string     `json:"lastTool,omitempty"`
	LastEventAt  *time.Time `json:"lastEventAt,omitempty"`
	// StartedAt is its transcript's first line; FinishedAt is set once Claude
	// Code marked it finished (the transcript's last write).
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// In and Out are the tokens it used (input with cache writes, output),
	// read from its own transcript; the parent's usage holds none of them.
	In  int64 `json:"in"`
	Out int64 `json:"out"`
	// Cache is the cache-read tokens; Model is the model of its latest
	// assistant line (what it really ran on, "" before its first reply).
	Cache int64  `json:"cache"`
	Model string `json:"model,omitempty"`
	// ModelTier is small | mid | top by the admin's tiers, "" for a model no
	// tier names or none yet. Always sent, so a client can tell it from an
	// older server that sends no tier.
	ModelTier string `json:"modelTier"`
	// Task is the brief the parent gave it; Latest its most recent reply.
	Task   string `json:"task,omitempty"`
	Latest string `json:"latest,omitempty"`
}

// SubAgentTally counts every sub-agent a session launched: running now, and
// finished (or gone quiet past subStaleAfter).
type SubAgentTally struct {
	Running int `json:"running"`
	Done    int `json:"done"`
	// Tiers counts the sub-agents listed (at most subMax) by model tier.
	Tiers *SubAgentTiers `json:"tiers,omitempty"`
}

const (
	subStaleAfter = 15 * time.Minute
	subMax        = 12
)

// subAgentFile is what was read of one sub-agent transcript, kept between
// snapshots: a file that did not change is not read again, and its tokens
// are read from where the last read stopped.
type subAgentFile struct {
	size    int64
	modTime time.Time
	started *time.Time
	usage   subUsageFile
	in, out int64
	cache   int64
	model   string
	sa      SubAgent
}

type subAgentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	Finished    bool   `json:"finished"`
}

// subAgents returns the sub-agents of the session whose transcript is given,
// newest first and at most subMax with detail, and a tally of all of them.
func (c *Collector) subAgents(transcript, sessionID string) ([]SubAgent, *SubAgentTally) {
	dir := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	metas, _ := filepath.Glob(filepath.Join(dir, "agent-*.meta.json"))
	if len(metas) == 0 {
		return nil, nil
	}
	if c.subs == nil || len(c.subs) > 4096 {
		c.subs = map[string]*subAgentFile{} // bounded: read again when needed
	}
	now := c.now()
	type found struct {
		mp   string
		m    subAgentMeta
		fi   os.FileInfo
		live bool
	}
	var all []found
	tally := &SubAgentTally{}
	for _, mp := range metas {
		fi, err := os.Stat(mp)
		if err != nil || fi.Size() > subUsageMetaMax {
			continue
		}
		b, err := os.ReadFile(mp)
		if err != nil {
			continue
		}
		var m subAgentMeta
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		jfi, err := os.Stat(strings.TrimSuffix(mp, ".meta.json") + ".jsonl")
		if err != nil {
			continue
		}
		live := !m.Finished && now.Sub(jfi.ModTime()) <= subStaleAfter
		if !live && now.Sub(jfi.ModTime()) > closeChildAfter {
			continue // finished a while ago: off the card (autoclose.go)
		}
		if live {
			tally.Running++
		} else {
			tally.Done++
		}
		all = append(all, found{mp, m, jfi, live})
	}
	if len(all) == 0 {
		return nil, nil
	}
	// running first, then the most recently written
	sort.Slice(all, func(i, j int) bool {
		if all[i].live != all[j].live {
			return all[i].live
		}
		if !all[i].fi.ModTime().Equal(all[j].fi.ModTime()) {
			return all[i].fi.ModTime().After(all[j].fi.ModTime())
		}
		return all[i].mp < all[j].mp
	})
	if len(all) > subMax {
		all = all[:subMax]
	}
	out := make([]SubAgent, 0, len(all))
	for _, f := range all {
		sa := c.subAgentDetail(strings.TrimSuffix(f.mp, ".meta.json")+".jsonl", f.fi)
		sa.ID = strings.TrimPrefix(strings.TrimSuffix(filepath.Base(f.mp), ".meta.json"), "agent-")
		sa.Type = f.m.AgentType
		sa.Description = truncateRunes(Redact(f.m.Description), 120)
		sa.FinishedAt = nil
		switch {
		case f.live:
			sa.Status = "running"
		case f.m.Finished:
			sa.Status = "done"
			t := f.fi.ModTime().UTC()
			sa.FinishedAt = &t
		default:
			sa.Status = "stale"
		}
		if c.ModelTier != nil {
			sa.ModelTier = c.ModelTier(sa.Model)
		}
		out = append(out, sa)
	}
	if c.ModelTier != nil {
		tally.Tiers = &SubAgentTiers{}
		for _, sa := range out {
			switch sa.ModelTier {
			case "small":
				tally.Tiers.Small++
			case "mid":
				tally.Tiers.Mid++
			case "top":
				tally.Tiers.Top++
			}
		}
	}
	return out, tally
}

// subAgentDetail reads one sub-agent transcript: what it is doing, its brief
// and latest reply, when it started and its tokens. An unchanged file is not
// read again; tokens are read only from where the last read stopped.
func (c *Collector) subAgentDetail(jp string, fi os.FileInfo) SubAgent {
	f := c.subs[jp]
	if f == nil || fi.Size() < f.size {
		f = &subAgentFile{}
		c.subs[jp] = f
	}
	if f.size == fi.Size() && f.modTime.Equal(fi.ModTime()) {
		return f.sa
	}
	f.size, f.modTime = fi.Size(), fi.ModTime()
	var sa SubAgent
	t := fi.ModTime().UTC()
	sa.LastEventAt = &t
	st := &transcriptState{size: fi.Size()}
	refreshClaudeTail(jp, st)
	sa.LastTool, sa.ActivityType = st.lastTool, st.activity
	head := readHead(jp, 256<<10)
	if f.started == nil {
		f.started = firstTimestamp(head)
	}
	sa.StartedAt = f.started
	if turns := claudeTurns(head, true); len(turns) > 0 && turns[0].Role == "user" {
		sa.Task = truncateRunes(turns[0].Text, 400)
	}
	tail := claudeTurns(readTail(jp, fi.Size(), 256<<10), true)
	for i := len(tail) - 1; i >= 0; i-- {
		if tail[i].Role == "assistant" {
			sa.Latest = truncateRunes(tail[i].Text, 280)
			break
		}
	}
	if sa.ActivityType == "" {
		sa.ActivityType = ActivityResearch
	}
	readSubAgentUsage(jp, &f.usage, subUsageBudget, func(ln *claudeLine) {
		u := ln.Message.Usage
		f.in += u.InputTokens + u.CacheCreation
		f.out += u.OutputTokens
		f.cache += u.CacheRead
		if m := cleanSubModel(ln.Message.Model); m != "" {
			f.model = m
		}
	})
	sa.In, sa.Out, sa.Cache, sa.Model = f.in, f.out, f.cache, f.model
	f.sa = sa
	return sa
}

// firstTimestamp is the time on the first line that has one.
func firstTimestamp(lines [][]byte) *time.Time {
	for _, l := range lines {
		var ln struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(l, &ln) != nil || ln.Timestamp == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, ln.Timestamp); err == nil {
			t = t.UTC().Truncate(time.Second)
			return &t
		}
	}
	return nil
}

// readHead returns the complete lines in the first n bytes of a file.
func readHead(path string, n int64) [][]byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, n)
	k, _ := io.ReadFull(f, buf)
	buf = buf[:k]
	if int64(k) == n {
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			buf = buf[:i]
		}
	}
	return bytes.Split(buf, []byte{'\n'})
}

// JobDoing is the latest status line of a background job.
type JobDoing struct {
	State  string    `json:"state"`
	Detail string    `json:"detail"`
	At     time.Time `json:"at"`
}

const jobDoingFresh = 20 * time.Minute

func (c *Collector) jobDoing(s *Session) *JobDoing {
	if s.Kind != "bg" || s.home == "" || len(s.SessionID) < 8 {
		return nil
	}
	// by the job id: a job whose conversation moved on writes a session id
	// whose first eight characters name no job
	path := filepath.Join(s.home, ".claude", "jobs", s.jobShort(), "timeline.jsonl")
	fi, err := os.Stat(path)
	if err != nil || c.now().Sub(fi.ModTime()) > jobDoingFresh {
		return nil
	}
	lines := readTail(path, fi.Size(), 16<<10)
	for i := len(lines) - 1; i >= 0; i-- {
		var ln struct {
			At     string `json:"at"`
			State  string `json:"state"`
			Detail string `json:"detail"`
		}
		if json.Unmarshal(lines[i], &ln) != nil || strings.TrimSpace(ln.Detail) == "" {
			continue
		}
		return &JobDoing{State: ln.State, Detail: truncateRunes(Redact(strings.TrimSpace(ln.Detail)), 200), At: parseTS(ln.At)}
	}
	return nil
}
