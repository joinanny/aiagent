// internal/world/askjob.go
//
// The questions of a blocked background job's AskUserQuestion dialog, from the
// daemon's state file. While the dialog is open the daemon keeps the pending
// block in ~/.claude/jobs/<job>/state.json: each tab's question and options,
// but no tab headers, no multiSelect and no cursor. The screen gives the
// headers and the tab on screen, so the two are joined in withJobQuestions,
// and the join is refused unless the tab on screen is the same question with
// the same options. The other tabs are answered on the live screen by the ask
// driver, as before.
package world

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	jobStateMaxBytes  = 256 << 10
	jobAskMaxTabs     = 10
	jobAskMaxQuestion = 1000
	jobAskMaxOptions  = 20
	jobAskMaxLabel    = 300
)

// jobStateFile is the part of a job's state.json the dialog needs.
type jobStateFile struct {
	Block *struct {
		Questions []struct {
			Question string `json:"question"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	} `json:"block"`
}

// jobAskQuestions reads the pending dialog's questions of a background session
// from its job's state file. Only the service's own jobs are read, and a file
// that is missing, too big, or does not fit the limits gives nil.
func (c *Collector) jobAskQuestions(ss *Session) []AskQuestion {
	if ss.RuntimeType != "claudeCode" || ss.Kind != "bg" || ss.home == "" || ss.home != c.serviceHome() {
		return nil
	}
	short := ss.jobShort()
	if !shortIDPattern.MatchString(short) {
		return nil
	}
	b, ok := readCapped(filepath.Join(ss.home, ".claude", "jobs", short, stateFileName), jobStateMaxBytes)
	if !ok {
		return nil
	}
	var st jobStateFile
	if json.Unmarshal(b, &st) != nil || st.Block == nil {
		return nil
	}
	raw := st.Block.Questions
	if len(raw) == 0 || len(raw) > jobAskMaxTabs {
		return nil
	}
	out := make([]AskQuestion, 0, len(raw))
	for _, q := range raw {
		qt := strings.TrimSpace(q.Question)
		if qt == "" || utf8.RuneCountInString(qt) > jobAskMaxQuestion || len(q.Options) < 2 || len(q.Options) > jobAskMaxOptions {
			return nil
		}
		aq := AskQuestion{Question: truncateRunes(Redact(qt), 900)}
		for _, o := range q.Options {
			label := strings.TrimSpace(o.Label)
			if label == "" || utf8.RuneCountInString(label) > jobAskMaxLabel {
				return nil
			}
			aq.Options = append(aq.Options, AskChoice{
				Label:  truncateRunes(Redact(label), jobAskMaxLabel),
				Detail: truncateRunes(Redact(strings.TrimSpace(o.Description)), 300),
			})
		}
		out = append(out, aq)
	}
	return out
}

// readCapped returns the file's bytes when it is no bigger than max.
func readCapped(path string, max int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, false
	}
	return b, true
}

// withJobQuestions attaches the state file's questions to a dialog read off
// the screen. The state file has one question per tab in tab order, so the tab
// headers come from the screen. The join is refused unless the tab on screen
// has the same question, the same number of options and the same labels, and
// the tab count matches.
func (d *AskDialog) withJobQuestions(qs []AskQuestion) {
	if d.Questions != nil || len(qs) == 0 || len(qs) != len(d.Tabs) || d.Active < 0 || d.Active >= len(qs) {
		return
	}
	cur := qs[d.Active]
	if !sameText(cur.Question, d.Question) {
		return
	}
	real := 0
	for _, o := range d.opts {
		if o.N != d.TextOption {
			real++
		}
	}
	if len(cur.Options) != real {
		return
	}
	for i, o := range cur.Options {
		if !sameText(o.Label, Redact(d.labels[i+1])) {
			return
		}
	}
	out := make([]AskQuestion, len(qs))
	copy(out, qs)
	for i := range out {
		out[i].Header = d.Tabs[i].Header
	}
	out[d.Active].MultiSelect = d.MultiSelect
	out[d.Active].FreeText = d.TextOption > 0
	d.Questions = out
}
