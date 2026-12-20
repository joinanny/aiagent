# 0001 — MCP in AI Agent World

Status: v1.19.0 ships the first use (session-to-session tasks and review).
Date: 2026-12-06.

## What MCP gives us here

aiagent already drives agents from outside: it types into tmux panes, reads
transcripts, and Claude Code's channel (`aiagent channel`) pushes web messages
in. All of that is aiagent acting *on* an agent. MCP is the other direction:
the agent calls aiagent, with a named tool and typed arguments, and gets a
structured answer. Both Claude Code and Codex speak it, so one server covers
both, and the tool list is the whole contract.

## Shipped: `aiagent mcp`

Every session aiagent starts (new session, wake of a finished one) gets the
server, with no setup by the person:

- Claude Code: `--mcp-config '{"mcpServers":{"aiagent":…}}'` and
  `--settings '{"permissions":{"allow":["mcp__aiagent"]}}'`.
- Codex: `-c mcp_servers.aiagent.command=…`, `…args=…`,
  `…tool_timeout_sec=120`, `…default_tools_approval_mode="approve"`.

Nothing is written to `~/.claude.json` or `~/.codex/config.toml`; a session
that was running before the upgrade has no tools until it is started again.

Tools: `list_sessions`, `delegate`, `file_review`, `get_result`,
`report_result` (`internal/world/agentmcp.go`). The service side is
`internal/world/delegations.go`:

- **Who calls.** The MCP process sends its pid with the MCP key (a 0600 file in
  the state dir). The service finds the live session whose agent process is
  the nearest ancestor of that pid. The agent never names itself. The key
  only proves "a process of this OS user on this machine", which is already
  everything an agent of that user can do; the pid decides which session.
- **Who may reach whom.** Only the instance's own sessions, so never another
  OS user. A session a user may command (not protected) never sees, messages
  or wakes a protected (admin-only) session; otherwise a user could reach an
  admin-only agent through their PM. An admin-only session may delegate to
  any session of its instance.
- **Audit and limits.** `aiagent.mcpDelegate`, `aiagent.mcpReview`,
  `aiagent.mcpReport`, `aiagent.mcpNotify` and wakes (`aiagent.sessionWake`)
  are written before and after, like `sessionMessage`; an audit failure stops
  the call. One write a second and three wakes a minute per session.
- **The loop.** A review filed for a task is linked to it; the person's verdict
  goes to the worker by the existing review path, and the asker gets a short
  message (`[aiagent · task …]`) for each round, the approval and the approved
  files. A Codex session's id changes after its first turn
  (`codex-proc-<pid>` → the rollout id), so a task also remembers both
  sessions' agent pids.

Child sessions (v1.20.0): `delegate` with `new_session` opens a session for
the task and makes the caller its parent; so does any tmux session started
with `tmux new-session -e AIAGENT_PARENT_SESSION=<the opener's session id>`
(a Claude Code session has its id in `$CLAUDE_CODE_SESSION_ID`). On Linux the
agent process's own environment is read too; macOS lets no process read
another's environment, so there only the tmux session's counts. A child is
folded under its parent like a sub-agent (`internal/world/childsessions.go`):
not in the list, the village, the Dashboard or push; the parent carries
`childSessions` and `childTally`, the Dashboard counts its tokens on the
parent's row, and `foldedSessions` lets the web open its page. The variable
only changes where a session is shown, never what anyone may do with it; a
child whose parent is not listed stays in the list.

Not covered yet: room instances (`--listen systemd`) are reached only over a
root-owned socket, so their sessions get no tools. Hosts with TLS on the
listener also go without (the MCP client would have to trust the cert).

## Good next uses

1. **Permission prompts.** Claude Code's channel already relays prompts
   (`claude/channel/permission`). Codex has MCP elicitation
   (`tool_call_mcp_elicitation`); routing Codex approvals through the same
   web/app question box would end the tmux screen-reading for Codex prompts.
2. **Asking the person a question.** A tool `ask_owner(question, choices)` that
   shows up like a permission prompt in the app, instead of the agent stopping
   at a terminal question the relay has to parse.
3. **Dashboard and usage data for the PM.** Read-only tools (`my_usage`,
   `open_reviews`, `task_status`) so a PM session can answer "how much did we
   use today" from aiagent's own counters instead of guessing.
4. **Capture.** `aiagent capture` (room preview screenshots) as a tool, so an
   agent gets the picture paths back in the same call.
5. **PM dispatch.** The PM session today relays work with `agcmd dispatch`
   typed into its own pane. `delegate` does the same with a reply route and an
   audit record; the PM brief can point at it once rooms have the tools.

## What MCP is not for here

- **Not a remote door.** The server is stdio, spawned by the CLI, talking to
  loopback. Exposing aiagent as a network MCP server (HTTP/SSE) to outside
  clients would be a second web API with weaker auth than the token gate.
- **Not a way around roles.** Every rule lives in the service. The tool list
  is not a permission system; an agent can always call any tool, so the
  service decides.
- **Not for streaming transcripts or state to the web.** The web already
  reads transcripts and the snapshot; routing that through agents' MCP would
  add a hop that only works while an agent runs.
- **Not a replacement for typing into a session.** A message still has to
  reach an agent that is idle; MCP tools only run while the agent is working.
  Delegation therefore still uses the existing send path (and the outbox) to
  hand work over.
- **Not paid image services.** Pictures come from Codex's own image tool on
  the account it is signed in with; aiagent adds no generator and no key.
