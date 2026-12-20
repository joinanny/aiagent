# 0002: Worker capabilities and verified file hand-back

Status: accepted (v1.31.0, 2026-12-10)

## Context

`delegate` picked a worker by name, and "for pictures ask a Codex session" was
a sentence in a tool description. A worker's output was a path in its own
text: a file in another OS user's home (rooms are separate OS users) or in a
folder the orderer cannot read was reported as delivered, and was not.

## Decision

### Capabilities (capabilities.go)

A session advertises a small set of words: `shell` (runs commands), `files`
(reads/writes the workspace), `vision` (reads reference pictures), `image`
(makes pictures), `handback` (can put files in a hand-back; every session with
the aiagent tools). Derived from the CLI kind: claude = shell, files, vision,
handback; codex = shell, files, vision, image, handback; agy = shell, files,
vision, handback. The admin overrides per room (or `main`) in
`<state>/capabilities.json` (`POST /rooms/:room/capabilities`
`{"add":[...],"remove":[...]}`, admin only). Shown as `capabilities` on a
session and on `list_sessions`. `delegate` takes `needs: [...]`: with a named
session it is validated (refused, with what is missing); without one aiagent
picks the first live session that can take work and has all of them, or says
why none does. Unknown words are refused (no silent guess).

### Hand-back (handback.go)

One exchange per task: `<state>/handback/<taskId>/` (root dir 0711 so a room
user cannot list tasks; task dir 0700). Only the service writes it. The worker
calls `handback_add {task_id, path}`; the service, not the worker, opens the
path (O_NOFOLLOW, regular file, no symlink anywhere on the path, inside the
worker session's own cwd or home, owned by the same uid as that folder, not
executable-by-design: copy is 0600), hashes while copying, and records
taskId, assetId, name, size, sha256 in `manifest.json`. Caps: 50 files,
100 MB in all, 24 h (a sweep removes expired exchanges). On `--os-users` the
task dir and its files get `setfacl` read for the two parties' OS users only
(Runner, no shell). The orderer calls `handback_list {task_id}`: the service
re-hashes each file; matching files are `delivered` with a path the orderer
can read, anything missing, changed or unreadable is `notDelivered` with the
reason. `report_result` files that are not in the hand-back are reported to
the orderer as NOT delivered.

## Not in this pass

`aiagent handback add` CLI for a human-run shell; app UI for capabilities;
capability discovery from MCP servers a room installs (google-flow etc.).
