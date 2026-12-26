package world

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Enforced token and safety controls (docs/CONTEXT_STANDARD.md, "Hooks"):
// scripts the CLI itself runs before a tool call, so they do not depend on the
// model remembering a rule. room-share.py copies them, root-owned, to
// ROOM/hooks; a room runs them and cannot change them. They are wired only
// when the scripts are there, and only for a room: the admin's own sessions
// have their own settings.

// roomHooksDir is ROOM/hooks, or "" outside a room or before the scripts are
// installed.
func (c *Collector) roomHooksDir() string {
	if !c.IsUserRoom || !osUserRE.MatchString(c.RoomName) {
		return ""
	}
	dir := c.RoomRulesDir
	if dir == "" {
		dir = DefaultRoomRulesDir
	}
	d := filepath.Join(filepath.Dir(dir), "hooks")
	if fi, err := os.Stat(filepath.Join(d, "guard-secrets")); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return d
}

// hookCommand runs one script. A script that is not installed (yet) does
// nothing; one that is installed and cannot read its input blocks (it fails
// closed itself).
func hookCommand(dir, name string) string {
	p := filepath.Join(dir, name)
	return "test -f " + p + " || exit 0; exec python3 " + p
}

type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

func hookHandlers(dir string, names ...string) []hookHandler {
	var out []hookHandler
	for _, n := range names {
		out = append(out, hookHandler{Type: "command", Command: hookCommand(dir, n), Timeout: 10})
	}
	return out
}

// claudeHooks is the "hooks" value of a Claude Code settings file: the secret
// guard on every tool that reads or writes, the command guard (power, wipe,
// forced push) and then the output trimmer on shell commands. A hook can only add a block; the admin's rules and the room's
// permission settings still apply on top.
func claudeHooks(dir string) map[string]any {
	return map[string]any{"PreToolUse": []hookGroup{
		{Matcher: "Bash", Hooks: hookHandlers(dir, "guard-secrets", "guard-danger", "trim-output")},
		{Matcher: "Read|Write|Edit|MultiEdit|NotebookEdit|Grep|Glob", Hooks: hookHandlers(dir, "guard-secrets")},
	}, "PostToolUse": []hookGroup{
		{Matcher: "Edit|Write|MultiEdit", Hooks: hookHandlers(dir, "format-after-edit")},
	}, "SessionStart": []hookGroup{
		// after /clear, --continue lands on the new empty session: this carries the job over
		{Matcher: "startup|clear", Hooks: hookHandlers(dir, "handoff-note")},
	}}
}

// withClaudeHooks puts the hooks into the argv's --settings value. Claude Code
// keeps only the last --settings, so a second flag would drop one of them:
// the value already there (a JSON object) is merged, else the flag is added.
func withClaudeHooks(args []string, dir string) []string {
	hooks := claudeHooks(dir)
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--settings" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(args[i+1]), &m) != nil {
			break // a file path: leave it, add ours below
		}
		m["hooks"] = hooks
		b, _ := json.Marshal(m)
		out := append([]string(nil), args...)
		out[i+1] = string(b)
		return out
	}
	b, _ := json.Marshal(map[string]any{"hooks": hooks})
	return append(append([]string(nil), args...), "--settings", string(b))
}

// codexHookArgs wires the guard (-c hooks.PreToolUse) and the formatter
// (-c hooks.PostToolUse) for Codex. Codex cannot
// rewrite a command from a hook (its PreToolUse takes block/allow only), so
// there is no trimmer for it. A -c hook is not "trusted" until someone
// reviews it, and nobody can in a room: --dangerously-bypass-hook-trust runs
// it (and any hook in a project the room opens) for this invocation.
func codexHookArgs(dir string) []string {
	b, _ := json.Marshal([]hookGroup{{Matcher: ".*", Hooks: hookHandlers(dir, "guard-secrets", "guard-danger")}})
	// a JSON array of objects is valid TOML inline-table syntax too
	f, _ := json.Marshal([]hookGroup{{Matcher: "apply_patch|Edit|Write", Hooks: hookHandlers(dir, "format-after-edit")}})
	return []string{"--dangerously-bypass-hook-trust", "-c", "hooks.PreToolUse=" + string(b), "-c", "hooks.PostToolUse=" + string(f)}
}

// agyHook is the "aiagent-room" entry of Antigravity's hooks.json: the guard
// on every tool call, the trimmer on shell commands (run_command, whose
// CommandLine the hook rewrites).
func agyHook(dir string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"PreToolUse": []hookGroup{
			{Matcher: "*", Hooks: hookHandlers(dir, "guard-secrets")},
			{Matcher: "run_command", Hooks: hookHandlers(dir, "guard-danger", "trim-output")},
		},
		"PostToolUse": []hookGroup{
			{Matcher: "write_to_file|replace_file_content|multi_replace_file_content", Hooks: hookHandlers(dir, "format-after-edit")},
		},
	})
	return b
}

// writeAgyHooks puts the "aiagent-room" hook into ~/.gemini/config/hooks.json,
// next to any hooks already there, when it differs. Antigravity has no flag
// for hooks; the file is in the room user's own home, so unlike Claude and
// Codex the agent could edit it.
func writeAgyHooks(home, dir string) error {
	p := filepath.Join(home, ".gemini", "config", "hooks.json")
	all := map[string]json.RawMessage{}
	if b, err := os.ReadFile(p); err == nil {
		if json.Unmarshal(b, &all) != nil {
			all = map[string]json.RawMessage{} // not JSON: Antigravity ignores it too
		}
	}
	want := agyHook(dir)
	if string(all["aiagent-room"]) == string(want) {
		return nil
	}
	all["aiagent-room"] = want
	b, _ := json.MarshalIndent(all, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, append(b, '\n'), 0o600)
}
