# Security

This service can read your agents' conversations and type into them. That is
the whole point of it, and it is also exactly why the boundaries below exist.
Read the [threat model](#threat-model) before you expose it to anything.

## Reporting a vulnerability

Open a [private security advisory](https://github.com/joinanny/aiagent/security/advisories/new)
on the GitHub repository rather than a public issue. Leave tokens, pairing QR
codes and other secrets out of the report; describe how to obtain them instead. There is one maintainer, so expect a human-speed reply, not an SLA.

## Access

- **Off by default.** Until `aiagent enable` has run, every route — including
  the page itself — answers `404`. A disabled install is indistinguishable
  from an absent one, so scanning for it tells an attacker nothing.
- **Token.** `aiagent enable` and `aiagent rotate-token` print a `kaw_…` token
  **once**. Only `sha256(token)` is written, to a `0600` file. If that file
  cannot be read, every request is refused rather than allowed.
- **Lockout.** More than 10 wrong tokens from one address in 5 minutes locks
  that address out. The token is checked first and a valid one is always let
  in, so a lockout only stops guessing: behind the tunnel the address is the
  `Cf-Connecting-Ip` a loopback peer names, which anyone on the machine can
  set, and they must not be able to lock the owner out. A full failure table
  (4096 addresses) drops its stalest address, never the whole table. Pairing
  redeems (`POST /aiagent/pair`) follow the same rule: a live code is taken
  from any address, only misses are counted.
- **Write rate limit.** One write per second per identity: the admin (every
  admin token and admin phone together) has its own, and each user token
  (with its phones, an admin-duty one included) its own, so a user can never slow the admin or another
  user. Uploads likewise: 30 a minute for the admin, 30 for each user.
  Menu keys (`POST /sessions/:id/keys`) have their own limit, 10 per 5 seconds
  per identity, and are sent only while the pane shows a menu, never into an
  input box.
- **Host names (optional).** `serve --allowed-hosts a.example,b.example` (or
  `AIAGENT_ALLOWED_HOSTS`) answers only those Host names and loopback ones
  (`localhost`, `127.0.0.0/8`, `::1`); any other name gets 404 on every route,
  page included. Off by default, so existing installs keep working; set it to
  the tunnel's hostname to shut out DNS-rebinding pages and stray names
  pointed at the box. A room's instance (`--listen systemd`) ignores it: it
  is reached only over its own socket.
- **Admin-duty accounts** (`--os-users`). A user token whose room has duty
  `admin` in the root-owned duties file is identified as an admin
  (`Store.withDuty`), read at every request: removing the duty ends its
  powers and its phones' at once, and a room's instance cannot grant it. It
  keeps its own room, photo faces, write limits, phones (never stored as the
  root admin's) and audit name (`aiagent-admin:<name>@<addr>`). It cannot
  change the root admin's duty, nor revoke or list the root admin's phones and
  browsers; the root admin token exists only on the host (`enable`,
  `rotate-token`, `disable`). It lists its own phones, and every user's with
  `?scope=all`. With no `X-Aiagent-As` (its web and its phones) it works from
  its own room: workspaces, new sessions, uploads and AI accounts are its
  room's, while every other session stays in reach and is sent to the room
  that holds it, as for the admin. Granting the duty is granting what the admin has, including
  commanding the admin's agents (root on a `--os-users` host). A new token
  always writes its duty, so a stale `admin` line is never inherited.
  Decision record: [adr/0001-admin-duty-accounts.md](adr/0001-admin-duty-accounts.md).
- **Room users open sessions; rules per user token** (v1.29.0,
  `internal/world/userrules.go`). A user token with a room may `POST /sessions`;
  the gate sends it only to its own room (never another room, never the main
  service; refused without `--os-users`). An admin's rules for the token are
  checked in the gate before anything is forwarded: whether it may open new
  sessions, which workspaces, CLIs (`claude`/`codex`/`agy`) and models, and
  (in the room, under the spawn lock) how many sessions opened from the web
  may run at once; the same model list holds `POST /sessions/:id/model` and
  `POST /codex/model`. Refusals are 403 `AIAGENT_RULES_*`. Admins (root and
  admin-duty accounts) set them; a user cannot (`userRoutes`), and nobody sets
  rules on the root admin's own token (`self`). The room is told who opened a
  session (`X-Aiagent-Creator`) and the limit (`X-Aiagent-Max-Sessions`) only
  by the main service, on a request it builds itself: a browser's headers are
  never passed on, and the main service ignores that header from a browser.
  The rules text is written root-only (`/etc/aiagent/room-rules/<room>.md`,
  0600) and copied by `room-share.py` to
  `/usr/local/share/aiagent/room/rules/<room>.md` (root, 0640, the room's
  group): the room reads it and cannot change it. It reaches Claude as
  `--append-system-prompt-file`, Codex as `developer_instructions`, and
  Antigravity through `~/.gemini/GEMINI.md`, a file the room's loop writes (that text, then the user's own notes from `GEMINI.md.user`). **It is an instruction to a
  model, not a fence**: the room's agents also read project files the user can
  write and can be told otherwise there; the generated GEMINI.md lives in the
  user's home. What binds is the scope above (server side), the room's OS
  user, settings and firewall. Codex's argv (with the text) is visible to local
  users in `/proc` while it runs. Change requests (`POST /rules/requests`, at
  most 2000 characters, 5 pending per token) are decided by admins; every set,
  request and decision is audited (`aiagent.rulesSet`, `rulesRequest`,
  `rulesApprove`, `rulesReject`, parameters hashed).
- **External rooms** (duty `external`, v1.29.0). Such a room never inherits
  root's AI accounts: `ownAccountRooms` counts it as "own accounts" from the
  root-owned duties file whatever the switch record says, so `room-env-sync`
  never hands it root's Claude token or the Codex API key and gives back its
  own at once (its main session restarts, as with the switch). Its switch is
  answered locked (`ownAccountsLocked`) and `POST /accounts/own {"on":false}`
  is refused (409 `AIAGENT_EXTERNAL_OWN_ACCOUNTS`) for everyone until an admin
  changes the duty; the switch then stays on until an admin turns it off. It
  gets no environment files.
- **Audit.** An append-only JSONL log records the *intent* before an action and
  the *result* after it, so a crash in between still leaves evidence that
  someone asked. Parameters are stored as a digest, never verbatim.

## Dispatch

- **No endpoint runs a shell.** Every external command is executed with a fixed
  argv. There is no `sh -c`, no string interpolation into a command line, and
  no path from request text to a shell.
- **Only configured workspaces.** A workspace name from the browser must match
  an entry in `workspaces.json` or the request is refused; the name itself
  never reaches a command line. With no config, nothing is dispatchable.
- **Only real agent panes.** A message is typed only into a tmux pane confirmed
  to be running an agent CLI — an allowlist (`claude`, its versioned binary
  name such as `2.1.318`, `codex`, `gemini`), not a list of shells to avoid —
  so neither a bare shell nor an editor or REPL left in the agent window
  receives the text. A pane tmux reports as `node` counts only when the
  process tree under it is the codex or gemini script, never a bare node
  REPL. The session is matched exactly and the text goes to the pane id that
  was checked.
- **Read-only by design:** sub-agents, and sessions you started yourself in a
  terminal or VS Code, can be watched but not driven. The one exception is
  opt-in twice: with `aiagent serve --channels` (off by default) a session
  started with Claude Code's channel flag and running `aiagent channel` takes
  web messages and permission answers through Claude Code's own channel
  contract; nothing is typed into its terminal. Channel routes accept only a
  direct loopback caller holding the 0600 key file, then a per-session secret
  (docs/IDE_SESSIONS.md).
- **Sessions talking to each other** (`aiagent mcp`, v1.19.0): a session aiagent
  starts gets MCP tools to hand a task to another session and to file pictures
  for review. The `/aiagent/mcp/*` routes accept only a direct loopback caller
  holding the 0600 `mcp.key`; the caller is the live session whose agent
  process started the MCP process (by pid), never a name it passes. Only the
  instance's own sessions are reachable, a session a user may command never
  reaches a protected one, every task, answer and wake is audited
  (`aiagent.mcpDelegate`, `mcpReview`, `mcpReport`, `mcpNotify`,
  `sessionWake`) and limited per session. An answer to a task an admin-only
  session handed out is typed into that session: the admin chose that worker.
  Room instances (`--listen systemd`) and TLS listeners do not offer the tools
  (docs/maintainers/0001-mcp-in-aiagent-world.md).
- Text is length-limited, stripped of control characters, and rejected if it is
  a reserved dispatcher keyword.
- **A user token cannot type CLI commands**, with or without `--os-users`
  (`internal/world/usertext.go`, checked in the gate before a request is
  answered or forwarded to a room): text starting with `!` (shell mode), `&`
  (cloud session), their full-width forms, or `/` is refused with 403
  `AIAGENT_COMMAND_BLOCKED`, except the slash commands `/compact`, `/clear`,
  `/context`, `/usage` and `/rename`. Leading spaces, control, format and
  combining characters are skipped first, so `"  !x"` or a zero-width
  character before `/login` changes nothing. A message that starts with a
  path (`/home/x/file`) is refused too: put a word first; the web's
  attachment lines always start with a label. It covers `POST /messages`,
  `POST /sessions/:id/message` (and what the outbox later types from it),
  `POST /sessions/:id/sent/:mid/edit` (a queued message's new text) and
  the free-text answers of `POST /sessions/:id/answer`. A review answer is
  not checked because the service always begins it with its own fixed line,
  and a session name is typed after `/rename ` on one line. The admin is not
  restricted.
- **A queued message is changed only by who sent it, or the admin**
  (`internal/world/sent.go`). Every message sent with
  `POST /sessions/:id/message`, and since v1.28.0 every review answer,
  delegation (aiagent MCP), workspace message (`POST /messages`) and PM-session
  brief, gets an id and a status in `sent.json` (`0600`,
  24 h): the text and the sender's key (`userKey`, never served). Anyone who
  may read the session sees its list (`GET /sessions/:id/sent`); a protected
  session's is not shown to a user, and `/snapshot` carries the statuses
  without the text. `POST /sessions/:id/sent/:mid/edit` and `/cancel` answer
  403 `AIAGENT_NOT_SENDER` to anyone but the sender or the admin, and 409
  `AIAGENT_NOT_QUEUED` once the outbox has begun typing it (the edit is made
  under the outbox lock, so an edit and the typing never both win). Both are
  audited (`aiagent.sentEdit`, `aiagent.sentCancel`, text hashed) and limited
  to one write a second. Inside a room every request arrives with the room's
  own token, so the room's owner and the root admin are both "the sender".
  A delegation (sender `mcp:<session>`) and the PM brief (`system:pm`) have no
  person as sender: only the admin may change them, and they are never pushed
  as `started`. Cancelling a queued review answer opens the review again.
- **Protected workspaces are the admin's whole.** A user sees a protected
  session by name and state only, and no workspace, pending message or run
  (agcmd task and its decisions) of a protected workspace at all.
- **A room cannot claim another room's ids.** With `--os-users` the admin's
  service learns which room a session or review page lives in from the rooms'
  own lists. A session id or review id that two rooms both list is routed to
  neither (and logged): the admin's message or answer to it is never sent to
  a room that merely claims it, and the review is left out of the list.

## Admin actions: merge requests from a room (`internal/world/admin_actions*.go`, `admin*.go`)

A room asks the admin to open and merge a merge request. The room writes its
own review files, its repository and its branch names, so none of that is
trusted on its own.

- **A room's user answers their own room's reviews** (owner, 2026-12-23), and no
  other room's. A room's pass is a request, not a check: the admin's card says
  "passed by the room itself" and links to the code changes.
- **One way to make a request:** a pass on the web, by the admin or the room's own
  user, of an open room page, accepted by the room, with the commit the screen showed
  (`expectCommit`). Nothing is made from a room's files, a resend or a second
  answer. `POST /admin-actions` makes one for a page already passed: it is a
  press with the commit shown, for the admin or that room's user, and the admin's
  approval still follows.
- **Allowlist per room.** `<state>/merge-repos.json`, written by the admin:
  `{"<folder name>": {"project": "group/name", "target": "develop", "rooms": ["gon"]}}`.
  A repository not listed for that room is refused. The branch must start with
  `feat/ fix/ chore/ hotfix/ refactor/ docs/`, at most 80 characters.
- **The merge is the admin's yes alone.** Approve, reject and retry are admin only (the web, an admin
  phone and admin-duty accounts), audited. A lost admin phone can approve until
  it is revoked.
- **The main service never runs git in a room's checkout.** The room's own
  instance, as the room's user, makes a bundle while the branch is still at the
  reviewed commit. The main service stops reading at 20 MB and keeps the file
  (`0600`) only when, in a fresh empty bare repository with no system or global
  configuration and no hooks, its one ref is the recorded branch at the
  recorded commit. It reads the header only; the pack is checked by git when the
  admin session fetches it, and a commit id names its content.
- **The admin session** is the single live, idle Claude Code session of the
  main service that the admin pinned. It gets a fixed template of checked
  fields; never a title, summary, session name or path a room wrote. A send that
  may have typed something is never repeated by the service: the admin sends it
  again (the text then says to look for an existing branch, MR or merge first) or
  closes the request with a reason.
- **The queue** (`aiagent admin-action list`, `start`) is read from the state
  directory, which only the service's own OS user can read: a room can neither
  list it nor see the admin's tokens. `start` takes one approved request, so it is
  not typed into a session as well. A room sees its own requests only: status, MR
  number, merge commit, UAT state and image.
- **Left to trust:** the branch name is readable text; the merge request's
  number, merge commit and UAT state are what the admin session reports
  (`aiagent admin-action`, anyone who may write the state directory) and are
  not checked against GitLab; CI still runs the branch's code.
- **Back to the room:** fixed words with the repository folder name, branch,
  review id, MR number, merge commit and UAT state. Never the rejection reason
  (the room's read-only list shows it). A push to admins' phones carries the
  room's name, the repository folder name and the branch.

## What leaves the machine

- **Secrets are stripped** before any conversation text reaches the browser:
  tokens, keys, JWTs, passwords, private keys, and URLs carrying credentials.
- **Monitor commands are never sent to the browser at all**, because the
  command line of a watched job can itself contain a credential.
- Redaction is pattern-based. It is a strong second line of defence, not a
  guarantee: assume anything an agent prints could in principle reach the page.
- **The token ledger** (`usage-ledger.jsonl` in the state dir, `0600`, kept 90
  days) holds counters only: per session, the change in input, output and cached
  tokens, with its provider, model, name and room. It never holds a message, a
  prompt or a path, and it never leaves the machine.
- **Phone notifications** (`internal/world/push.go`) go through a relay
  (`--push-relay`, default `https://aiagent-push.hotkhwan.workers.dev`;
  `--push-relay off` turns them off). Per item the relay receives the
  device's handle, the kind (`answer` / `waiting` / `review` / `done` /
  `started`), the
  session's or review page's id, the character's look, the session's name or
  the review page's title, and a short `text` (at most 80 characters): the
  agent's question for an `answer` (never its options), or the chat's title for
  `waiting` / `done` (nothing for a `review`, nothing for `started`: a message
  the phone's owner sent while the agent was busy has been picked up; its text
  never leaves). **That name, title or text can be
  agent-written** (an agent can rename its session, a review page's title is the
  agent's, and it writes its question), so these are the agent text that leaves
  through the relay. The relay operator sees them, and Apple's or Google's push
  service shows the text on the lock screen. A phone that registers with
  `{"handle": …, "quiet": true}` is sent an empty name and an empty text (the
  payload keeps its shape), and the relay itself drops names for a phone set to
  hide them. Never a token, never a full message, never a page's contents. The
  relay writes the notification text from fixed phrases around that name and text.
  Since v1.28.0 each push also carries `level` (`urgent` / `normal` /
  `passive`, from the kind), `page` (`session` / `review`) and, for several
  items of one session within 2 minutes sent as one push, `count` and the
  text "N อัปเดต" in place of the item's text: no further agent text. The root
  admin and admin-duty accounts are pushed every room's sessions, as their List
  shows them; a user token only its own room's. Since v1.29.0 the root admin
  and admin-duty accounts (never a user) are also pushed each pending rule-change
  request: kind `rules`, `page: "rules"`, the request's id, the requesting
  user's name and the first 80 characters of their message (user-written text,
  under the same quiet rule).
- A phone is registered with the token it presents (`POST /push/devices`) and
  bound to that token's SHA-256 in `push.json` (`0600`). Revoking, reissuing or
  rotating the token stops its pushes at the next tick and drops the device.
  A user's phone only hears about what that user may see on the web. Users'
  phones are capped (200 together, 20 per user, 5 per token); the admin's are
  not counted against those, so users cannot fill the admin out.
- No QR holds a token. The old connect code (`aiagent://connect?u=…&t=…`)
  carried the page's own long-lived token; its route (`POST /connect/qr`) is
  removed, and the app refuses the `t=` form from a scan and asks for a new
  code (the token in it was not a revocable device token, and the app
  registers no `aiagent` URL scheme, so a Camera scan could hand it to another
  app). The app still takes one pasted inside it, which is how App Review
  signs in to its demo server. A
  token just made on the tokens page is shown as a pairing code instead
  (below). Every QR is drawn by this service; no outside QR service is used.
- The header's **📱 App** dialog shows a pairing code instead
  (`internal/world/pair.go`): `aiagent://pair?c=pair_<43 base64url>&u=<origin>`.
  `POST /api/connect/pair` (any valid token) stores, in memory only,
  sha256(ticket) → the presented token, for 10 minutes; a token holds at
  most 5 live codes (two browsers signed in with one token each pair their
  own phone; a sixth drops that token's oldest), closing the dialog or
  asking for a new code ends the code that dialog showed
  (`POST /api/connect/pair/cancel {id}`, the id the issue answered with,
  only for the token that asked for it), at most 50 live tickets, and a
  restart empties the table. The app redeems it at `POST /aiagent/pair` (no token, 404
  while the service is off): the ticket is deleted on the first try, so one
  redeem wins, and the page's token is checked again so a revoked or reissued
  one pairs nothing. Every failure (bad shape, unknown, used, expired, revoked)
  answers the same 404 `AIAGENT_PAIR_INVALID`; 10 failures a minute from one
  address answer 429 to further misses (a live code is still taken). Every
  redeem writes `aiagent.pairRedeem` ok|denied with
  the caller's address to the audit log before anything is sent — never the
  code or a token. Both endpoints send `Cache-Control: no-store`.
- **The phone gets a token of its own** (`internal/world/devices.go`), never
  the page's: a new `kaw_` token with exactly the page's scope (the admin's,
  or one room's), stored as its SHA-256 in the state file. `GET
  /api/connect/devices` lists the phones in the caller's scope (the admin
  sees all, a room's user only theirs, an admin-duty account its own or with
  `?scope=all` every user's but never the root admin's) with no hashes, and with the name,
  platform and model the app sent when it paired (free text, cleaned on the
  server: no control or bidi characters, cut to length, platform only
  `ios`/`android`; the web shows them as text, never HTML) and the address
  it paired from; `POST
  /api/connect/devices/:id/revoke` ends one at once, audited as
  `aiagent.deviceRevoke`. `aiagent rotate-token` ends every admin-scoped
  phone, since whoever held the old token could have paired one; reissuing or
  revoking a room's token ends that room's phones; `disable` forgets them all.
  A phone's token cannot draw a pairing code (403), so a stolen phone cannot
  mint tokens that outlive its own revoke.
  Phones paired before this change hold the page's token and keep working
  until it is rotated.
- **A user token handed over as a pairing QR** (`POST /api/tokens/:id/pair`,
  admin only, `internal/world/pair.go`): right after creating or reissuing a
  user token, the admin (web or app) sends that token back with the server's
  origin and gets a one-time pairing code for it (same ticket, 10 minutes, one
  use). The server answers only if the token is that user's current token
  (not the admin's, not another user's, not a device's, not a reissued old
  one: 404 otherwise). The reply never repeats the token; `aiagent.tokenPair`
  is audited before the code is issued. The phone that redeems it gets a
  device token in that user's scope, which reissue or revoke of the user ends.
- **QR login for a browser** (`internal/world/loginqr.go`). The login page
  (no token) asks `POST /aiagent/login-qr {origin}` and draws
  `aiagent://login?i=<id>&s=<secret>&u=<origin>`; it keeps the returned nonce
  in memory and polls `GET /aiagent/login-qr/:id` with
  `X-Aiagent-Login-Nonce`. The signed-in app scans it, shows who is asking
  (`POST /api/login-qr/:id/info {secret}`: origin, browser user agent,
  address, and whether it is the phone's address), asks Face ID and approves
  (`POST /api/login-qr/:id/approve {secret}`, audited `aiagent.loginQRApprove`,
  any role). The next poll holding the nonce gets a NEW device token
  (`Web QR`) with the approver's scope, looked up again at that moment;
  `aiagent.loginQR` is audited before the token leaves. Properties:
  - three secrets, each with one party: id (QR and poll URL), secret (QR
    only; proves the approver saw it), nonce (page only; proves the poller
    asked). A photo of the QR can approve but never collect.
  - two minutes, single use (approve once, collect once; a wrong secret ends
    the request), only SHA-256 kept, in memory; a restart empties it.
  - creation 5 per address per minute and 100 live at most (429, a full
    table refuses rather than evicting); 10 wrong polls per address per
    minute lock the poll (429); every failure is the same 404.
  - never an escalation: admin approval → admin device, a user's → a device
    of that user's room. A device approving ties the browser to it
    (`parentId`): revoking the phone ends the browser, so a stolen phone
    cannot leave keys behind that outlive its revoke.
  - a browser signed in this way holds a device token, so it cannot draw a
    phone pairing code itself (the existing 403 above).
  - the remaining risk is phishing: someone shows the owner THEIR QR and the
    owner approves it. The app shows the requesting browser and address,
    refuses a QR for a server other than the profile's, and asks Face ID
    every time; approve only a QR on a screen in front of you.
  - only these two routes are unauthenticated; a test walks every route and
    checks every other `/aiagent/api` one answers 401 without a token.
- **What a phone's token may call** is an allowlist
  (`internal/world/devicegate.go`), like a user token's: sessions (read,
  message, answer, stop, name, look, model, resume, restart), reviews, the snapshot,
  faces, uploads, its own push registration and the device list. Root's
  vault, updates, CLI updates, provider accounts, policy, room policy (`POST
  /rooms`), Codex model, environments and any route added later answer 403
  `AIAGENT_DEVICE_FORBIDDEN` to a phone, admin or not; those stay on the web
  with the admin's own token. A room's phone is held to the user allowlist as
  well. A room's own vault (v1.29.1) is reachable from that room's devices
  (and an admin device naming a room), never root's (`deviceRoomVault`).
- **User tokens made from an admin phone end with it.** An admin phone may
  list, make, reissue, revoke and set the duty of user tokens, because every
  token it makes or reissues records that phone (`createdByDevice` in the
  state file). Revoking the phone, or `aiagent rotate-token` (which ends
  every admin phone), gives each of those a hash no one holds (they stop at
  once; the rows and rooms stay, to be reissued from the web) and ends the
  phones paired under them. A token reissued on the web is no
  longer tied to any phone.
  Phones are capped per scope: 100 for the admin, 20 per room.

- **Photo faces** (`internal/world/faces.go`, any role, each token only its own;
  answered by the main service even in `--os-users` mode):
  - `GET /api/faces` → `{"accountForAll","characterOnly":[ids],"account":"<v>"|"","sessions":{id:"<v>"}}`,
    `<v>` = first 16 hex of sha256 of the stored PNG.
  - `GET|PUT|DELETE /api/faces/account` and `/api/faces/sessions/:id`: GET is
    `image/png` with `ETag: "<v>"`, `Cache-Control: private, no-cache`, 404 when
    none; PUT takes the raw `image/png` or `image/jpeg` body (≤ 2 MB, 16–2048 px
    a side, else 415/413/400) and answers `{"v"}`; DELETE is idempotent.
  - `PUT /api/faces/settings` `{"accountForAll":bool,"characterOnly":[≤ 500 ids]}`
    answers the manifest.
  - Stored in `<state-dir>/faces/<owner>/` (`admin`, or the user token's id):
    `account.png`, `s_<sessionId>.png` (at most 300, 409 when full),
    `settings.json`. Directories `0700`, files `0600`, written by temp file and
    rename; path parts come only from checked ids (`[A-Za-z0-9-]{1,64}`).
  - A photo is decoded and encoded again as a PNG of at most 512 px a side, so
    EXIF, GPS and every other chunk or segment the phone wrote is dropped; the
    original bytes are never kept. Writes are audited and rate limited like
    every other write, with ids and sizes only, never the picture.
  - Revoking a user token deletes that user's photos. A reissued token keeps
    them (the id stays).

- **Updating from the page** (`internal/world/selfupdate.go`, admin only, audited):
  the service fetches the upstream of the checkout `packaging/install.sh` was
  run from (recorded in `<state-dir>/source`, or `--update-repo`) and offers an
  update only as a clean fast-forward. Applying runs `aiagent self-update` in its
  own session: `git pull --ff-only`, `packaging/install.sh`, restart. It trusts
  the upstream branch exactly as running `install.sh` by hand does. On Linux the
  systemd unit keeps the service read-only outside its state directory, so the
  check works but the update fails there with that reason; update by hand.

- **Updating from a release** (`internal/world/selfupdate_release.go`,
  `internal/release`, admin only, audited as `aiagent.update.release`): the
  🔔 asks `api.github.com` for the latest release at most every 6 hours (an
  admin may ask now). `POST /aiagent/api/update {"release":"vX.Y.Z"}` accepts
  only the current latest release, and only when it is newer than the running
  version, so an old signed release cannot be replayed to downgrade. Downloads
  go only over https to `github.com`, `objects.githubusercontent.com` and
  `release-assets.githubusercontent.com`, redirects included, from the
  release's own download URLs, with size caps. Nothing is installed or run until
  `SHA256SUMS` verifies against the ed25519 release key compiled into aiagent
  (`internal/world/release_pubkey.go`), the archive's sha256 is the one listed,
  and the archive holds exactly `aiagent` and `agcmd` as plain top-level files.
  `aiagent self-update --release-dir` verifies the folder again itself (it sits
  in the writable state directory), stages and optionally codesigns the
  binaries beside the live ones, keeps `.prev` copies, renames them into place
  and restarts the service. What this trusts: the owner's release key, and only
  that; whoever controls the GitHub account or the network cannot pass a
  release without it. The private key lives off the repo on the release Mac
  (`packaging/release.sh`). On Linux, as root under systemd, the installer runs
  as a transient unit (`systemd-run`), outside the service's read-only sandbox;
  a non-root systemd instance still cannot write its binary and fails with that
  reason.

## The browser surface

- Strict CSP: `default-src 'self'`, `script-src 'self'`, `frame-ancestors
  'none'`, `base-uri 'none'`, `form-action 'none'`. **No inline script.**
- `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`.
- A **review page is agent-authored HTML** and is therefore treated as hostile:
  it opens in an iframe with `sandbox="allow-scripts"` and `default-src 'none'`,
  behind a single-use ticket that expires in two minutes. While the page says
  it covers its own view (its enlarge, `aiagentReviewFull`) the frame covers
  the browser window; it keeps the same sandbox, no network and no token, and
  the page's ✕ / Esc or a reload gives the window back.
- A **room's preview page** is agent-written too, and lives on an origin that
  may serve other applications. It is framed by a small shell of this service
  and sandboxed without `allow-same-origin`, in the frame and again in the CSP
  of every response, errors included. Response headers from a room are an
  allowlist. Content is reached by a 192-bit capability bound to one room and
  one viewer, dead ten minutes after the shell closes, eight hours at most, or
  at once when the room's (or the admin's) token is revoked or replaced. The
  preview host answers nothing else, and the rest of aiagent does not answer on
  it. What this does not stop: a page can look like a sign-in form; anyone who
  gets a live capability address can read that one page; and a script running
  in another application **on the preview origin itself** can act as its viewer
  there, because it shares the origin.
- A **room's agent** runs every command in Claude Code's bubblewrap sandbox,
  where `~/.claude` is read-only and unix sockets are blocked. It files reviews
  and asks for captures by leaving a file in `~/work/.aiagent/in/`, which the
  room's own instance (the same user, outside that sandbox) collects. The
  instance never follows a link there, refuses hard links, fifos, files of
  another owner and world-writable folders, writes only names it chose
  (created fresh, then renamed), and checks that a page is UTF-8 HTML of at
  most 3 MB. A capture is started by the admin service only: it polls each
  room's instance over that room's root-owned socket, so the room is the socket
  it dialled; the only thing it takes from a room is a 32-hex request id. It
  captures that room's page alone, with the viewer grant checks, one at a time,
  20 an hour per room, audited, and returns the pictures over the same socket.
- Scene images are served from an embedded filesystem through a name
  allowlist, so a path can never escape into the real filesystem.

## Input

- **Uploads accept images and zip archives only**, verified by content rather
  than by filename or declared type (an image by its magic bytes, at most
  3.5 MB; a zip by reading its directory, at most 50 MB, never empty), stored
  `0600` under a random name, and deleted automatically after 7 days. Maximum
  10 per message.
- **A zip is stored, never opened.** The service does not unpack it, does not
  turn a name inside it into a path, and does not serve it back to a browser
  (the read route admits picture names only). What an agent does with the
  archive happens in that agent's own sandbox, as with any file it is given.
- The HTTP body limit is 51 MB so that a zip can arrive. It applies to every
  route, and the body is read before the token is checked, so a request
  without a token can make the service hold up to that much for a moment.
- Model names are checked against a regex or the provider's real list.
  `~/.codex/config.toml` is edited only on its top-level `model` line.
- **Returning a raised model (v1.30.0).** The service itself types
  `/model <default>` into a Claude Code session whose model ranks above its
  default, at two points only: the session's context was cleared, or a review
  was filed for it. No timer does it. The id typed is the admin's stored
  default, re-checked against the same regex and list at that moment, and it
  goes down the same pane route as the web's model switch (argv to tmux, no
  shell string). It is typed only into a resting session in a pane the service
  owns; Codex, Antigravity and terminal sessions are never typed into. A model
  is only lowered, and only between models the admin's tiers name (`POST
  /policy/tiers`, admin only, same validation). Each return is audited as
  `aiagent.modelRevert` (intent, then result; session id and model ids hashed)
  and shown on the session (`modelRevert`: two model ids, a time, how).
  A room agent can cause a return by filing a review, which names a session
  id: that reaches sessions of its own room's instance only, and all it can
  do there is lower a raised model to the default. It cannot name the model
  or raise one.

- **Restart on a newer Claude Code** (`POST /sessions/:id/restart`) is stop
  then resume, with the same commands (argv, no shell string) and one audit
  record (`aiagent.restart`). Admin and the admin's phone only, as resume is; a
  user token gets 403. It refuses a session that is working or waiting for an
  answer, and one the web could not both stop and resume.

## Accounts

Switching accounts runs the provider's own login flow; this service never
handles a password and never stores a provider credential.

To tell Claude sign-ins apart (quota per account, two logins on a Mac), the
service and `aiagent statusline` read Claude Code's stored token (env
`CLAUDE_CODE_OAUTH_TOKEN`, the macOS keychain item through
`/usr/bin/security` with argv only, or `.credentials.json`) in memory and keep
only a 16-hex truncated SHA-256 of it (`internal/world/claude_account.go`).
The token is never written, logged or returned; the key also names the reading
file, and is checked against `^[0-9a-f]{16}$` before it is used in a path.

**macOS: putting a web Claude sign-in in the Keychain**
(`internal/world/claude_keychain.go`). When a web sign-in leaves the new
login in `~/.claude/.credentials.json` and an older one in the Keychain item,
the service replaces the item: it writes the old item's content to
`<item>.aiagent-backup`, deletes the old item and creates a new one with the
file's content, reads it back and only then removes the file. Every secret is
typed hex-encoded on `security -i`'s stdin (a line of at most 4032 bytes,
Claude Code's own limit; longer is refused, never moved to argv); argv holds
only the service name and account (`$USER` checked against
`^[a-zA-Z0-9._-]+$`). Nothing is replaced unless the backup was written, and a
new item whose read-back does not match is deleted so it cannot hide the
file. It runs automatically only at the clean end of a sign-in this service
started and only for a file modified after that start (a leftover file never
replaces the Keychain); otherwise only on `POST /accounts/claude/keychain
{"key": "<16 hex>"}` (admin only, audited as `aiagent.claudeKeychain`), which
acts only when the file still holds the login of that key. The answer carries
where the login now is and its key, never a token. Linux and rooms have no
Keychain runner and answer 409 `AIAGENT_NO_KEYCHAIN`.

**Each room signs in its own AI accounts** (`--os-users`). A room user may
call `GET /accounts` and `POST /accounts/(claude|codex|agy)/(login|code|cancel|logout)`
whatever Business Mode says; the request goes only to their own instance,
which runs as their OS user and writes only their home. A phone or
QR-signed browser may call the same routes for its own room only (a user's
device cannot name another room; an admin-duty device reaches its home
room); the main service's own accounts answer 403 to every device and stay
on the web with the admin token. A sign-in or sign-out of a room's own
Claude restarts that room's main session (`agent-loop.sh` `watch_login`,
which reads only that room's home). Business Mode now decides
only the model choice.

**Rooms inherit the root admin's AI accounts** (v1.25.0, `--os-users`). Until
a room's "use my own AI accounts" switch is on, it runs on **root's own Claude
sign-in**. State plainly: every agent in such a room works on, and is billed
to, the root admin's Claude account, and can read the access token in its own
home. How it is handed down (`internal/world/roomclaude.go`):

- `aiagent room-env-sync` (root, `aiagent-room-env.service`, every minute and
  after a switch) reads `/root/.claude/.credentials.json` and hands each
  inheriting room **only the access token** (8 hours), its expiry, scopes and
  plan; never the refresh token and never root's MCP sign-ins. A room can use
  root's account for the life of the token it holds; it cannot renew it, so
  it can never refresh, rotate or sign out root's login. Only root refreshes:
  the main service runs root's own `claude -p --no-session-persistence`
  (argv, in root's tmux) in the token's last minutes while some room inherits.
- The writer is `aiagent room-claude-write`, run as the room's own user (no
  supplementary groups, empty environment, input on stdin; it refuses to run
  as root) for accounts `osuser.sh` made only (`roomAccount`). It writes the
  room's `~/.claude/.credentials.json` 0600 and keeps the room's own sign-in
  aside in `~/.claude/.credentials.own.json`, put back when the switch is
  turned on. Root never writes into a room's home.
- No route returns a token: `GET /accounts` says only `inherit`
  (`root`/`waiting`/`unavailable`) and `shared`.
- Root's own Codex sign-in is never handed down: its ChatGPT login renews
  with a refresh token that is replaced at each use, so a copy in a room would
  sign root out. Since v1.26.0 the rooms' Codex inherits an **OpenAI API key**
  the admin enters instead (below). Antigravity is not handed down
  (`inherit: unavailable`, `inheritNote` says why): its sign-in file holds the
  Google account's refresh token, which would give a room root's Google
  account with no end date, and agy was not shown to work with an access
  token alone.

**The rooms' Codex API key** (v1.26.0, `internal/world/roomcodex.go`). State
plainly: every inheriting room's Codex works on, and is billed to, the OpenAI
API organisation of that key, and its agents can read the key in their own
home (`~/.codex/auth.json`). An API key does not expire on its own: to take it
back, remove or change it on the web **and revoke it in the OpenAI
dashboard**, because a room may have copied it.

- Entered once on the web: `POST /accounts/codex/api-key {"key":"sk-..."}`
  (or `{"remove":true}`). The admin's (and an admin-duty account's) only, on
  the main service: never forwarded to a room (also with `X-Aiagent-As`), 403
  for a user token, closed to phones (`devicegate.go`), 409 on a room's own
  instance or a host without rooms, one write a second. The input is a
  password field; the answer is only `{"provider":"codex","apiKey":bool}`; a
  bad key is refused (400) without echoing it.
- Audited as `aiagent.codexApiKey` with the params `codex` and `set` or
  `remove` only: the key is not in the audit record, its hash, the log or any
  error text.
- Kept in the main service's state folder, `<state>/codex-api-key`, 0600,
  root only (`/root/.local/state/aiagent`, 0700). Root's `~/.codex` is not
  touched: root's own Codex keeps its ChatGPT sign-in.
- `GET /accounts` on the main service says only whether a key is set (codex
  `apiKey`); in a room, codex `inherit` is `root` (the key is in the room) or
  `waiting`. No route returns the key.
- Handed down by `aiagent room-env-sync` (root, no network) to
  `aiagent room-codex-write`, run as the room's own user with the key **on
  stdin** (never in argv or the environment), which writes
  `~/.codex/auth.json` 0600 as `codex login --with-api-key` would
  (`{"auth_mode":"apikey","OPENAI_API_KEY":...}`), keeps the room's own Codex
  login aside in `~/.codex/auth.own.json`, and marks the home with
  `~/.codex/.aiagent-inherited` (the SHA-256 of the file it wrote, so a login
  the room makes itself meanwhile is kept, never overwritten). Turning the
  switch on, or Business Mode giving rooms their own Codex, removes the key
  from the room and puts its own login back.
- Free text shown on the web is redacted for `sk-` keys (`Redact`), so a
  Codex status line or a CLI's output never shows the key.

**Installing Antigravity from the web** (v1.26.0). "Update all CLIs" on a
Linux main service installs a missing `agy`: it runs `tmux run-shell
'<this aiagent>' install-agy` (the only thing in the shell line is this
binary's own path, quoted), which does what Google's
`https://antigravity.google/cli/install.sh` does: reads the platform's
manifest from Google's updater, downloads the archive it names (refused
unless https), checks its SHA-512 against the manifest and writes only the
binary to `~/.local/bin/agy` (no shell profile edits). Nothing is written when
the checksum does not match.
- `POST /accounts/own {"on":bool,"room":"name"}` is the main service's own
  route (never forwarded): a user token, or its phone, flips only its own
  room (another room: 403); an admin names the room (body or
  `X-Aiagent-As`), an admin-duty account's default is its home room; an
  unknown room is 404. It is audited (`aiagent.ownAccounts`) and limited to
  one write a second. The record is `<state>/own-accounts.json` (0600); the
  rooms read `/run/aiagent-room/own-accounts` (names only, 0644, root-owned).
- A `CLAUDE_CODE_OAUTH_TOKEN` still in a room's environment (an
  `/etc/aiagent/claude.env` from before v1.25.0) is never used: it is dropped
  (`env -u`, argv only) from everything the room starts, and `agent-loop.sh`
  unsets it.

> **`codex login` logs you out the moment it starts.** If the flow is
> interrupted you are left signed out, and you must finish it on the machine to
> get back in. This is the CLI's behaviour, not something this service can fix.

**Claude for every room** (the shared `claude setup-token` token,
`/claude-token` routes, `aiagent claude-token`, `aiagent-claude-token`) was
removed in v1.25.0: rooms inherit root's own sign-in instead (above).

## Vaults: root's and each room's (v1.29.1)

Tokens for outside services (GitLab, GitHub, others) live in a vault:
`vault.json` (names, provider, purpose, dates) and `vault-secrets.json` (the
values), both `0600`, written through a temp file
(`internal/world/vault.go`). A value is write-only: it is sent once, never
returned by any route, never logged, never an audit parameter.

- **Root's vault** is the main service's state folder (root). Only the admin
  token (web) and admin-duty accounts without `X-Aiagent-As` reach it; no
  device does, no room can read the file.
- **A room's vault** is the room's own instance's state folder
  (`/home/<room>/.local/state/aiagent`), owned by the room's OS user. A user
  token's vault calls (`GET/POST /vault`, `POST /vault/<12 hex>/edit|remove`,
  `userVaultPath`) are allowed only with a room and are forwarded to that
  room's socket alone (`route`): a user's `X-Aiagent-As` is ignored, so it
  cannot name root or another room. An admin with `X-Aiagent-As: <room>`
  manages that room's. The main service audits `aiagent.forward` (actor,
  path hash); the room audits `aiagent.vaultAdd|Edit|Remove` with the name
  and provider only. Tests: `vault_room_test.go`.
- **Use in a room:** `aiagent git-credential --name NAME get` run by the room
  (its `$HOME`, no `--state-dir`) reads the room's own vault and answers only
  `https` to the token's own provider host (`github.com`, `gitlab.com`).
  Anything the room runs as its OS user can read its own vault file: the
  vault keeps a room's tokens from other rooms and from the web, not from the
  room's own agents.

## Remote workspace of a room (v1.32.8)

A room whose agents work on another machine has one optional remote
workspace, `{host, path}`, set by an admin (`internal/world/remotews.go`).

- **Input.** `host` is an ssh `Host` alias, `^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`
  (no `user@`, no leading dash, so never an ssh option). `path` is an absolute
  POSIX path, `^/[A-Za-z0-9._/@+-]{1,200}$`, no `.`, `..` or empty segment, no
  trailing slash. Anything else is 400; nothing is escaped or quoted, it is
  refused. The value is validated when stored, again by the room that
  receives it, and the instruction text is built only from those values.
- **Storage and access.** In `user-rules.json` (root, `0600`) under
  `remoteWorkspaces`, by room. `GET|PUT|DELETE /rooms/:room/remote-workspace`
  are not in the user route list: user and external tokens get 403, devices
  too. Admin and admin-duty accounts only; changes are audited
  (`aiagent.remoteWorkspaceSet|Delete`, params hashed). A user sees only the
  value of its own room in its snapshot (`remoteWorkspace`).
- **Trust boundary.** A new session names `workspaceType: "remote"` and the
  target; the main service compares the target with the stored value and
  rejects any difference (400), so a browser never chooses host or path. It
  forces `worktree: false` and sends the room the target in
  `X-Aiagent-Remote-Host/-Path` (like `X-Aiagent-Creator`: a browser's own are
  never forwarded). A room without the headers cannot open a remote session.
- **What the server never does.** It does not connect to the host, read or
  write a key, an ssh config or a known_hosts, or run anything with the host
  or path. The only use is a fixed sentence in the agent's instructions
  (Claude `--append-system-prompt`, Codex `developer_instructions`,
  Antigravity head of the first prompt, all passed as argv, no shell). The
  agent runs `ssh <host>` itself with the user's own key and config, as
  before. The room's own rules stay authoritative (the sentence says so);
  it is an instruction, not a sandbox: what the user's key may do on that
  host is decided there.
- Tests: `remotews_test.go` (hostile inputs, roles, trust boundary, argv).

### Several remote workspaces per room (v1.32.12)

- **Model.** A room has a list (at most 10) of `{host, path, label?}`; one host
  may have several paths. Validators are unchanged; a label is
  `^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$`; a repeated host+path or an 11th entry
  refuses the whole write (400). The stored file is read leniently (the v1.32.8
  single object is a list of one; an entry that fails the validators, a repeat
  or an 11th is dropped), so a hand-edited file puts nothing unchecked in front
  of an agent.
- **Open-session trust.** The browser names one entry; the main service takes it
  only if host and path are byte-equal to a stored entry (no prefix: `/home/x/sub`,
  `/home/x/../etc` and `/home` are 400 when `/home/x` is stored; no trimming or
  slash folding; an `index` must be that entry's). The room gets the chosen entry
  and the others in `X-Aiagent-Remote-Host/-Path/-Label/-Also` and validates them
  again. The "also allowed" text lists only validated stored values and grants
  nothing: the room rules above stay authoritative and the agent is told to ask
  the user before moving.
- **Audit.** `aiagent.remoteWorkspaceSet|Replace|Add|Remove|Delete`; the result
  record carries `before=N after=M` only. Host, path and label are never logged
  (the params are hashed).
- Tests: `remotews_multi_test.go`.

## External rooms: home isolation (v1.29.1)

A room whose duty is `external` runs both of its units with
`ProtectHome=tmpfs` and `BindPaths=/home/<room>`: under `/home` it sees only
its own home. The main service (`ProtectSystem=strict`) cannot write
`/etc/systemd/system`; setting a duty starts `aiagent-osuser-isolate@<room>`
(root, oneshot), which runs `osuser.sh isolate <room>`: it reads the
root-owned duties file, writes or removes
`aiagent-user@<room>.service.d/10-external-isolation.conf` and the same for
`aiagent-user-tmux@<room>`, and restarts the units only when that changed.
The room name is checked against `^[a-z][a-z0-9-]{1,30}$` before the unit
name is built and again in the script, which also refuses a user outside the
`aiagent-users` group. A host without the unit refuses a change to
`external`. The agent CLIs live in `/usr/local/bin` (agy since v1.29.1:
root-owned `0755`, SHA-512 checked against Google's manifest), which both
sandboxes can read.

## Environments

The admin records which environment is dev, uat or prod, and its variables
(values write-only, `0600`, apart from the metadata). Rooms whose duty builds
code get dev and uat values as files in their own home; a prod value never
reaches a room. Design, delivery and threat model: [ENVIRONMENTS.md](ENVIRONMENTS.md).

## Shared mode vs `--os-users`

Without `--os-users` the service runs in **shared mode**: every user token works
in the admin's own account. A user can then see and type into the admin's
sessions, and the agents run as the service's OS user. So in shared mode the
service refuses to make a new user token, a new user's phone or a new user's
browser sign-in (`409 AIAGENT_SHARED_MODE`). Admin tokens and devices paired by
the admin are not affected.

- **Shared mode:** a user token works, but only in the admin's account. Existing
  user tokens keep working after an upgrade; revoke the ones you do not need
  (the Accounts panel shows how many there are).
- **`--os-users`** (Linux, systemd, as root; `sudo ./packaging/setup.sh` does it):
  each user token gets its own OS user and its own room, and cannot see the
  admin's sessions. This is the mode to use for more than one person.
- **Unsafe override:** `AIAGENT_ALLOW_SHARED_USERS=1` set in the service's
  environment lets shared mode make user tokens again. The service logs a
  warning at start. Use it only when every user may control the admin's sessions.

## Privileges

Run it as the **same unprivileged user as the agents it watches**. It needs
read access to `~/.claude`, `~/.codex` and `/proc`, and it needs to run `tmux`,
`claude` and `codex`. It needs nothing else — in particular it does not need
root. The systemd unit uses `ProtectSystem=strict` with a single writable path.

Root is only justified if you deliberately want one instance to watch several
users, and it widens the blast radius of any bug to all of them.

## Threat model

**Defended against**

- An unauthenticated network client: 404 while disabled, 401 without the token,
  lockout on guessing.
- Command injection through any request field: there is no shell to inject
  into, and workspaces resolve through a fixed table.
- A hostile review page: sandboxed, single-use ticket, no same-origin access.
- An upload that is neither an image nor a zip, or an image bomb by count.
- Accidental credential leakage into the page: redaction plus the blanket rule
  on monitor commands.

**NOT defended against**

- **Anyone who has the admin token.** It can read every watched conversation
  and type into any dispatchable session. Treat it as equivalent to a shell as
  that user. A user token (a room) is narrower — its own sessions, read-only
  elsewhere, see the admin/user table under *Rooms* — but it still types
  into that room's agent, which runs commands as the room's OS user.
- **Anyone with local read access to the state directory or the agent homes.**
  File permissions are the only boundary there.
- **A malicious or compromised agent.** This service faithfully relays what
  agents write. Prompt injection reaching an agent is outside its control; it
  can only reduce what that reaches *you*.
- **Mutually distrustful tenants.** There are two roles, admin and user, and a
  user's requests go to their own room's instance, but it is still one
  operator's machine: the admin sees every room, and rooms share the host.
- **A room opening the service to the internet.** A room's agent runs on the
  same machine, so it can reach the service's loopback port and could start a
  tunnel to it on its user's say-so. Outbound network limits for rooms are the
  host's job.
- **Traffic interception.** There is no transport security of its own on
  loopback. Anything beyond this machine must be wrapped by you.

## Posture chosen for this deployment (owner, 2026-11-06)

The owner's instance runs behind a Cloudflare Tunnel on a public hostname with
**the token as the only gate** — Cloudflare Access was offered and declined.

Written down plainly so nobody has to guess later: that means the whole of
"NOT defended against" above applies to anyone on the internet who obtains the
token, and the lockout (10 wrong tokens per address per 5 minutes) is the only
thing standing between a guesser and the service. It is a 32-byte random
token, so guessing is not the realistic risk; losing or pasting it is. Rotate
with `aiagent rotate-token` the moment you suspect it has leaked — the old one
stops working immediately.

### "Remember on this device" (2026-11-07)

The token lives in `sessionStorage`, so closing the tab forgets it. That is
still the default and still the right one on a shared machine.

A home-screen PWA gets a fresh session on every cold start, which meant
pasting the token in each time you glanced at your phone — enough friction to
defeat the point of having it there. The login now offers a checkbox that puts
the token in `localStorage` instead. It is **off unless ticked**, "Sign out"
clears both stores, and `aiagent rotate-token` still kills a remembered token
everywhere at once.

What ticking it means: anyone with the unlocked device has the service. On a
phone with a passcode that is the same bar as the phone itself; on a shared
desktop, leave it off.

### SSH on the same tunnel (owner, 2026-11-07)

The tunnel now carries a second hostname, `ssh.example.com`, routed to
`ssh://localhost:22` so the owner can reach the shell from the MacBook. That
one **is** behind Cloudflare Access; the setup is in
[REMOTE_ACCESS.md](REMOTE_ACCESS.md).

The two gates are deliberately different. The web UI is a home-screen PWA with
no interactive login, so it carries a token. A shell is not that.

The order matters: the Access application has to exist before the tunnel
carries the route. Between the two, the hostname is a public SSH prompt, and
on a default macOS that prompt accepts passwords.

That happened for a few minutes on 2026-11-07. The route went live first,
because `lsof -nP -iTCP:22 -sTCP:LISTEN` printed nothing and was read as
"Remote Login is off" — but macOS socket-activates `sshd`, so launchd holds
the socket and a process listing shows nothing either way. The ingress is
commented out again and `ssh.example.com` answers 404 until the Access
application exists.

Two lessons worth keeping:

- **Ask a service whether it is up by connecting to it.** `ssh -o BatchMode=yes
  example@127.0.0.1 true` answers in one line; a process listing does not.
- **Keys only, before the route goes live.** With `PasswordAuthentication no`
  the same mistake is an annoyance, not an incident.

## Before you expose it

- [ ] `aiagent status` shows enabled, and you hold the token privately.
- [ ] `lsof -nP -iTCP:8890 -sTCP:LISTEN` shows `127.0.0.1`, never `0.0.0.0`.
- [ ] A private network or authenticating proxy is in front of it — or you
      have decided, as in the posture above, that the token is the only gate,
      and you keep it private and rotate it if it may have leaked.
- [ ] Pairing codes: at most 5 live per token, closing the 📱 App dialog
      ends the code it showed, and every redeem is in the audit log
      (`aiagent.pairRedeem`). A code on screen can pair one phone until then.
- [ ] Paired phones: each has its own token, listed in the 📱 App dialog;
      revoke a lost phone there (it takes the user tokens it made with it).
- [ ] Behind a tunnel or proxy with one public name, consider
      `--allowed-hosts <that name>`.
- [ ] The state directory is `0700` and owned by the service user.
- [ ] You have read what the token actually grants, above.
