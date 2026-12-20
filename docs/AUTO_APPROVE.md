# Auto-approve on start (`autoApproveStart`)

Every agent session that aiagent **starts** begins in its CLI's own safe
auto-approve mode, so work flows without a person pressing Yes for each step.
The admin switches it off in the settings panel (`POST /aiagent/api/policy/autoapprove`,
admin only, audited); the default is on. It only affects sessions that start
afterwards: a running session keeps the mode it has.

## The modes (one table: `internal/world/autoapprove.go`)

| CLI | Flag |
|---|---|
| Claude Code | `--permission-mode auto` |
| Codex | `--approve-for-me` (reviewed approval inside the workspace-write sandbox) |
| Antigravity (agy) | `--mode accept-edits`; a session opened from the web or the app is then moved to **Auto** with one Shift+Tab (`internal/world/agy_auto.go`, only while the switch is on). The command line does not offer `--mode auto` to every account, which is why Auto is reached with the key. |
| Gemini CLI | `--approval-mode auto_edit` |

Never used, and refused by a test in every start path: `--dangerously-skip-permissions`,
`--dangerously-bypass-approvals-and-sandbox`, `--yolo`, `yolo`, `--full-auto`,
`bypassPermissions`.

## What the switch covers

| Start path | Covered | How, and what to know |
|---|---|---|
| A session opened from the web or the app (`spawnArgvForRole`: Claude, Codex, agy, plus the agy move to Auto) | yes | Takes effect at once for the next session. The admin's "session mode" button (one Shift+Tab sent to a running session) is a manual action and is not governed by the switch. |
| A room's Claude (`packaging/agent-loop.sh`) | yes, on `--os-users` installs | The service publishes the switch in `/run/aiagent-room/autoapprove` (`1` or `0`, written when the switch changes and at service start). The launcher reads it **on every start of the CLI** and adds `--permission-mode auto` only while it is `1`; it presses Shift+Tab toward auto mode only while it is `1`. With the switch off, a conversation that is *continued* (`--continue`) may come back in the mode it last had; the CLI decides. |
| Codex and Antigravity windows (`packaging/agent-box.sh`), including `codex resume --last` and `agy --continue` | yes, on `--os-users` installs | The root half of the script reads the same file and hands the answer into the box through its conf file (`AUTOAPPROVE=`); the flag is added only while it is on. An agy window started here begins in `accept-edits` and is **not** moved to Auto (that step belongs to sessions opened from the web or the app). The agy sandbox policy `toolPermission: proceed-in-sandbox` (commands inside agy's own sandbox run without asking) is a sandbox setting, not part of this switch. |
| Gemini CLI | not started by aiagent | The table has the entry for when it is. `auto_edit` is lowered to the normal mode by the CLI in a folder it does not trust, so the folder must be trusted first. |
| Headless runs of the orchestrator (`internal/worker/claude.go`, `claude -p`) | **no, on purpose** | Not interactive. Every call is bounded by an explicit allow list and deny list (no push, merge, rebase, reset, checkout, remote, worktree or config) and the OS sandbox. Checked on 2026-11-29 with Claude Code 2.1.325: a `Bash` command that is not on the allow list and is not one of the CLI's built-in read-only commands (for example `touch`) is refused in `-p` mode. Read-only built-ins such as `echo` run. |
| The planner (`internal/planner/cloud.go`) | no | It runs with `--tools ""` and `--permission-prompts none`: no tools at all. |
| A background resume (`claude --bg --resume <id>`, the relay) | no | No mode flag is passed; the resumed session's own mode applies. |

## Limits to remember

- On an install **without `--os-users`** there is no `/run/aiagent-room`, so the
  two launchers keep their default (on). The switch then governs only the sessions
  opened from the web or the app.
- The launchers treat a missing, empty or unreadable file as **on** (the behaviour
  before the switch existed). Turning the switch off therefore depends on the
  service being able to write the file; it logs `room autoapprove: ...` if it cannot.
- `agent-box.sh` also reads an `AUTOAPPROVE=` line from its `agents.conf`; a value
  there wins over the file. Leave it out unless you want to pin the behaviour.

## Evidence in the tests

`internal/world/autoapprove_test.go` (the table, the admin switch, refused flags in
every spawn argv) and `internal/world/autoapprove_launchers_test.go` (the room
file follows the switch, the decision function of both launchers for on, off,
missing, empty and garbage, a value from the box wins, every mode flag in the two
scripts sits under `autoapprove_on`, `settle()` cycles toward auto only while on).
