// internal/world/clierror.go
//
// Why a CLI did not answer. Claude Code writes "Not logged in" into its
// transcript, so the conversation shows it. Antigravity and Codex print their
// failures on the terminal only (agy 1.5.27, 2026-12-10: "Individual quota
// reached ... Resets in 64h30m50s", then back to its prompt): the web showed
// "agent started it" and then an idle agent, and the owner could not tell the
// quota was spent.
//
// classifyCLIError reads the tail of the pane after the user's message and
// names the failure. It is pure: it never touches tmux, and keeps no raw
// pane text, only the CLI's own sentence with secrets and link queries cut.
package world

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The kinds of a CLI error.
const (
	CLIErrQuota   = "quota"   // plan or usage limit, credit balance
	CLIErrLogin   = "login"   // not signed in, token refused
	CLIErrRate    = "rate"    // rate limit, overloaded, 429
	CLIErrNetwork = "network" // offline, cannot connect
	CLIErrModel   = "model"   // the model is not available to this account
	CLIErrOther   = "error"   // an API error with no better name
)

// CLIError is a failure a CLI showed on its terminal.
type CLIError struct {
	Kind string `json:"kind"`
	CLI  string `json:"cli,omitempty"` // claude | codex | agy
	// Message is short and English; the web and app compose their own text
	// from kind, cli and resetsAt so it can be translated.
	Message string `json:"message"`
	// Detail is the CLI's own sentence, redacted, links without a query.
	Detail   string     `json:"detail,omitempty"`
	ResetsAt *time.Time `json:"resetsAt,omitempty"` // UTC
	ErrorID  string     `json:"errorId,omitempty"`
	// At is when the service saw it; set by the caller, not the classifier.
	At *time.Time `json:"at,omitempty"`
}

const cliErrTailLines = 25

// cliLoc is where a clock time without a zone ("resets 3pm") is read: the
// host's, which is where the CLI printed it.
var cliLoc = time.Local

type cliErrRule struct {
	kind string
	re   *regexp.Regexp
}

var cliErrRules = []cliErrRule{
	{CLIErrQuota, regexp.MustCompile(`(?i)individual quota reached|quota (?:has been )?(?:reached|exceeded|exhausted)|please upgrade your subscription|usage limit reached|hit your (?:[\w-]+ ){0,3}usage limit|(?:5-hour|weekly|opus|sonnet) limit reached|credit balance is too low|insufficient[_ ]quota|out of (?:credits|usage)`)},
	{CLIErrLogin, regexp.MustCompile(`(?i)not logged in|please run /login|not signed in|select login method|invalid api key|unexpected status 401|\b401 unauthorized|authentication[_ ](?:failed|error)|oauth token (?:has )?expired|please (?:log ?in|sign in)`)},
	{CLIErrRate, regexp.MustCompile(`(?i)rate[ _-]?limit|overloaded|\b429\b|\b529\b|too many requests|resource[_ ]exhausted`)},
	{CLIErrNetwork, regexp.MustCompile(`(?i)network (?:error|is unreachable|connection)|\boffline\b|unable to connect|connection (?:refused|reset|timed out|error|lost)|econnrefused|econnreset|enotfound|etimedout|error sending request|stream disconnected|could not resolve host|no internet`)},
	{CLIErrModel, regexp.MustCompile(`(?i)model_not_in_accessible_catalog|model_not_found|model[^.]{0,60}not (?:available|found|supported)|model[^.]{0,60}does not exist|issue with the selected model|(?:no|not have) access to (?:the )?model`)},
	{CLIErrOther, regexp.MustCompile(`API Error:? ?\d{3}`)},
}

var (
	cliAnsiRE   = regexp.MustCompile("\x1b(?:\\[[0-9;:?<=>]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|[@-Z\\\\-_])")
	urlQueryRE  = regexp.MustCompile(`(https?://[^\s?#]+)[?#]\S*`)
	errorIDTail = regexp.MustCompile(`(?i)\s*Error ID:.*$`)
	errorIDRE   = regexp.MustCompile(`(?i)ErrorID:?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(?:-\d{1,3})?|[0-9a-f-]{8,48})`)
	resetInRE   = regexp.MustCompile(`(?i)(?:resets?|try again|retry|available again)\s+in\s+((?:\d+\s*(?:days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)(?:[\s,]+(?:and\s+)?)?)+)`)
	durPartRE   = regexp.MustCompile(`(?i)(\d+)\s*(days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)`)
	resetEpoch  = regexp.MustCompile(`\|(\d{10})\b`)
	resetAtRE   = regexp.MustCompile(`(?i:resets?|try again)\s+(?:(?i:at|on)\s+)?(\d{1,2}(?::\d{2})?\s*(?i:am|pm)|[A-Z][a-z]{2}\s+\d{1,2}(?:st|nd|rd|th)?,?\s+(?:\d{4},?\s+)?(?i:at\s+)?\d{1,2}(?::\d{2})?\s*(?i:am|pm))`)
	ordinalRE   = regexp.MustCompile(`(\d)(?:st|nd|rd|th)`)
)

func cliLabel(cli string) string {
	switch cli {
	case "agy":
		return "Antigravity"
	case "codex":
		return "Codex"
	}
	return "Claude Code"
}

var cliKindText = map[string]string{
	CLIErrQuota: "quota reached", CLIErrLogin: "not signed in", CLIErrRate: "rate limited or overloaded",
	CLIErrNetwork: "cannot reach the service", CLIErrModel: "model not available", CLIErrOther: "API error",
}

// cliTail strips terminal codes and keeps the last cliErrTailLines non-empty lines.
func cliTail(pane string) []string {
	pane = strings.ReplaceAll(cliAnsiRE.ReplaceAllString(pane, ""), "\r", "")
	var lines []string
	for _, l := range strings.Split(pane, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > cliErrTailLines {
		lines = lines[len(lines)-cliErrTailLines:]
	}
	return lines
}

// classifyCLIError names the failure a CLI printed at the end of paneTail,
// or nil when there is none. cli is claude | codex | agy.
func classifyCLIError(cli, paneTail string) *CLIError {
	return classifyCLIErrorAt(cli, paneTail, time.Now())
}

func classifyCLIErrorAt(cli, paneTail string, now time.Time) *CLIError {
	lines := cliTail(paneTail)
	if len(lines) == 0 {
		return nil
	}
	// lines joined by a space, so a sentence wrapped over two lines still
	// matches; starts[i] is where line i begins in the joined text
	var b strings.Builder
	starts := make([]int, len(lines))
	for i, l := range lines {
		starts[i] = b.Len()
		b.WriteString(l)
		b.WriteByte(' ')
	}
	text := b.String()
	// the latest failure wins: a CLI may print several before it stops
	best, bestAt := "", -1
	for _, r := range cliErrRules {
		if ms := r.re.FindAllStringIndex(text, -1); len(ms) > 0 {
			if at := ms[len(ms)-1][0]; at > bestAt {
				best, bestAt = r.kind, at
			}
		}
	}
	if best == "" {
		return nil
	}
	first := 0
	for i, s := range starts {
		if s <= bestAt {
			first = i
		}
	}
	last := first + 3
	if last > len(lines) {
		last = len(lines)
	}
	out := &CLIError{
		Kind: best, CLI: cli,
		Message: cliLabel(cli) + " could not answer: " + cliKindText[best],
		Detail:  cleanCLIDetail(strings.Join(lines[first:last], " ")),
	}
	tail := text[bestAt:]
	if best == CLIErrQuota || best == CLIErrRate {
		out.ResetsAt = parseCLIReset(tail, now)
	}
	if m := errorIDRE.FindStringSubmatch(strings.Join(strings.Fields(text[bestAt:]), "")); m != nil {
		out.ErrorID = m[1]
	}
	return out
}

// cleanCLIDetail is the CLI's sentence as the web may show it: no Error ID
// (it has its own field), no link query, no secret shape.
func cleanCLIDetail(s string) string {
	s = errorIDTail.ReplaceAllString(s, "")
	s = urlQueryRE.ReplaceAllString(s, "$1")
	s = Redact(s)
	s = strings.TrimLeftFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return truncateRunes(strings.Join(strings.Fields(s), " "), 200)
}

// parseCLIReset reads when a limit lifts: "Resets in 64h30m50s", "try again
// in 2 days 3 hours", "resets 3pm", "try again at Dec 12th, 2026 3:04 PM", or
// Claude's older "limit reached|<epoch>". Anything past 60 days is not a reset.
func parseCLIReset(s string, now time.Time) *time.Time {
	var at time.Time
	switch {
	case resetInRE.MatchString(s):
		var d time.Duration
		for _, p := range durPartRE.FindAllStringSubmatch(resetInRE.FindStringSubmatch(s)[1], -1) {
			n, _ := strconv.Atoi(p[1])
			switch strings.ToLower(p[2][:1]) {
			case "d":
				d += time.Duration(n) * 24 * time.Hour
			case "h":
				d += time.Duration(n) * time.Hour
			case "m":
				d += time.Duration(n) * time.Minute
			case "s":
				d += time.Duration(n) * time.Second
			}
		}
		at = now.Add(d)
	case resetEpoch.MatchString(s):
		n, _ := strconv.ParseInt(resetEpoch.FindStringSubmatch(s)[1], 10, 64)
		at = time.Unix(n, 0)
	case resetAtRE.MatchString(s):
		at = parseClockOrDate(resetAtRE.FindStringSubmatch(s)[1], now)
	}
	if at.IsZero() || at.Before(now) || at.After(now.AddDate(0, 0, 60)) {
		return nil
	}
	u := at.UTC()
	return &u
}

func parseClockOrDate(v string, now time.Time) time.Time {
	v = ordinalRE.ReplaceAllString(v, "$1")
	v = strings.ReplaceAll(strings.ReplaceAll(v, " at ", " "), ",", "")
	v = strings.Join(strings.Fields(v), " ")
	for _, l := range []string{"Jan 2 2006 3:04 PM", "Jan 2 2006 3:04PM", "Jan 2 2006 3PM", "Jan 2 2006 3 PM"} {
		if t, err := time.ParseInLocation(l, v, cliLoc); err == nil {
			return t
		}
	}
	clock := strings.ToLower(strings.ReplaceAll(v, " ", ""))
	for _, l := range []string{"3:04pm", "3pm"} {
		if t, err := time.ParseInLocation(l, clock, cliLoc); err == nil {
			n := now.In(cliLoc)
			c := time.Date(n.Year(), n.Month(), n.Day(), t.Hour(), t.Minute(), 0, 0, cliLoc)
			if !c.After(now) {
				c = c.AddDate(0, 0, 1)
			}
			return c
		}
	}
	return time.Time{}
}

// paneAfterMessage keeps what the pane shows below the user's message, so
// text the agent wrote earlier, or the message itself, is never read as the
// CLI's error. The anchor is the last line that holds the start of the
// message; when it has scrolled away the whole screen is returned (the
// caller only asks when the agent wrote no answer, so there is no agent text
// to mistake).
func paneAfterMessage(screen, sent string) string {
	screen = strings.ReplaceAll(cliAnsiRE.ReplaceAllString(screen, ""), "\r", "")
	key := ""
	for _, l := range strings.Split(sent, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			key = truncateRunes(l, 24)
			break
		}
	}
	if key == "" {
		return screen
	}
	key = strings.TrimSuffix(key, "…")
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(strings.Join(strings.Fields(lines[i]), " "), key) {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return screen
}
