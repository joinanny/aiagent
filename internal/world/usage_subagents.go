// internal/world/usage_subagents.go
//
// Token use of the sub-agents a Claude Code session launched (Agent tool).
// Claude Code writes each one to its own transcript beside the parent's
// (subagents.go), and the parent transcript holds none of their usage: its
// Agent tool result carries no token counts. So the ledger reads them here,
// once each, by the sub-agent's own model.
//
// Reading is incremental: one offset per file, only appended bytes, at most
// subUsageBudget bytes per file per tick. Only counters, the model id and the
// agent type are kept; no message text.
package world

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	subUsageBudget   = 8 << 20
	subUsageTailScan = 256 << 10
	subUsageMetaMax  = 64 << 10
)

// subUsageFile is where reading stopped in one sub-agent transcript.
type subUsageFile struct {
	offset    int64
	lastMsgID string
}

// subUsageDelta is what one sub-agent used with one model since last read.
type subUsageDelta struct {
	agentID string
	model   string
	UsageCounts
}

// subUsageTracker remembers a read position per sub-agent transcript.
type subUsageTracker struct {
	files map[string]*subUsageFile
}

func newSubUsageTracker() *subUsageTracker {
	return &subUsageTracker{files: map[string]*subUsageFile{}}
}

func subAgentsDir(transcript string) string {
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
}

// collect returns the sub-agent use of the session whose transcript is given
// since the last call. With baseline set (the parent's first sight) every
// file is only positioned at its end, so earlier use is never counted. A file
// first met later is new since then and is read from its start.
func (t *subUsageTracker) collect(transcript string, baseline bool) []subUsageDelta {
	files, _ := filepath.Glob(filepath.Join(subAgentsDir(transcript), "agent-*.jsonl"))
	var out []subUsageDelta
	for _, p := range files {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		st := t.files[p]
		if st == nil || fi.Size() < st.offset {
			// unseen at the parent's first sight, or rewritten: start at the end
			if st == nil && !baseline {
				st = &subUsageFile{}
			} else {
				st = subUsageBaseline(p, fi.Size())
			}
			t.files[p] = st
		}
		if st.offset >= fi.Size() {
			continue
		}
		byModel := map[string]*UsageCounts{}
		readSubAgentUsage(p, st, subUsageBudget, func(ln *claudeLine) {
			u := ln.Message.Usage
			c := byModel[ln.Message.Model]
			if c == nil {
				c = &UsageCounts{}
				byModel[ln.Message.Model] = c
			}
			c.In += u.InputTokens + u.CacheCreation
			c.Out += u.OutputTokens
			c.Cache += u.CacheRead
		})
		id := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(p), ".jsonl"), "agent-")
		for m, c := range byModel {
			if c.In > 0 || c.Out > 0 || c.Cache > 0 {
				out = append(out, subUsageDelta{agentID: id, model: m, UsageCounts: *c})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].agentID != out[j].agentID {
			return out[i].agentID < out[j].agentID
		}
		return out[i].model < out[j].model
	})
	return out
}

// subUsageBaseline positions a file after its last complete line and
// remembers that line's message id, so the rest of a message that was being
// streamed at that moment is not counted either. Only the tail is read.
func subUsageBaseline(path string, size int64) *subUsageFile {
	st := &subUsageFile{offset: size}
	lines := readTail(path, size, subUsageTailScan)
	if len(lines) == 0 {
		return st
	}
	f, err := os.Open(path)
	if err != nil {
		return st
	}
	defer f.Close()
	// readTail drops a trailing partial line; find where the complete ones end
	start := max(size-subUsageTailScan, 0)
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return st
	}
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		st.offset = start + int64(i) + 1
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var ln claudeLine
		if json.Unmarshal(lines[i], &ln) == nil && ln.Message != nil && ln.Message.ID != "" {
			st.lastMsgID = ln.Message.ID
			break
		}
	}
	return st
}

// readSubAgentUsage calls fn for each assistant line with usage from
// st.offset on, at most budget bytes, the way countClaudeUsage counts a
// session: streamed lines of one message repeat its usage, only the first
// counts. A trailing partial line is left for the next read.
func readSubAgentUsage(path string, st *subUsageFile, budget int64, fn func(*claudeLine)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
		return
	}
	r := bufio.NewReaderSize(f, 1<<20)
	var read int64
	for read < budget {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		read += int64(len(line))
		st.offset += int64(len(line))
		if !bytes.Contains(line, []byte(`"type":"assistant"`)) || !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var ln claudeLine
		if json.Unmarshal(line, &ln) != nil || ln.Type != "assistant" || ln.Message == nil || ln.Message.Usage == nil {
			continue
		}
		if ln.Message.ID != "" && ln.Message.ID == st.lastMsgID {
			continue
		}
		st.lastMsgID = ln.Message.ID
		fn(&ln)
	}
}

// subAgentType is the agent type from the sub-agent's meta file ("" if none).
// The description beside it is the parent's brief and is never read out.
func subAgentType(transcript, agentID string) string {
	p := filepath.Join(subAgentsDir(transcript), "agent-"+agentID+".meta.json")
	fi, err := os.Stat(p)
	if err != nil || fi.Size() > subUsageMetaMax {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var m struct {
		AgentType string `json:"agentType"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return truncateRunes(m.AgentType, 60)
}

// subAgentRecords turns one session's sub-agent deltas into ledger lines.
func (l *usageLedger) subAgentRecords(at string, ss Session, baseline bool) []usageRecord {
	if ss.RuntimeType != "claudeCode" || ss.sourcePath == "" {
		return nil
	}
	var recs []usageRecord
	for _, d := range l.subs.collect(ss.sourcePath, baseline) {
		typ := subAgentType(ss.sourcePath, d.agentID)
		if typ == "" {
			typ = "sub-agent"
		}
		recs = append(recs, usageRecord{
			T: at, SID: ss.SessionID + "/agent-" + d.agentID, Parent: ss.SessionID,
			Prov: ss.ProviderID, Model: d.model,
			Name: ss.DisplayName + " · " + typ, Owner: ss.Owner, Room: ss.Room,
			In: d.In, Out: d.Out, Cache: d.Cache,
		})
	}
	return recs
}
