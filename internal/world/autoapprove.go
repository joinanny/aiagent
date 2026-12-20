// internal/world/autoapprove.go
//
// The safe auto-approve mode every agent session started by aiagent begins in,
// so work flows without a person pressing Yes for each step. Each CLI's own
// reviewed/auto mode is used; a flag that turns the sandbox or every check off
// is never added. The admin can switch the whole thing off (policy.json
// autoApproveStart); then no mode flag is added and the CLI's own default
// applies. A session that is already running keeps the mode it started with.
package world

// autoApproveModes is the one place the mode flags live, keyed by provider
// (the names normalizeSpawnProvider returns, plus the gemini alias).
var autoApproveModes = map[string][]string{
	"claude": {"--permission-mode", "auto"},
	"codex":  {"--approve-for-me"},
	"agy":    {"--mode", "accept-edits"},
	"gemini": {"--approval-mode", "auto_edit"},
}

// refusedModeArgs must never appear in the argv of a session aiagent starts.
var refusedModeArgs = []string{
	"--dangerously-skip-permissions",
	"--dangerously-bypass-approvals-and-sandbox",
	"--yolo",
	"yolo",
	"--full-auto",
	"bypassPermissions",
}

// autoApproveArgs returns the mode flags for provider, or nil when on is false
// or the provider has none. It never returns a refused entry.
func autoApproveArgs(provider string, on bool) []string {
	if !on {
		return nil
	}
	var out []string
	for _, a := range autoApproveModes[provider] {
		if !isRefusedModeArg(a) {
			out = append(out, a)
		}
	}
	return append([]string(nil), out...)
}

func isRefusedModeArg(a string) bool {
	for _, r := range refusedModeArgs {
		if a == r {
			return true
		}
	}
	return false
}

// autoApproveOn reports whether new sessions start in auto-approve mode;
// without a policy source it is on.
func (c *Collector) autoApproveOn() bool {
	if c == nil || c.AutoApprove == nil {
		return true
	}
	return c.AutoApprove()
}
