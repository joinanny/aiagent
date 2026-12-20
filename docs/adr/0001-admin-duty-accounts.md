# 0001: Admin-duty accounts, personal AI sign-ins, background sessions across rooms

Status: accepted (v1.24.0, 2026-12-08)

## Context

On an `--os-users` host the owner made a user token with duty `admin`
(`aom0admin`). Until now a duty only put the room's sessions on the guard's
admin list (`roomduties.go`, `adminlist.go`); the token itself stayed a user
token, held to `userRoutes`, so it could not manage tokens, rooms, devices or
the shared Claude sign-in. Room users could sign in their own AI accounts only
when the admin turned Business Mode on, and the room's main Claude session
then still ran on the shared token (`/etc/aiagent/claude.env`) unless Business
Mode was on for Claude. Background jobs were sometimes missing from the List,
and a send to one was sometimes "no open session".

## Decision

### Admin-duty account = an admin with its own account

A user token whose room has duty `admin` is identified as `Role: admin`
(`Store.withDuty`, `Identity.RoomAdmin()`). The duty is read from the
root-owned duties file at every request: taking it away ends the powers at
once, its phones included. A room's own instance cannot set it.

Shared with the root admin: every route and action the admin has (tokens,
duties, Business Mode, the shared Claude token, vault, environments, policy,
PM, tasks, updates, every room's sessions).

Its own, as for any user token: its OS user, room and instance, its photo
faces, its write and upload limits, its phones and QR-signed browsers (kept
under its token id, never as the root admin's), its AI sign-ins (those of its
room), and its audit name (`aiagent-admin:<name>@<addr>`).

Home room (owner, 2026-12-08). With no `X-Aiagent-As`, on the web and on
its phones alike (the app sends no room header), an admin-duty account works
from its own room: the List carries its room's workspaces, and new sessions,
uploads, its AI accounts and model lists go to its room (`homePath`). Every
other session on the machine is added to the List writable, and a session or
review page is sent to the room that holds it, or handled by the main service
when it is the root admin's: cross-room control, as the admin has. Machine
routes (policy, PM, tasks, updates, CLIs, usage) stay the main service's.
With `X-Aiagent-As` it acts in that room, as the admin does. A plain user
never crosses rooms (teammates are read-only).

Root admin only:

- the root admin token: made, rotated and disabled on the host only
  (`aiagent enable|rotate-token|disable`); no web route exists;
- the root admin's own duty (`/tokens/self/duty` is refused for everyone);
- the root admin's phones and browsers: an admin-duty account cannot revoke
  them (404), so it cannot lock the root admin out of its devices.

Phones: an admin-duty account lists its own phones, and every user's with
`GET /connect/devices?scope=all` (never the root admin's); it may revoke any
user's phone. The root admin lists and revokes all.

A new token always writes its duty, `""` included, so a stale `admin` line
left for a reused name is never inherited.

### Personal AI sign-in in every room

With `--os-users` every room is its own OS user with its own home, so a room
user may always sign in, out, paste a code and cancel for Claude, Codex and
Antigravity from the web (`GET /accounts`, `POST /accounts/:p/...`, sent to
their own instance), whatever Business Mode says. Business Mode now only
decides who may pick their own model. Phones and QR-signed browsers may do
the same for their own room (owner, 2026-12-08): a user's device its own
room, an admin-duty account's device its home room (or a room it names);
never the main service's own accounts, which stay on the web with the admin
token (`deviceRoomAccounts`). The request is forwarded, audited as
`aiagent.forward`. Room users may also sign out a Codex or Antigravity
login an admin made for them (owner, accepted).

Claude precedence in a room: the room's own sign-in wins over the shared
token. When the room has a saved login (`~/.claude/.credentials.json`) or
Business Mode gives rooms their own Claude, `CLAUDE_CODE_OAUTH_TOKEN` is left
out of what the room starts (new sessions, `--bg --resume`, `auth status`);
sign-in and sign-out always run without it. `agent-loop.sh` decides it again
at every start, and watches the room's own sign-in while the session runs:
when it comes or goes (a web sign-in or sign-out) the room's main session is
restarted at once, on the account now in use (owner, 2026-12-08). Only that
room's: each loop watches only its own home. Every switch, own ↔ shared,
restarts it again; a restarted `--continue` continues the same conversation.
The web says so (`roomRestart`). The Accounts card says
when the shared token is in use (`shared`). Codex and Antigravity had no
shared sign-in: each room's home always held its own.

### Background sessions across rooms

Visible and sendable rules:

- a background job with no process (done, parked) is known only from
  `claude agents`; one failed read keeps the last good list for up to
  `daemonStale` (2 min) instead of emptying it for 10 s, and is logged;
- a room that answers its list late keeps its last good list for up to
  `mateStale` (30 s), so its sessions stay listed and an admin's send to one
  is still forwarded to that room rather than handled by the main service;
- a session belongs to the instance whose list names it; an id two rooms both
  list goes to neither (unchanged).

Known and not fixed here: a job whose conversation moved on (`--resume` under
a new session id) is still looked up by its first id from an open chat; and a
room's sandbox cannot start a Claude daemon (`/tmp` is read-only) if none is
running.

## Consequences

- An admin-duty account can command the root admin's agents, which run as
  root: giving the duty is giving root. The Accounts page's duty picker is the
  only way to grant it, and only an admin can use it.
- The rule is enforced at one place (identification), so every existing
  admin check covers admin-duty accounts with no route-by-route list.

## Owner's answers (2026-12-08)

1. An admin-duty phone opens in its own room and keeps cross-room control:
   the home room above, server side, so the app needs no change for it.
2. Phones and QR-signed browsers sign their own room's AI accounts in and
   out (above).
3. A sign-in or sign-out of a room's own Claude restarts that room's main
   session at once (above).
4. Room users may sign out a Codex or Antigravity login the admin made.

App follow-up (not in this change): the app has AI sign-in only in its
admin setup wizard; a room's "my AI accounts" screen needs `GET /accounts`,
`POST /accounts/:p/login|code|cancel|logout` (a `logout` call is new), and
the `shared` and `roomRestart` notes. Optionally it can put the sessions
whose `room` is the profile's `osUser` (`GET /me`) first.

## Addendum (v1.25.0, 2026-12-08): rooms inherit the root admin's AI accounts

Owner: by default a room uses the accounts root sends down (root's own
sign-ins), the admin-duty account's room included; a per-room switch "ใช้บัญชี
AI ของตัวเอง" (use my own AI accounts) turns that off for that room, and on
it uses the logins it signed in itself. "Claude for every room" (v1.22.0, a
shared `claude setup-token` token in `/etc/aiagent/claude.env`) is removed:
it is not this concept. Chosen: per room for every room, not only admin-duty
ones; nothing in the code or this ADR ties AI accounts to the duty.

This replaces "the room's own sign-in wins over the shared token" above.

### The switch

- Kept by the main service in `<state>/own-accounts.json`, published to the
  rooms as `/run/aiagent-room/own-accounts` (room names, one per line). Off is
  the default; rooms made before v1.25.0 start off too.
- `POST /accounts/own {"on": bool, "room": "name"}` is the main service's
  route, never forwarded: a user token or its phone only its own room (another
  is 403); an admin names a room (body, else `X-Aiagent-As`), an admin-duty
  account defaults to its home room; unknown room 404; audited, one write a
  second. `GET /accounts` in a room carries `ownAccounts` and `room`, and each
  account `inherit`: `root` (on root's login now), `waiting` (root not signed
  in, or not handed down yet), `unavailable` (root's cannot be shared), or
  absent (the room's own). `shared` is true when `inherit` is `root`.
- Business Mode on for Claude still gives rooms their own Claude.

### Handing root's Claude down (internal/world/roomclaude.go)

Root's sign-in is an 8-hour access token and a refresh token. A refresh may
replace the refresh token, so two holders refreshing one login sign each other
out. Hence: only root ever refreshes, and a room gets only the access token
(with expiry, scopes, plan; never the refresh token, never root's MCP logins).

- `aiagent room-env-sync` (root oneshot, every minute, and started at once by
  a switch) reads `/root/.claude/.credentials.json` and runs `aiagent
  room-claude-write` as each room's user: inheriting, it keeps the room's own
  login aside (`.credentials.own.json`), writes the handed-down one into
  `.credentials.json` (0600) and marks the home (`.aiagent-inherited`);
  switched on, it removes root's and puts the room's own back. A login with a
  refresh token found there while inheriting is the room's own (signed in
  meanwhile) and is kept aside, never overwritten.
- Claude Code 2.1.325 rereads `.credentials.json` when its mtime changes and,
  with no refresh token, never refreshes; so root's next token reaches running
  room sessions without a restart. It refreshes only in a token's last five
  minutes, so the main service runs root's `claude -p --no-session-persistence`
  (root's tmux, argv) once in that window while some room inherits; the next
  minute's sync hands the new token down. If root is idle and that ping fails,
  rooms stop working when the token runs out, until root's next refresh.
- `agent-loop.sh` restarts the room's main session when the home moves between
  root's login and its own (the mark), or its own sign-in comes or goes; root's
  next token is not a switch.
- A `CLAUDE_CODE_OAUTH_TOKEN` left in a room's environment is never used.

### Codex and Antigravity: not handed down (Codex superseded in v1.26.0, below)

Codex's ChatGPT login (`~/.codex/auth.json`, `auth_mode: chatgpt` on
example-aiagent-host) renews with a refresh token that is single-use; a room's copy would
renew it and sign root out, and Codex was not shown to pick up a token handed to
it the way Claude Code does. Antigravity is not installed on example-aiagent-host and root
has no sign-in there. Both answer `inherit: unavailable`; rooms sign in
themselves. Possible later: Codex with an API key (no refresh token) could be
copied safely.

### Consequences

- Every inheriting room's agents work on, and are billed to, root's Claude
  account, and can read the 8-hour access token in their own home (they can
  use root's account for as long as each token lasts, never renew it).
  Anthropic's consumer terms forbid sharing an account: a room for another
  person must turn its switch on and sign in with its own account.
- `aiagent-room-env.timer` must be enabled on the host.

### App contract (iOS and Android)

- Read: `GET /aiagent/api/accounts` (the room's own; an admin-duty phone gets
  its home room) → `details.ownAccounts` (bool, present only in a room),
  `details.room`, `details.accounts[].inherit`, `.shared`.
- Write: `POST /aiagent/api/accounts/own` body `{"on": true|false}` (an admin
  phone adds `"room"` and sends `X-Aiagent-As`) → `details.room`,
  `details.ownAccounts`, `details.roomRestart` (always true: say the room's
  main session is restarting). Errors: 400 no `on`/no room, 403 another room,
  404 unknown room, 429 more than one write a second.

## Addendum (v1.26.0, 2026-12-08): Codex through an API key; installing agy

Owner: root's Codex for the rooms is an OpenAI API key, inherited by default
like Claude; a room with "use my own AI accounts" on uses its own Codex login.
The key is entered on the web with no terminal.

### How Codex takes an API key (checked, not assumed)

`codex login --with-api-key` reads the key from stdin and writes
`~/.codex/auth.json` as `{"auth_mode": "apikey", "OPENAI_API_KEY": "sk-..."}`
(0600); `codex login status` then answers "Logged in using an API key". The
same file came out of Codex 0.142.5 (`/usr/bin/codex`, what the rooms run on
example-aiagent-host) and 0.172.0, with a fake key in a throwaway `CODEX_HOME`. One
auth.json holds either that or a ChatGPT login, never both.

### Decision

- Root's own `~/.codex` is not touched: root keeps its ChatGPT sign-in for
  root's own Codex. The key is kept apart for the rooms in the main service's
  state folder (`<state>/codex-api-key`, 0600). Trade-off: root's own Codex
  does not use the key; if the owner wants root on the key too, root signs in
  with it the CLI's way (`codex login --with-api-key` on the host). Not done
  from the web: it would replace root's ChatGPT sign-in.
- `POST /accounts/codex/api-key {"key"}` / `{"remove": true}`: the main
  service's (admin, admin-duty) only, never forwarded, closed to phones;
  answers only `apiKey: bool`; audited without the key.
- `aiagent room-env-sync` hands it to each inheriting room through `aiagent
  room-codex-write` (as the room's user, key on stdin), which writes the
  room's `~/.codex/auth.json` in the CLI's own form and keeps the room's own
  login aside in `auth.own.json`; `.aiagent-inherited` holds the SHA-256 of
  the file it wrote, so a login the room makes meanwhile is its own and kept.
  A room is skipped (gets its own back) when its switch is on or Business Mode
  gives rooms their own Codex.
- `inherit` for Codex in a room: `root` once the key is there, `waiting`
  while root has none or it has not arrived.
- A Codex process already running in a room keeps the login it started with;
  the next Codex started there uses the key (the room's main session is
  Claude, so nothing is restarted).

### Antigravity

Not handed down (`inherit: unavailable`, with `inheritNote`). Its sign-in
file (`~/.gemini/antigravity-cli/antigravity-oauth-token`) holds the Google
account's refresh token: a copy would give a room root's Google account with
no end date, and agy was not shown to work from an access token alone (the
way Claude's hand-down works). Root has no agy sign-in on example-aiagent-host anyway.

Installing: Google's installer (`https://antigravity.google/cli/install.sh`)
reads `<updater>/manifests/<platform>.json`, downloads the archive named
there, checks its SHA-512 and puts the binary in `~/.local/bin/agy`, then runs
`agy install` (shell profiles). `aiagent install-agy` does the same minus the
profile edits; the web's "Update all CLIs" runs it through root's tmux when
agy is missing (the service sees its home read-only). `install-clis.sh`
already did this for `install.sh`.

### App contract

- Room: `GET /aiagent/api/accounts` → codex `inherit` (`root`/`waiting`,
  absent when the room uses its own), `shared`; agy `inherit: unavailable`
  and `inheritNote` (text, Thai).
- Main service with rooms: codex `apiKey` (bool), present only there. Setting
  the key is web only (phones get 403).

## Addendum (v1.29.0, 2026-12-09): room users open sessions; creator tags; rules per user token

Owner decisions (2026-12-09), with what was chosen.

### Room users open sessions in their own room

`POST /sessions` joins `userRoutes`, only on an `--os-users` host and only for
a token with a room: the gate sends it to the user's own instance (never
another room, never the main service; `X-Aiagent-As` from a user is ignored as
before). The room's instance opens it with the room's AI accounts (v1.25/
v1.26). It is audited as `aiagent.forward` here and `aiagent.sessionCreate`
in the room, and limited to one write a second by the room's instance. In
shared mode (no rooms) a user still cannot open one: it would run in the
admin's account.

### Who opened a session

The main service names the creator; a room trusts only what the main service
sends it (`X-Aiagent-Creator`, set on the forwarded request; the browser's own
headers are never passed on). A session opened from the web or app records
`createdBy` (the user's name, the admin-duty account's name, or `admin` for
the root admin token) and `createdByRole` (`user` / `duty` / `admin`) in
`managed-sessions.json`; the List, `GET /sessions/:id`, `/snapshot` and the
ended list carry both. A default name starts with the creator
(`pattester · Claude · repo (slug)`); a name the user typed is kept as is.
Sessions made before v1.29.0 have no creator and show none.

### Rules per user token: one module, enforced in the gate

`internal/world/userrules.go` keeps, per user token id, in the main service's
`user-rules.json` (0600):

    allowNewSessions bool      (default true)
    workspaces       []string  (empty = every workspace of the room)
    providers        []string  (claude | codex | agy; empty = all)
    models           []string  (empty = any)
    maxSessions      int       (0 = only the machine's own limit)
    text             string    (the rules text, at most 8000 characters)

Its interface is small: `Get`, `Set`, `Drop`, the change requests, and one
pure decision, `Rules.allowSession(workspace, provider, model)`. The gate calls
it for a user's `POST /sessions` before the request is forwarded, and for the
model routes (`POST /sessions/:id/model`, `POST /codex/model`). The number of
open sessions is decided where it can be counted without a race: the main
service sends the room `X-Aiagent-Max-Sessions`, and the room checks it under
the same lock as the machine's own limit, counting the sessions opened from
the web that still run (the room's main session is not one of them).
Admins (root and admin-duty accounts) are never held to rules: rules are for
role `user`.

Who may set them: admins, which includes admin-duty accounts. `self` (the
root admin token) has no rules and `POST /tokens/self/rules` is refused for
everyone (v1.24 root-only protections unchanged). A user cannot set their own:
the routes are not in `userRoutes`.

### How the rules text reaches every CLI

Extending room-share (not a parallel mechanism): the main service writes the
room's text to `/etc/aiagent/room-rules/<room>.md` (root, 0600, the
directory 0700; rooms cannot read `/etc/aiagent` and Claude's room settings
deny it), and starts `aiagent-room-share.service`. `room-share.py` (root)
writes `/usr/local/share/aiagent/room/rules/<room>.md`, root-owned, mode 0640,
group the room's own group, in a root-owned 0755 directory: the room's user
can read it, not change, rename or remove it.

- Claude Code: `--append-system-prompt-file <that file>` (a hidden flag of
  Claude Code 2.1.334, checked in its binary on example-aiagent-host) on every start by
  `agent-loop.sh` (the room's main session) and on every session the room's
  instance opens. It is part of the system prompt, above every CLAUDE.md. The
  loop adds `--system-prompt-snapshot off`: by default a continued
  conversation reuses the system prompt it recorded first, which would leave
  the rules out of the room's long-running main conversation.
- Codex: `-c developer_instructions=<the text>` on every Codex the room opens
  (a developer message, above AGENTS.md).
- Antigravity (agy): no system-prompt flag (checked in `agy --help` of agy
  1.5.26 on example-aiagent-host, 2026-12-09: only `--settings`, `--agent`, `--mode`
  and the like); `agent-loop.sh` writes `~/.gemini/GEMINI.md` on every start and
  while the session runs: the file's text first, then the user's own notes,
  kept in `GEMINI.md.user` (v1.30.0; v1.29.x linked it to the file, which put
  the user's notes out of effect).

A change takes effect at once (owner, 2026-12-09): when an admin sets a
room's rules or approves a request with rules and the room's text changes,
the room's main session restarts on them, by the v1.25 switch's own
mechanism. `agent-loop.sh` watches the room's rules file (`watch_rules`,
its checksum, every 3 seconds, like `watch_login`) and ends its own `claude`
when the file changes or goes; the loop starts it again with the new rules,
continuing the same conversation. room-share.py rewrites a room's file only
when its text changes, so only that room restarts, and the same rules saved
again restart nothing. The answer says `roomRestart: true` when the text
changed; the web and app say "ห้องกำลังเริ่มใหม่". Sessions the room opened
from the web are not restarted; the next one they open gets the new file.

Limits, said plainly: the room user and its agents own their home and work
folders. They can write a project `CLAUDE.md`, `AGENTS.md` or `GEMINI.md`
that says the opposite, or rewrite the generated GEMINI.md between two starts; the
CLIs read those too. The text is an instruction to a model, not a fence.
What is enforced is the scope above (server side) and the room's OS user,
settings and firewall. Codex's argv can be read by other local users in
`/proc` while it runs; the text is not a secret.

### Change requests

A user (web or phone) sends `POST /rules/requests {"message"}` (at most 2000
characters, at most 5 pending per token, one write a second, audited
`aiagent.rulesRequest`). Admins list them (`GET /rules/requests`), approve
(`POST /rules/requests/:id/approve {"note"?, "rules"?}`: `rules`, when sent,
is applied in the same step) or reject (`.../reject {"note"}`), audited.
`/snapshot` carries `ruleRequests` (pending count) for admins: the web shows a
badge. The user reads their rules and their requests' status from
`GET /rules/mine`. A new request is pushed to the admins (below).

### A push for a new request (owner, 2026-12-09)

Each pending request is a push item for the root admin's and admin-duty
accounts' phones only, never a user's: kind `rules`, tier `normal` (as a
review), `page: "rules"`, `ref` the request id, `name` the user who sent it,
`text` their message (at most 80 characters; none to a quiet phone). It is
its own coalescing group (`rules|<id>`), as a review page is, and sent once:
a request decided meanwhile is not sent again. The app's title is
"มีคำขอเปลี่ยนกฎ: <name>"; a tap opens the requests (web: Accounts → the
requests; app: its rule-change requests list). The relay must know the kind
(`rules`); an older relay answers `bad_kind` (400), which the server drops
without retrying.

### External rooms (owner, 2026-12-09)

A new duty, `external`: someone from outside. The room never inherits root's
AI accounts. `ownAccountRooms()` is the switch record plus every room whose
duty (root-owned duties file) is `external`, so `room-env-sync` gives such a
room nothing of root's and puts its own login back at once (the v1.25 switch
path: the mark goes, `agent-loop.sh` restarts the main session). Making a
room external also turns its switch on in the record; the switch is answered
`ownAccountsLocked: true` and cannot be turned off (409
`AIAGENT_EXTERNAL_OWN_ACCOUNTS`) by the user or an admin until an admin
changes the duty. Then the switch stays on; an admin turns it off on purpose.
An external room gets no environment files (`deliverTo`).

### The AI account list (owner, 2026-12-09)

The Accounts page shows one "AI Account" list: only providers signed in or
inherited (labelled), each with its details and switch / logout, and
"+ เพิ่มบัญชี AI" to pick another supported provider to sign in. Same on
root's page and in every room. The rooms' Codex API key (root, with rooms) is
its own card. The API is unchanged: `GET /accounts` still lists every
provider; the app filters the same way (`loggedIn || shared || inherit ==
"root"`). The stray "null" above the list came from
`replaceChildren(ownAccountsCard(d), ...)`: outside a room the card is `null`,
which the DOM writes as text.

### App contract (v1.29.0)

All under `/aiagent/api`, the usual envelope (`{"code":"SUCCESS","details":…}`
or `{"code":"AIAGENT_…","message":…}`).

Rules object (`Rules`): `allowNewSessions` (bool), `workspaces`,
`providers` (`claude`|`codex`|`agy`), `models` (string arrays; empty = any),
`maxSessions` (int, 0 = no own limit, at most 32), `text` (string, at most
8000 characters), `updatedAt`, `updatedBy` (read only). A token with none set
answers the default (`allowNewSessions: true`, empty lists).

Request object: `id` (`rq-` + 12 hex), `tokenId`, `name`, `room`, `message`,
`status` (`pending`|`approved`|`rejected`), `note`, `createdAt`, `decidedAt`,
`decidedBy`.

User (and its phone):

- `POST /sessions {workspace, provider, model?, name?, worktree?, prompt?}` →
  as for an admin (`sessionId`, `displayName`, `createdBy`, `createdByRole`, …).
  403 `AIAGENT_ADMIN_ONLY` without a room; 403 `AIAGENT_RULES_NO_NEW_SESSIONS`,
  `AIAGENT_RULES_WORKSPACE` (a restricted list needs a workspace named),
  `AIAGENT_RULES_PROVIDER`, `AIAGENT_RULES_MODEL` (a restricted list needs a
  model named), `AIAGENT_RULES_MAX_SESSIONS`; 429 `AIAGENT_SLOW_DOWN`.
- `GET /rules/mine` → `rules`, `requests` (own, newest first).
- `POST /rules/requests {message}` → `request`. 400 empty or too long, 429
  `AIAGENT_RULES_TOO_MANY_REQUESTS` (5 pending).

Admin and admin-duty (web and admin phone):

- `GET /tokens/:id/rules` → `id`, `name`, `room`, `rules`.
- `POST /tokens/:id/rules` (a `Rules` body) → `id`, `rules`, `roomRestart`
  (true when the room's text changed: its main session restarts). 403
  `AIAGENT_ROOT_ONLY` for `self`, 404 unknown token, 400 invalid.
- `GET /rules/requests` → `requests` (pending first), `pending`.
- `POST /rules/requests/:id/approve {note?, rules?}` → `request`, `rules`
  (when applied), `roomRestart`; `POST /rules/requests/:id/reject {note?}` → `request`. 404,
  409 already decided.
- `GET /snapshot` → `ruleRequests` (pending count; admins only, omitted at 0).

Everyone: sessions and ended sessions in `/snapshot` and `GET /sessions/:id`
carry `createdBy` and `createdByRole` (`user`|`duty`|`admin`) when known.
`POST /tokens` and `POST /tokens/:id/duty` accept `external`. A room's
`GET /accounts` adds `ownAccountsLocked: true` for an external room;
`POST /accounts/own {"on":false}` there is 409
`AIAGENT_EXTERNAL_OWN_ACCOUNTS`.

Push (admins' phones): `kind: "rules"`, `level: "normal"`, `page: "rules"`,
`ref` the request id, `name` the requester, `text` their message.

## Addendum (v1.29.1, 2026-12-09): each room's own vault; agy for every room; external isolation

### A room's own vault

Each user token manages its own room's tokens for outside services, on the
web and from its phone. The calls go to the room's own instance (its OS user,
its state folder, `0600`), never to root's vault or another room's; the admin
keeps root's and, viewing a room (`X-Aiagent-As`), manages that room's. Values
follow the admin vault's rules: write-only, never returned. Inside the room,
`aiagent git-credential --name NAME` reads that same vault.

### Antigravity for every room

Root on Linux installs agy to `/usr/local/bin/agy` (rooms' `PATH`, readable
under `ProtectSystem=strict` and `ProtectHome=tmpfs`); root's
`~/.local/bin/agy` links to it. A room's Antigravity card then finds the CLI
and the room signs in its own Google account as before.

### External rooms see only their own home

Setting duty `external` writes `10-external-isolation.conf` for the room's
two units (`ProtectHome=tmpfs`, `BindPaths=/home/<room>`) through
`aiagent-osuser-isolate@<room>`; another duty removes it.

### App contract (v1.29.1)

All under `/aiagent/api`, the usual envelope. A user token (or its phone, or
a browser its phone signed in) with a room; the request is answered by that
room. An admin token sends `X-Aiagent-As: <room>` for a room's vault, none for
root's (web only; an admin phone gets 403 `AIAGENT_DEVICE_FORBIDDEN` for
root's).

Entry object (`VaultEntry`): `id` (12 hex), `name` (1-60: letters, digits,
space, `. _ / -`), `provider` (`gitlab`|`github`|`other`), `purpose` (3-300
characters, one line), `createdAt`, `lastUsed?` (set when `git-credential`
used it). Never a value.

- `GET /vault` → `entries` (`[]` when none).
- `POST /vault {name, provider, purpose, value}` → `entry`. `value`: 16-400
  characters, no spaces or quotes. 400 `AIAGENT_BAD_REQUEST` invalid, 409
  same name (case-insensitive) or 50 entries, 429 `AIAGENT_SLOW_DOWN`.
- `POST /vault/:id/edit {name, provider, purpose, value}` → `entry`; an empty
  `value` keeps the stored one. 404 unknown id (an id of root's or another
  room's is unknown here).
- `POST /vault/:id/remove {}` → `id`.
- 403 `AIAGENT_ADMIN_ONLY` for a user token without a room. Answers carry
  `Cache-Control: no-store`. Show the value field as a password field, send it
  once, clear it; there is no route that reads it back.

## Addendum (v1.31.0, 2026-12-10): topic rules; SOW for the PM

Rules gain `topics`, so an admin splits a room's rules into named sections
instead of one blob. `text` stays and works alone (backward compatible).

    topics  []{name, text}   (at most 10; name 1..40 of [a-z0-9-], unique;
                              text not empty; the text of all topics plus
                              `text` is at most 8000 characters in total)

- `GET /tokens/:id/rules` and `GET /rules/mine` return `rules.topics` (`[]`
  when none). `POST /tokens/:id/rules` and the `rules` of
  `POST /rules/requests/:id/approve` accept it; 400 for a bad or duplicate
  name, an empty topic, more than 10 topics, or a total over the cap.
  Saving replaces the whole list (send every topic you keep).
- The room's rules file shows `text` first, then one `## <name>` section per
  topic, then the enforced scope. A change restarts the room's main session as
  before (`roomRestart`).
- `GET /sow-template` (any token, also a paired phone) downloads
  `docs/SOW_TEMPLATE.md` as `text/markdown`, `attachment`, `no-store`.
- `POST /pm/sow {text}` (admin, web) saves a SOW (at most 64 KB) as `SOW.md`
  in the PM state folder and names it in the PM brief. Not on the phone list.


## Addendum (v1.32.8, 2026-12-10): remote workspace of a room

- `GET /rooms/:room/remote-workspace` -> `room`, `remoteWorkspace` ({host, path}
  or null). `PUT` body `{host, path}` -> the stored (normalised) value; 400 with
  the reason for a bad host or path, 404 for a room with no live token.
  `DELETE` -> `remoteWorkspace: null`. Admin and admin-duty accounts only.
- `POST /sessions` accepts `workspaceType: "remote"` with `remote: {host, path}`
  (no `workspace`); it must equal the room's stored value, `worktree` must be
  false or absent. Answers carry `remoteWorkspace`.
- `GET /snapshot`: `remoteWorkspace` (the viewed room's), `roomRemotes` (admin
  only, by room); each session and ended session may carry `remoteWorkspace`.
  The phone app needs: show `host:path` on a session row from
  `remoteWorkspace`, and, in its New session screen, send
  `workspaceType: "remote"` + `remote` instead of a workspace name.

## Addendum (v1.32.12, 2026-12-10): several remote workspaces per room

- A room has a list (at most 10) of `{host, path, label?}`. `GET
  /rooms/:room/remote-workspaces` (and the old singular path) -> `room`,
  `remoteWorkspaces` (list), `count`, and for old clients `remoteWorkspace`,
  `host`, `path` (the first entry). `PUT .../remote-workspaces {entries:[...]}`
  replaces the list (empty = none); `POST` adds one; `DELETE
  .../remote-workspaces/:index` or `?host=&path=` removes one; `DELETE` clears
  all. The old `PUT .../remote-workspace {host, path}` replaces the list with that
  one entry. Admin and admin-duty only.
- `POST /sessions` with `workspaceType: "remote"` sends `remote: {host, path,
  index?}`; it must equal one stored entry exactly (400 otherwise). Answers and
  sessions carry `remoteWorkspace`: the entry the session was opened with.
- `GET /snapshot`: `remoteWorkspaces` (the viewed room's list, additive),
  `remoteWorkspace` (its first entry, as before), `roomRemotes` is now room -> list
  (admin only; it was room -> object).
- The phone app needs (additive): read `remoteWorkspaces` (fall back to
  `remoteWorkspace`) and `roomRemotes[room]` as a list or a single object;
  list every entry first in New session, first preselected; send `remote:
  {host, path, index}`; keep `remoteWorkspace` on a session row meaning the
  session's chosen entry (show `label` if present).

