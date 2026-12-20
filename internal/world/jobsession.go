// internal/world/jobsession.go
//
// The session a background job writes now. A job keeps its short id and its
// first session id for life; when its conversation moves on (a resume),
// Claude Code writes a new transcript and records that session id as
// resumeSessionId in ~/.claude/jobs/<job>/state.json. Claude Code itself
// reads the transcript as resumeSessionId ?? sessionId. `claude agents
// --json` does not: for a job with no process behind it (the daemon retires
// an idle one) it reports the first session id, whose transcript may have
// stopped days ago (example-aiagent-host-2, 2026-12-03: job 3ef9360e, resumed on 28 Nov).
package world

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// jobSessions is the job state's two session ids.
type jobSessions struct {
	First  string `json:"sessionId"`
	Resume string `json:"resumeSessionId"`
}

// moved reports whether the job writes a session other than its first.
func (j jobSessions) moved() bool {
	return sessionUUIDRE.MatchString(j.First) && sessionUUIDRE.MatchString(j.Resume) && !strings.EqualFold(j.First, j.Resume)
}

// readJobSessions reads a job's two session ids; ok is false when the job has
// no readable state file.
func readJobSessions(home, short string) (jobSessions, bool) {
	if home == "" || !shortIDPattern.MatchString(short) {
		return jobSessions{}, false
	}
	b, ok := readCapped(filepath.Join(home, ".claude", "jobs", short, stateFileName), jobStateMaxBytes)
	if !ok {
		return jobSessions{}, false
	}
	var j jobSessions
	if json.Unmarshal(b, &j) != nil {
		return jobSessions{}, false
	}
	return j, true
}

// currentJobSession is the session id a job's agent-view entry stands for:
// the one it writes now when the entry names the job's first session.
func currentJobSession(home, short, reported string) string {
	j, ok := readJobSessions(home, short)
	if ok && j.moved() && strings.EqualFold(reported, j.First) {
		return strings.ToLower(j.Resume)
	}
	return reported
}

// movedFrom maps the first session id of every job in home whose
// conversation moved on to the job's short id. Those transcripts are the
// job's past: the job is listed under the session it writes now.
func movedFrom(home string) map[string]string {
	dirs, _ := filepath.Glob(filepath.Join(home, ".claude", "jobs", "*"))
	out := map[string]string{}
	for _, d := range dirs {
		short := filepath.Base(d)
		if j, ok := readJobSessions(home, short); ok && j.moved() {
			out[strings.ToLower(j.First)] = short
		}
	}
	return out
}
