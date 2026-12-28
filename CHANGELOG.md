# Changelog

All notable releases of **AI Agent World (`aiagent`)** are documented here.
GitHub Releases retains binary archives for only the **5 most recent versions** to save storage; older versions remain tagged in git and summarized below.

## v1.38.2 (2026-12-28)

- docs(skills): `self-review` asks for the real case behind every guard an agent adds, and sorts a change into core and supporting; `send-review` puts the core sections first, marked, and lists doubtful guards for the person to cut or keep.

## v1.38.1 (2026-12-27)

- fix(web): the night queue card moved from the Review tab to the Job tab, above the task board: it is work to hand out, not a page waiting for review.

## v1.38.0 (2026-12-26)

- feat(night-queue): the admin approves short bug tasks in the evening, and the service types them one at a time into one chosen Claude Code session when it is at rest, to be checked as review pages in the morning. Off until turned on (the Review tab); admin only, closed to phones; the service never pushes or merges, but the ban on the agent doing so is an instruction in the message (`docs/NIGHT_QUEUE.md`).
- feat(context): a context cap. The admin sets the tokens (200K to 600K, or no limit) at which every Claude Code session aiagent starts compacts itself, instead of growing to the model's whole window and re-reading it every turn (settings, "Model tiers"; `CLAUDE_CODE_AUTO_COMPACT_WINDOW`). Off until set; applies when a session starts or restarts. Rooms need the new `packaging/agent-loop.sh`.
- feat(hooks): `guard-danger`, a room hook that blocks commands that take the machine down or wipe it: reboot and shutdown, a recursive delete of `/`, the home folder or a system folder, a disk format, a forced `git push`. A guard against a mistake, not a sandbox (`docs/CONTEXT_STANDARD.md`, section 8).
- feat(research): `aiagent research` runs in any project folder without a workspace being added first: outside a workspace the job reads the git repository the folder is in (or the folder). Roots that are too wide or hold credentials (`/`, the home folder, `.ssh`, the state dir) are refused.
- docs(skills): `right-model` now sends every read-only one-shot question to `aiagent research` (the API credit) before a session turn or a subagent is spent on it.

## v1.37.0 (2026-12-25)

- feat(relay): relay v2 for the phone app, over the operating system's own TLS 1.3, end to end through a relay that sees only ciphertext. Off by default: nothing starts without `--relay-tls` (or `AIAGENT_RELAY_TLS=1`) and `--relay-url`. Still a test path: AI-assisted review, not an independent audit (`docs/V6_RELAY_TLS_V2.md`).

## v1.36.1 (2026-12-25)

- fix(models): the return to the default model after a hand-in failed, and was tried again every two minutes, once Claude Code no longer listed that version (Sonnet 5.5 after 5.6 came out). It now goes to the newest version of the same family.

## v1.36.0 (2026-12-23)

- change(reviews): the Review tab lists only what still waits: pages to check and requests for the admin that have not ended. Finished work leaves the list; "All" in the new choice above it shows everything again, for the admin and a room's user.

## v1.35.2 (2026-12-23)

- fix(admin-actions): with several admin sessions pinned, approved requests waited for ever. The admin now chooses once, in the Review list, which pinned session takes them (`POST /aiagent/api/admin-actions/session`, admin only, audited); the choice follows the session through a resume, and no other session takes its place when it is off.
- feat(admin-actions): requests of one project are sent one after another, as each merge moves the branch the next one lands on.

## v1.35.1 (2026-12-23)

- fix(chat): the conversation jumped away from its newest message when its box changed size (the full window while typing, the on-screen keyboard, a picture or font that arrived late), and a full redraw threw a reader to the top. It follows the newest message until the reader scrolls up, and keeps their place after that.
- fix(chat): on a tablet held upright the page scrolled instead of the chat, which opened at its oldest message. The chat has its own box there now.
- feat(chat): "↓ Latest" at the foot of the chat goes back to the newest message; it shows only while scrolled up.

## v1.35.0 (2026-12-23)

- change(reviews): a room's user reviews and passes their own room's work again, on the web and their phone (admin only since 1.33.0). The pass sends the merge request to the admin by itself; only the admin approves the merge. The admin's card marks work the room passed itself and opens its review and code changes.
- feat(admin-actions): a room's user can also ask for the merge of a page passed earlier ("Make the request").

## v1.34.1 (2026-12-23)

- fix(admin-actions): a closed or finished request leaves the admin's list at once; it stays on its review's page. A room's user still sees how the last three ended. A request the admin is working on is listed with the open ones.

## v1.34.0 (2026-12-23)

- feat(admin-actions): the admin session can take work from the queue itself: `aiagent admin-action list [--json]` shows the approved requests, `start ID` takes one (status "doing", nobody else gets it) and prints what to do. The commit is fetched from the room as soon as the owner approves, so this also works with no pinned session.
- feat(admin-actions): `done --image REF` records the deployed image; the room sees it with the MR number. "doing" is shown on the web, and a request stuck there can be sent again or closed.
- fix(admin-actions): a request waited for ever when the admin session had ended its turn with a question in plain words ("needs an answer"). It is sent now, with a line that it is not the answer to that question; a menu on screen still blocks it.

## v1.33.3 (2026-12-23)

- feat(admin-actions): a room's page that was passed before (or whose pass made no request) has "Make the request" in its review: the admin's press records the merge request for the commit shown, and the separate approval still follows (`POST /aiagent/api/admin-actions`, admin and admin's phone, audited `aiagent.adminActionRequest`).
- feat(admin-actions): "Also deploy to UAT after the merge" at approval adds one fixed line to the admin session's message (UAT only, never Production); `aiagent admin-action done` takes `--uat passed|failed` too.
- change(admin-actions): the message asks the admin session to fetch the target branch into the shared checkout rooms clone from.

## v1.33.2 (2026-12-23)

- fix(reviews): "Send to the agent" was greyed out for a page filed from another machine (over ssh) or without a session, so its answer had to be copied and pasted. The review dialog now offers the running sessions of the same room, admins first; the chosen one gets the answer with a line saying another session filed the page. Audited as part of `aiagent.reviewDecision`.

## v1.33.1 (2026-12-23)

- fix(security): built with Go 1.26.12 and golang.org/x/net 0.64.0, which fix the known vulnerabilities `govulncheck` reported in `net/http`, `mime/multipart` and `x/net`.
- test: the checks that were red on every commit are fixed. The relay interop run turns the relay switch on (off by default since 1.32.37), and the room loop tests no longer need a `sleep` that runs under another name.

## v1.33.0 (2026-12-23)

- **Breaking for room users:** `POST /reviews/:id/decision` is admin only (403 `AIAGENT_ADMIN_ONLY`). A room's user and their phone still read a review and compose a reply, but no longer pass it or send it back.
- feat: requests for the admin (merge requests). The admin's pass of a room's review page records a pending request; a second approval sends the reviewed commit, as a git bundle made by the room, to the one pinned admin session, which reports with `aiagent admin-action done|failed`; the room is told how it ended. Nothing is made until `<state>/merge-repos.json` lists the repository with its rooms. New: `GET /admin-actions`, `POST /admin-actions/:id/(approve|reject|retry)` (audited), a `review` push for a waiting request. Rooms need the same release to make bundles. Decision record: `docs/adr/0005-admin-actions.md`.

## v1.32.38 (2026-12-23)

- feat(sessions): after Claude Code is updated, a session still running the old version says so under its model, with one button that stops it and brings the same conversation back on the new version (`POST /aiagent/api/sessions/:id/restart`, admin and the admin's phone, audited `aiagent.restart`). It waits while the session is working or has a question open. Installs that do not name the binary by its version (npm) show nothing.
- fix(resume): Resume, wake and "Send to agent" failed with `AIAGENT_SESSION_COPY_ONLY` for a stopped background job: it keeps the options it was started with, and Claude Code 2.1.354 answers any flag with a copy. The copy is removed and the session is brought back without flags.
- feat(gpunode): `gpunode`, an MCP server for sharing one GPU box (tokens, roles, quotas, training and deployment from fixed recipes). A separate command; nothing in the service changes. See `docs/GPUNODE.md`.

## v1.32.37 (2026-12-16)

- feat(relay): slice relay-quota, on branch `feat/relay-quota` (AI-assisted, not reviewed, not deployed; gate G1 stays; no version bump). A per-host "use the relay" switch (`useRelay` in `policy.json`, default off; admin only `POST /relay/enable` audited as `aiagent.relayEnable`, `GET /relay/status`; both refuse a user token and anything that came over the relay): `--relay-noise` dials the relay only while it is on. Relay Worker: an optional Ed25519 entitlement token (`ENTITLEMENT_PUBKEY`, public key only; unset = exactly as before) sent in a new `register` control message, device cap from the token, live minutes per day and upload bytes per month in the Durable Object (Worker variables `QUOTA_MINUTES_PER_DAY`, `QUOTA_UPLOAD_MB_PER_MONTH`, `QUOTA_TIERS`), refusals with close codes 4403 and 4429. Presence check ("still here?", 10 min Starter, random 90 to 120 min Max and Ultra, 60 s to answer, closes only that connection) over two bridge routes with no new mux frame. `GET /relay/status` shows connected, bound and the quota numbers. See `docs/V6_RELAY_QUOTA.md` for what is not enforced yet.

## v1.32.36 (2026-12-16)

- feat(relay): slice G2, built on branch `feat/relay-g2`, second review done, fixes in progress (AI-assisted review, not an independent audit; gate G2 is not lifted). A paired phone may mutate over the relay: send message, answer, stop/model/mode/keys/resume of a session, session create, review compose/decision, push device add/remove and `POST /uploads`, through the same handler chain and gates as direct HTTP. Every such request needs an `Idempotency-Key` (400 without); the host stores (device, route, key, body hash) for 15 minutes, replays the first answer for a duplicate, answers 409 for the same key with another body, bounds the store per device and drops it on revoke. Bodies up to 1 MiB (JSON) or 4 MiB (uploads, staged in memory, no temp file) with body timeouts; `/relay/bind-proof`, tokens, device management and login-qr stay refused over the relay. Mux per-stream request-body default raised from 64 KiB to 4 MiB + 64 KiB (the bridge caps each route). Server only, relay off by default; no app or Worker change (docs/V6_RELAY_G2_DESIGN.md).

## v1.32.35 (2026-12-16)

- feat(policy): automatic model downgrade by plan quota is back, opt-in and safe (owner decision 2026-12-16). Off unless the admin sets `quotaDowngrade` (`POST /policy/quota-downgrade`, audited `aiagent.quotaDowngradeSwitch`; no web screen yet). When the Claude budget mode is `tight`/`stop`, or the 7-day used percent reaches the optional `quotaDowngradePct`, each minute a live Claude session that is resting (not working, no question, nothing in the outbox) and above the small tier gets `/model <claudeSmall>` once (audited `aiagent.quotaDowngrade`). It never types `/clear`, never raises a model, ignores a model no tier names, and leaves a model a person set by hand alone for 6 hours. See docs/QUOTA_RUNBOOK.md.

## v1.32.34 (2026-12-16)

- feat(relay): `POST /aiagent/api/relay/bind-proof` with `{"store":"apple"|"google","sid":"..."}` returns the host's ownership proof for the push Worker's `POST /v1/host/bind`, signed with the server's relay identity (the one `--relay-noise` loads; 503 with it off). Admin web token only (a user token or a paired phone's token gets 403, no token 401), 5 a minute per caller, body at most 256 bytes, never over the relay (not on the relay allowlist, and the bridge marks every request it forwards with `X-Aiagent-Via-Relay`, which the handler refuses). Nothing in the app calls it yet; no version bump (docs/BIND_PROOF_HOST.md).
- Free self-host is unchanged: the route answers 503 unless the server runs with `--relay-noise` (off by default), nothing else in this release touches the direct connection, a token or the web. An admin's paired phone may call the route (owner decision 2026-12-16); a user's phone and any request that came through the relay are refused. Nothing in the product calls it yet: the app and the push Worker side are not shipped.

## v1.32.33 (2026-12-15)

- feat(push): a review page that takes the place of earlier rounds (`--replaces`, or the same session/repo/branch) now says so in its notification: the text starts with "✏️ แก้ไขแล้ว:" followed by the title, so a re-filed page is not read as new work. A first page is unchanged. Server only; the app shows the text as sent.

## v1.32.32 (2026-12-15)

- fix(review): `aiagent review` (and `job-done`) filed from an Antigravity (agy) session had no session id, so the review page said "No session given" and "Send to the agent" could not return the verdict. Antigravity sets none of the session variables Claude Code and Codex set. The command now reads the name of the tmux session it runs in (`aiagent-ws-<slug>`, the one the web created) and uses `ws-<slug>` as the session id with runtime `agyCli` when no variable and no `--session` is given. Server and CLI only; the app is unchanged. Pages already filed without a session still need the reply copied by hand.

## v1.32.31 (2026-12-15)

- fix(delivery): a message sent from the phone no longer stays "1 queued" forever on an Antigravity (agy) session. The phone keyboard put a zero-width space in the text; the CLI wrote the turn without it, and `deliveryKey` kept it (it is not whitespace to `strings.Fields`), so the transcript turn never matched, the record stayed `delivered` ("queued in the CLI") and never became `started`. `deliveryKey` now drops zero-width characters (U+200B/C/D, U+2060, U+FEFF). Server only; the app is unchanged.

## v1.32.30 (2026-12-15)

- fix(review): a review note is limited to 4000 characters, not 4000 bytes. A Thai letter is three bytes, so a note of about 1300 Thai characters was refused with "หมายเหตุยาวเกินไป" and the answer could not be sent. The note box in a review page now shows an "n/4000" counter (an emoji counts as one) at the bottom right, a maxlength of 4000, and a visible hint and grip that the box can be enlarged (five languages). Web and server only; no app, pairing, login, paywall or wire change.
- test(relay): the V6 interop matrix (slice X1, partial): `scripts/relay-interop.sh` starts `wrangler dev --local` and `aiagent serve --relay-noise` once, then runs a Go device (`TestInteropLiveGoClient`) and the shipped web client under Node against that stack and prints a client x scenario matrix (pair, SAS confirm, IK reconnect, /me, /snapshot, /events, revoke); any red cell exits non-zero. CI job `relay-interop` runs the Go and Node rows. The Dart row runs only by hand (`AIAGENT_MOBILE_DIR`, Flutter) and shows SKIPPED, not green, when absent. Test payloads only; no product change (docs/V6_RELAY_X1_NOTES.md).
- test(relay): slice R3 cost harness `TestCostLive` (`internal/relayclient/cost_live_test.go`, skipped unless `AIAGENT_RELAY_COST_URL` and `AIAGENT_RELAY_COST_MINUTES` are set; `local` is a dry run on `wrangler dev --local`): three phases (snapshot polling every 4 s, one SSE stream with a 20 s keepalive, an idle connection) over the real Bridge, Noise IK and mux with a fixed fake service, counting WebSocket connections, messages, bytes and reconnects on both sockets and projecting a per-server cost from the dated Cloudflare price table. Test data only, no product change; the 1-hour run and the dashboard numbers are still pending (docs/V6_RELAY_R3_NOTES.md).
- test(relay): CI (job `relay-e2e`) now runs every real-Worker test with `AIAGENT_REQUIRE_WRANGLER=1` (`-run 'RealWorker|E2E'`: pairing, SSE, revoke, bridge and the Noise snapshot; they fail instead of skip without wrangler), and `TestCIRequiresWrangler` checks the pattern against the test files; the Worker's flood tests wait on conditions with bounds that hold under CPU load (no product change).

## v1.32.29 (2026-12-15)

- feat(relay): the pairing dialog can show a relay pairing link and take the owner's 6 digits (V6 slice "pairlink"; test path only, gates G1 to G3 unchanged: `--relay-noise` stays off by default, test data only, no production Worker, no phone app change). With `--relay-noise` and a valid relay origin, `POST /connect/pair` answers an admin page with `relayLink` and `relayQr` too (`<page origin>/#v=1&s=<serverId>&k=<keys>&t=<ticket>&r=<relay>`, built from the server's real keys, never any token; with the flag off the answer is unchanged). With the "Relay (test)" switch on, the dialog shows the link, a QR, a "test only" label and a step where the owner types the 6 digits the other device shows (`POST /connect/pair/confirm`, one try per code, the digits are never stored or logged and are cleared on close and sign-out). One canonical encoder in Go, known answers shared with the JavaScript parser (`internal/relaycrypto/testdata/pairlink.json`). Strings in en, th, ja, ru, zh (ja, ru, zh machine translation). The link has its own relay-only ticket (a leaked link cannot be redeemed over HTTP; the phone QR ticket is unchanged), `GET /me` names the server's relay id and the page refuses a link made for another server, sign-out cancels the code before the token goes, a parked pairing no longer blocks a new code, relay offers are per ticket, and the link parser is strict (one spelling, shared Go/JS vectors). AI-assisted review (agy neon, findings verified by failing tests), not an independent cryptographic audit; never run on a real Worker, a phone, Safari or Firefox (docs/V6_RELAY_PAIRLINK_NOTES.md).

## v1.32.28 (2026-12-14)

- feat(web): with the "Relay (test)" switch on and this browser paired, the page takes its live events (`GET /events`) over the V6 relay instead of EventSource (slice W3; test path only, gate G1: test data, still no mutation route, no production Worker, the HTTP stream is unchanged and used when the switch is off, nothing is paired, another tab holds the relay stream or another room is viewed). Incremental SSE parser with size caps, reconnect with exponential backoff and jitter, a longer wait after a relay close 1013, a fresh handshake after the session lifetime end, no reconnect once the server says the device is revoked (and a stop after three refused dials), window credit so a slow tab stalls only its own stream, one stream per tab (Web Lock), cancel on sign-out, hidden tab and switch off. The panel shows the stream state (streaming, reconnecting, stopped, revoked); strings in en, th, ja, ru, zh (ja, ru, zh machine translation). Also fixes signing in again with the same token after sign-out leaving the page without its `/me`. AI-assisted, not an independent cryptographic audit; never run on a real Worker, a phone, Safari or Firefox.
- feat(web): a "Relay (test)" switch in the Help menu (off by default, remembered per user in this browser) loads the browser end of the V6 relay (slice W2; JavaScript Noise on noble 2.4.0, ADR 0004) and lets a browser pair from a `pair#...` link (6-digit code confirmed by the owner), reconnect with the stored keys and read `/me` and `/snapshot` through the relay. Test path only (gate G1: test data, no mutation route, no production Worker, not wired to the app); browsers without X25519 in WebCrypto are refused. The page's CSP gains the one relay origin only when `serve` runs with `--relay-noise`. The V2 vector harness (`web/relay/vectors.test.mjs`, 68/68) runs in `go test ./web` and in CI. AI-assisted, not an independent cryptographic audit; strings in ja, ru, zh are machine translation.
- fix(web): review round of the Relay (test) client (AI-assisted, not an independent cryptographic audit): the pairing is stored per signed-in user and sign-out, a change of user and switching off close the client and drop its state; a link in the address bar is shown (server id, relay host) and never pairs without a click, and asks before replacing a pairing; the key store is one record written at once; revoked is shown only when the server says so; dial timeout, one connect for concurrent calls, strict link parser, the fragment is removed from the address bar even with the switch off. `--relay-url` is validated before it reaches the page CSP (wss only, ws for localhost, no wildcard or separators). More IKpsk2 test vectors (3 sets, 64 refusals with reasons, WebCrypto path) and a JS to Go Noise cross-check that runs in `go test`.
- fix(relay): review round of the web event stream (AI-assisted, not an independent cryptographic audit): a revoked device now receives `ERROR(0, E_REVOKED)` before its session is closed (the server revokes first, tells the device, waits at most 2 s, then closes) and the web client also treats WebSocket close 1008 as revoked; a single chunk with many events no longer wedges the stream until it gives up; revoked stays revoked until a new pairing; a replace pairing no longer loses its 6-digit screen to a reconnecting stream; connection window credit is returned on every way a stream can end; DATA before the response head is refused; a second BOM is kept like `EventSource` does (the parser is checked against Chrome's `EventSource` in the browser suite); the relay client is dropped when the login screen shows. Never run on a real Worker, a phone, Safari or Firefox.

## v1.32.27 (2026-12-14)

- fix(review): text on a light row, cell, code block or badge in a review page is readable again when the page's own text colour is light (white on white in a table with zebra rows). The frame's own table, code and quote backgrounds now set a dark text colour, and a small script in the frame (after load and after DOM changes, rate-limited) sets a near-black or near-white text colour on any element under 4.5:1 contrast against its background; elements that already read, images, canvas, svg and gradient backgrounds are left alone and layout does not change. The send-review skill now tells agents to set a text colour whenever they set a background. Web/frame only; no app, pairing, login, paywall or wire change.

## v1.32.26 (2026-12-14)

- fix(web): the toast after a send ("ส่ง agent แล้ว: ...", and the CI, quota and error toasts) now sits just under the top bar instead of over it, so the tabs and header buttons can be pressed right after sending; success and info toasts let clicks fall through. Web only; no app, pairing, login, paywall or wire change.

## v1.32.25 (2026-12-14)

- test: the world tests no longer race (Mount's background loops stop when a test ends; the channelPeer test hook is atomic) and TestWirePairingJoinsWorldAndRelayOnlyWithTheFlag no longer fails TempDir cleanup. No product behaviour change.

- test(relay): tenant isolation and abuse tests in the Durable Object (V6 slice R2): two serverIds never cross (frames, close, allow list, deny, pair window, server key, connId, limiter), replayed IK_M1 and handshake-garbage floods, PAIR_M1 floods with the pair window open and closed, slow reader, oversize and malformed frames, connId wrap with two tenants. Tests and docs only; no Worker, Go, app or wire change; AI-assisted work, not an independent cryptographic audit (docs/V6_RELAY_R2_NOTES.md).
- feat(relay): pairing over the V6 relay (slice A3), still off by default behind `--relay-noise` and not for real data (gate G1; server Go only; no app, web UI, login, paywall or Worker change; no mutation route over the relay). A device that is not on any allow list pairs with Noise IKpsk2 using the one-time pairing ticket as the pre-shared key; the ticket is taken by the same single atomic step as the HTTP redeem, so it pairs once, over HTTP or over the relay, never both. The owner types the 6 digits the phone shows into `POST /aiagent/api/connect/pair/confirm` (admin only, answers 404 unless `--relay-noise` is on); only then is the device token minted, by the code the HTTP redeem uses, bound to the device's Noise key, and sent inside the Noise session. The relay's pair window opens with the ticket and closes when it is taken. The handshake caps of plan 4.2 (5 messages per connection, one pairing in flight, 8 unfinished handshakes) are in. AI-assisted work, not an independent cryptographic audit (docs/V6_RELAY_A3_NOTES.md).
- fix(relay): review of A3 (AI-assisted, not an independent cryptographic audit; relay still off by default, test payloads only): the unfinished-pairing counter can no longer be released twice when a close races the first message; `POST /connect/pair/confirm` is never forwarded into a room by `X-Aiagent-As`, and every confirm is audited (no digits); a pairing whose world token is revoked while it is being stored is not delivered; an HTTP redeem or a cancel closes the relay's pair window; the pair window is written by one goroutine and never blocks an HTTP call; the window request keeps a 60 s margin under the Worker's limit (Worker not changed).

## v1.32.24 (2026-12-13)

- fix(review): the Pass / Needs changes bar and the placeholders in a review page's frame now follow the page language (en, th, ja, ru, zh); the frame takes the labels from its parent window only and stays Thai if none arrive. Web only; no app, pairing, login, paywall or wire change.
- test: TestListFoldsSubAgentsInBrowser is pinned to its fixtures instead of the wall clock (it failed from 2026-12-13).

## v1.32.23 (2026-12-13)

- fix(submit): a web send no longer ends with "the text in the agent's input box was incomplete or did not match" (AIAGENT_NOT_SUBMITTED, cleared) when a paste the CLI took late (given up on, more than 2 minutes before) lands together with the edited resend. The box is now emptied and the message typed once, as for a message that arrived twice. Server side only; no app, pairing, login, paywall or wire change.

## v1.32.22 (2026-12-13)

- fix(relay): the SSE bridge no longer cancels a slow reader's event stream earlier than the documented bound (relay client only; no app, pairing, login, paywall or wire change). A chunk taken from the queue counted in full until its last byte reached the mux, so a chunk half inside the 64 KiB stream window shrank the 64 KiB queue by that half; the cancel point moved between about 91 and 128 KiB with scheduling. Now bytes leave the bound slice by slice (4 KiB) as the mux accepts them; the A6 cancel rule is unchanged but its bound is now exact. `TestSlowSSEReaderStallsOnlyItsStream` failed in about 9 to 14 of 100 runs and no longer sleeps for correctness.

## v1.32.21 (2026-12-13)

- fix(submit): a web send to a long, busy Claude Code session no longer ends with "the text in the agent's input box was incomplete" (AIAGENT_NOT_SUBMITTED, cleared) when the box held the message twice (server Go and web strings only; no app, pairing, login, paywall or version change; the owner must deploy the service). The paste of a busy session can land after the 5 s wait; the retry then typed the message again. Now the wait is stretched up to 20 s while the screen is still changing; a pane whose paste was given up on is waited for (up to 25 s) before the same pane is typed into again; a box that holds the message two or more times is emptied (read back), checked quiet and the message typed once, never sent twice and no longer refused; and the give-up message (th/en/ja/ru/zh) says the text may still arrive and to look in the session before sending again (agcmd exit code 6). Every submit leaves one journal line with lengths, a short hash, pane size and box rows (never the text). Managed sessions opened with no terminal are created 200x50, not 80x24. The "[Image #N]" chip refusal is unchanged. The root cause is the late paste plus retry as read from the log and the fake tmux; it is not yet proven on the real session.
- chore(release): `packaging/release.sh` refuses to publish from a checkout that carries a `PRIVATE_BUILD` marker file, so a tree with unpublished code can never be tagged and released to the public repository

## v1.32.20 (2026-12-13)

- fix(models): every Claude Code session aiagent starts now gets `CLAUDE_CODE_SUBAGENT_MODEL` (the small tier, not forced), not only room sessions on Linux; an admin session on the Mac whose main model was Opus used to pass Opus on to the sub-agents it spawned without naming a model (server Go, web and launcher script only; no app, pairing, login, paywall or version change; the owner must deploy the service and hand-install `packaging/agent-loop.sh` on Linux hosts). Covered: sessions opened from the web or by delegation, the background resume, the root keep-alive helper, and the headless worker. Each gets the variable as its own `tmux -e NAME=value` argument (never a shell string), validated like any model id.
- feat(models): a sub-agent cap in the tiers box of the admin policy (Off, Sonnet, Haiku or a custom id; default off for every install, audited as `aiagent.modelTiers`, admin only; th/en/ja/ru/zh). On, every session aiagent starts gets `CLAUDE_CODE_SUBAGENT_MODEL=<cap>` and `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1`, so every sub-agent runs exactly the cap model: a call that asks for haiku also gets the cap, so it is a ceiling and a floor. It applies when a session starts or restarts. Rooms read the cap from `/run/aiagent-room/subagent-cap`, which `packaging/agent-loop.sh` validates and never runs.
- spike(relay): V6 relay slices V2 and W1, the web side decision spike (no app, web UI, pairing, login, paywall or version change; nothing served or compiled into the binary). `web/relay-spike/` holds a Node harness that replays `internal/relaycrypto/testdata/vectors.json` and names every differing vector, and two candidates: W-A (the Go relay code compiled to WASM) and W-B (noble X25519/ChaCha20-Poly1305/SHA-256 with a small JS Noise IK/IKpsk2 state machine). Both pass 68/68 vectors in Node and headless Chrome and a live IK + `GET /me` through `wrangler dev --local` to the Go server; W-B is 20.8 KB gzip against 1.27 MB, runs without `'wasm-unsafe-eval'` and can keep the device key as a non-extractable WebCrypto key. The owner chose W-B with conditions (docs/adr/0004-relay-web-client-wb.md): noble pinned to 2.4.0, the vectors in CI, more pairing vectors, the JS Noise state machine in the review pack before G1; browsers without X25519 in WebCrypto are refused (docs/V6_RELAY_W1_SPIKE.md). AI-assisted, not an independent cryptographic audit.
- feat(relay): `GET /events` over the V6 relay as a live event stream (slice A6), still off by default behind `--relay-noise` and not for real data (gate G1; server Go only; no app, pairing, login, paywall or version change; the owner must deploy the service). Events reach the device as the service writes them, the same bytes plain HTTP `/events` gives the same token; a device that does not read stalls only its own stream and, past 64 KiB held for it, that stream is canceled; CANCEL, revoke and a closed session end the service's subscription at once. An open stream holds one of the 8 stream slots of a session for its whole life, leaving 7 for requests. The mux sends a PING every 30 s while a stream is open. AI-assisted work, not an independent cryptographic audit (docs/V6_RELAY_A6_A7_NOTES.md).
- feat(relay): a relay Noise session ends after 24 h, 2^20 frames per direction or 512 MiB, whichever first (slice A7, plan 4.5), with a fatal `E_LIMIT`; the device reconnects with a fresh handshake. The limits cannot be raised by configuration or from the network; the crypto session has its own backstop. A test pins the plan's error-code table to the code.

## v1.32.19 (2026-12-13)

- fix(relay): review round 7 of the V6 relay, which is still off by default and not wired for real data (server Go only; no app, pairing, login, paywall or version change; the owner must deploy the service). A canceled relay stream's handler still counts against the 8-open-stream limit until it returns (a client that cancels and re-opens faster than the handlers return gets E_LIMIT and retries); a relayed connection with no Noise handshake after 10 s, or no traffic for 5 min once established, is closed; and a device removed by `aiagent rotate-token`, `enable` or `disable` from the CLI now ends its relay session in the running service (checked every 2 s). AI-assisted review, not an independent cryptographic audit. Session lifetime limits and the Worker key binding stay open (docs/V6_RELAY_PHASE1_BACKLOG.md).
- test: the key-shaped constants in the API key tests are plainly fake values, so a secret scanner has nothing to flag
- fix(web): the API key card shows a saved, removed or switched key at once, without a page reload

## v1.32.18 (2026-12-12)

- feat(jobs): many API keys, each with its provider (Claude, ChatGPT, Gemini, DeepSeek, Other), for research and review jobs (server Go and web only; no app, pairing, login, paywall or version change; the owner must deploy the service). Keys are listed with a label, last four characters and date, one is active per provider (switchable), and a provider with no key uses its CLI's login subscription as before. API: `GET /api-jobs`, `POST /api-jobs/keys`, `DELETE /api-jobs/keys/:id`, `PUT /api-jobs/keys/:id/active`; `PUT`/`DELETE /api-jobs/key` stay as aliases for the active Anthropic key. The v1.32.17 key file is migrated to the first Anthropic entry. The ledger counts cost per provider and per key and the daily cap applies per provider. Only Claude (`claude -p`, read-only) has a runner; the other providers' keys are stored and a job for them answers 501 (the CLIs have no documented budget-capped read-only headless mode; see docs/API_KEY_JOBS.md). `aiagent research --provider ... --key-id ...`.

## v1.32.17 (2026-12-12)

- feat(jobs): research and review jobs billed to an Anthropic API key (server Go and web only; no app, pairing, login, paywall or version change; the owner must deploy the service). The admin sets the key in Accounts (root admin token only; stored 0600 in the state dir, never shown again, only the last four characters) with a per-job budget, a daily cap, a concurrency limit and a default model; `aiagent research --dir DIR --prompt-file FILE` and `POST /api-jobs` run a read-only `claude -p` (Read, Grep, Glob, WebFetch, WebSearch) in a workspace folder, the key reaching Claude Code only through apiKeyHelper. With no key the same jobs use the login subscription. Rooms on a `--os-users` host cannot run them (docs/API_KEY_JOBS.md). Not tried against a real `claude`.

## v1.32.16 (2026-12-12)

- feat(web): the "agent started it" check sits on the first line of the message, beside "You · time", instead of a line of its own below the text

## v1.32.15 (2026-12-12)

- fix(sent): the delivery watchdog keeps looking after it settles a message (server side Go; no app, pairing, iOS or version change; the owner must deploy the service). A message typed into a session that is mid-turn is no longer typed a second time: Claude Code draws an empty input box with "esc to interrupt" during a turn, which the watchdog read as an idle prompt (retry once), so a busy agent could get the text twice; now it settles as unknown and is never retyped. An `unknown` entry (and a `sending` one) is matched against the conversation again: the turns read widen from the last 40 to 400 and 4000 until they reach back to the message, so a busy agent's later turns no longer push it out of view; an unknown entry whose text the CLI queued becomes delivered, one whose turn appears becomes started. A young unknown entry (under 10 minutes) is read on every tick, an older one once a minute, none past 24 hours (`sentKeep`). Send again and Clear stay. Not tried against a real busy session.

## v1.32.14 (2026-12-11)

- feat(web): a started message shows one check mark ("✓ agent started it") instead of two; the app keeps its text until the next app build

## v1.32.13 (2026-12-11)

- test(relay): live smoke test of the V6 Noise path against a deployed preview Worker (`internal/relayclient/live_test.go`, `TestLive`, skipped unless `AIAGENT_RELAY_LIVE_URL` is set, never in CI; test payloads and ephemeral keys only, about 11 connections per run) and `docs/V6_RELAY_LIVE_TEST.md` (expectation vs observed, latency, cost counters, not tested). First run against `aiagent-relay-v0` (main d69fbc3): all checks held, no product change.
- fix(relay): the web no longer refuses a send with "Claude Code is asking whether to trust <folder>" when no trust question is on screen (Mac admin session, 2026-12-11: the agent had talked about the dialog, so its own text above the prompt held "Accessing workspace:", "Yes, I trust this folder" and the footer, and the check looked for the phrase anywhere on the screen). The question is now recognised by its structure at the bottom of the screen (`onTrustDialog`: key-hint footer in the last lines, "Accessing workspace:" block, the two rows "No, exit" and "Yes, I trust this folder" each alone on a line); the agent-view placeholder is anchored the same way (`onAgentView`), and `onDialog` counts a footer only on a short row of key hints (an agent sentence mentioning "Esc to cancel" no longer makes a menu). Fixture `testdata/menus/trust-quoted-idle.ansi`.
- fix(relay): a home folder (the service's or a configured home) is covered only by a trusted root that IS that folder, never by a root above it: Claude Code keeps a Yes there for one session, so aiagent does not write it into ~/.claude.json nor answer it on the pane unless the owner added the home folder itself with `aiagent trust-roots add` (then the Yes is logged as a home folder). The refusal says so, and when the folder cannot be read from the question it says that instead of claiming a root covers it; each reason aiagent does not answer is now logged.
- feat(web): Claude Code's folder-trust question is drawn in the "agent asks" card as two buttons ("Yes, I trust this folder" / "No, exit") with a warning naming the folder, and for a home folder "This is your home folder: Yes lasts for this session only". The buttons use the existing `/sessions/:id/answer` endpoint (the service moves the cursor to the row and checks the screen before Enter, so a bare Enter on "No, exit" is never sent); the prompt gets `trust: {folder, home}`. Text in the 5 languages.
- feat(relay): slice A5 of the V6 relay, the HTTP bridge and the `--relay-noise` flag (server side Go; no app, pairing, iOS, Worker or version change; **default OFF**, also `AIAGENT_RELAY_NOISE=1`; test payloads only, gate G1 is not passed, nothing is wired for real customer data). With the flag off nothing changes (no Noise identity, no store file, no hook, no connection). With it on, `NoiseHandler` serves the mux through `relayclient.Bridge`: only `GET /me`, `/snapshot`, `/events` (`/events` is 501 until A6), any other route is 404 `AIAGENT_RELAY_ROUTE`; the token must be the session device's own (403 `AIAGENT_RELAY_DEVICE_MISMATCH`, which also refuses the root admin token); only the token and Accept headers go in and a GET with a body is refused; revoking a world device ends its live relay sessions, even with a request in flight; logs carry no token or payload. Tests include parity with plain HTTP, negative cases and an end-to-end run over the local Worker. See `docs/V6_RELAY_A5_NOTES.md`.
- fix(sent): a message can no longer stay "Sending" for ever, and the queue card no longer reads "null" (server side Go and web; no app, pairing, iOS or version change; the owner must deploy the service). Cause found: Claude Code writes its own blocks (`[Image: source: ...]`, `[Image: original ...]`, `[Image #1]`) into the user turn of a message that carries pictures, so the turn never equalled the text that was sent and `started` was never seen; Claude Code and Antigravity records had no timeout (only Codex did), so the entry stayed `sending`. `deliveryKey` now ignores those blocks. A typed message with no sign of arrival after 90 s (`AIAGENT_SENT_SENDING_TIMEOUT` seconds, or `Service.SentSendingTimeout`) is settled once: an identical entry of the same session that started within 2 minutes makes it `started` on the very next tick, without waiting for the 90 s (the same message recorded twice, never typed again); a pane that is not at a prompt or cannot be read makes it `unknown`; text still in the input box makes it `failed`; at a prompt with an empty box and sent under 10 minutes ago it is typed once more (`retries`), otherwise `failed` ("could not confirm"). A restart runs the same checks on the first tick. A message queued for a busy agent says why it waits. Send again keeps the failed entry and links the new one (`resendOf` in the request, `resentAs` on the entry). Web: the collapsed queue card handed a `null` to `replaceChildren` (written into the page as the text "null"); it now shows a preview (first 80 characters without the attachment lines, or the picture count). New texts in all five languages.
- fix(relay): V6 relay review round 6 (server side Go, `internal/world` hook and relay Worker source; no app, pairing, iOS or version change; the owner must redeploy the relay Worker). `DeviceStore.Revoke` and `MarkRelayRemoved` remember a failed write (dirty flag), so the retry rewrites the file instead of reporting "unknown" and a restart no longer re-admits a revoked device (G-01, G-05); the device stays denied in memory meanwhile. `world.Store.OnDevicesRevoked` is now also called for `RevokeUser`, `ReissueUser`, `Enable` (admin token rotation) and `Disable`, with the ids of the device tokens that went (G-02). The two allowlist rechecks (`AcceptReconnect`, `NoiseHandler.handshake`) and `delete(h.conns, k)` in `RevokeDevice` now have deterministic tests (G-07). Worker: a pair window ends when the Durable Object itself closes the server socket (frame too big, over budget, peer too slow); any case variant of the `device` query key is refused, and the legacy path takes the exact lowercase key only; tests for the 512 byte offer cap and the generation check in `webSocketClose`. See `docs/review-results/R6_FINDINGS.md`.
- feat(relay): slice A4 of the V6 relay, persisted device allowlist and revoke (server side Go and relay Worker source; no app, pairing contract, iOS, version or `cmd/aiagent` change; nothing is wired in yet, that is slice A5; the owner must redeploy the relay Worker for the new `deny` op). New `relaycrypto.DeviceStore` (`relay-devices.json` in the state dir: versioned JSON, 0600, atomic replace, refuses a file it cannot read and never rewrites it) maps deviceHash to the device's public key, world device id, name, the SHA-256 of the device token it was paired with (never the token), createdAt, lastSeen, revokedAt and a relay-pending flag. `relaycrypto.Server` loads its allowlist from it (`Options.Store`, `AllowBoundDevice`, `RevokeDevice`); a paired device reconnects after a restart, a revoked one does not. `world.Store.OnDevicesRevoked` (a hook called after the existing `RevokeDevice` writes) lets `relayclient.DeviceRevoker` revoke the bound relay devices, `NoiseHandler.RevokeDevice` ends every live (id, gen) session of the device and closes it at the relay (`Client.CloseConn`), and the client sends the new control op `deny` with retry and backoff until the relay answers `denied` (the pending removal is persisted, so a restart still tells the relay); the server refuses the next IK of a revoked device even when the relay's allow list is stale. `relayclient.CheckTokenBinding` refuses (403 `AIAGENT_RELAY_DEVICE_MISMATCH`) a token that is not the session device's own, including the root admin token. Tests: `TestRevokeOverRealWorker` (skips unless `wrangler dev --local` is available; `AIAGENT_REQUIRE_WRANGLER=1` makes that a failure), restart tests, `relay/test/a4.test.ts`.
- feat(relay): slice R1 of the V6 relay (relay Worker source and server side Go; no app, pairing, iOS or version change; the owner must redeploy the relay Worker). The `deviceHash` no longer rides in the URL: a device offers the WebSocket subprotocols `aiagent.relay.v1` and `aiagent.device.<hash>`, the Worker answers with the marker only, and `?device=` is 404 unless the Worker var `LEGACY_DEVICE_QUERY="1"` (echo/preview tests; absent from `wrangler.toml`). A pair window now ends when the server's socket closes or is replaced, as well as by `until` 0 or expiry; the allow-list lookup compares every entry (no early exit). Decision and tradeoffs in `docs/adr/0003-relay-devicehash-transport.md`; new vitest `relay/test/r1.test.ts` (no URL, header or payload reaches `console.*`; pair window; refusal before any frame); Go `relayclient.DialDevice`.
- fix(relay): V6 relay review round 5 (server side Go and relay Worker source; no app, pairing or version change; the owner must redeploy the relay Worker for the strict control messages). `NoiseHandler` remembers recently closed `(id, gen)` pairs (bounded, 1024, FIFO) and refuses a `ServeGen` for one, so a handshake that runs after `ClosedGen` no longer leaks a live session (R5-1); the Go client and the Worker drop a control message with a repeated or case-variant `op`/`conn`/`gen` (and `devices`/`until` in the Worker) instead of reading it differently (R5-2); a test kills the mutant where the worker never calls `ServeGen` (R5-3); R5-4 documented. See `docs/review-results/R5_FINDINGS.md` and `docs/V6_RELAY_T1_NOTES.md`.
- fix(relay): V6 relay review round 4 (server side Go only; no app, Worker, pairing or version change). `NoiseHandler` keeps its per-connection state per (connection id, generation) and implements the optional `relayclient.GenerationHandler` (`ServeGen`/`ClosedGen`), so a `Closed` of an old connection that outlives the 5 s teardown timeout can no longer end the replacement's Noise session (R4-1); handlers without it keep the id-only `Serve`/`Closed` and the old guarantee. A present but invalid `gen` (`null`, `0`, negative, fractional, string, over uint32) makes the whole control message ignored instead of reading as absent (R4-2). `HungCallbacks()` counts each abandoned callback, not each batch (R4-3). `TestReceiveMemoryBoundDerivedFromLimits` no longer double-unlocks when an assertion fails (R4-4). See `docs/review-results/R4_FINDINGS.md`.
- fix(relay): V6 relay review round 3 (server side Go, relay Worker source and CI; no app, pairing or version change; the owner must redeploy the relay Worker for the wire change to take effect). `open`/`closed` carry a per-connection `gen` (uint32, 0 reserved) that `close` echoes, so a stale close never closes a replacement that reused the connection id (R3-1); `NoiseHandler` refuses connections without a generation, the echo path is unchanged. `Closed` callbacks are bounded by `Client.TeardownTimeout` (5 s) and cancellable, a hung one cannot block reconnect (R3-2). The handshake counter skips 0 on wrap (R3-3). CI actions are pinned to commit SHAs and checkout keeps no token (R3-4). New tests kill the mutants that survived round 3 (R3-5). See `docs/review-results/R3_FINDINGS.md`.
- fix(relay): V6 relay review round 2 (server side Go and CI only; no app, Worker, pairing or version change). `NoiseHandler` uses a counter for handshake generations (zero-size pointers could compare equal); `relayclient` finishes the teardown of a connection id before a reused id is installed; CI job `relay-e2e` sets `AIAGENT_REQUIRE_WRANGLER=1`. `relaymux`: every enqueue path obeys `MaxQueue`, a client keeps a complete response when the server cancels the upload, finished streams do not re-arm the idle timer, HEADERS respect `MaxFrameBody`, skipped stream ids are rejected (bounded). Docs: 6-byte header, real receive-memory bound. See `docs/review-results/R2_FINDINGS.md`.
- feat(relay): slice A2 of the V6 relay, the mux layer `internal/relaymux` (server side Go only; not wired into `relayclient` or `cmd/aiagent`, no pairing, no app, Worker, login or paywall change). Frames HEADERS (the first one opens a stream), DATA, WINDOW_UPDATE, CANCEL, ERROR, PING, PONG in the layout of the plan; client-chosen odd stream ids that are never reused; per-stream (64 KiB) and per-connection (256 KiB) flow control with exact accounting; at most 8 streams, 8 KiB headers, 64 KiB request body, 65000-byte frames (limits can only be lowered); a slow reader stalls only its own stream; CANCEL, timeouts, and the plan's error codes E_PROTO..E_INTERNAL, with every protocol violation closing the session. DATA is sealed with the outer header `01 10` as AEAD associated data through `relaycrypto.Session`. Tested with an in-memory harness and a real Noise session, the V1 vectors, a goroutine-leak guard and `FuzzDecodeFrame` (60 s, no crash). See `docs/V6_RELAY_A2_NOTES.md`.
- test(relay): slice V1 of the V6 relay, vectors v2 for the web (Node) and Dart harnesses (no behaviour change for any shipped path; nothing is wired into `cmd/aiagent`). `internal/relaycrypto/testdata/vectors.json` gains `version: 2` and a `v2` section: the DATA header `ver||type` as AEAD associated data, mux frame layouts, negative vectors (tampered tag, wrong AD, wrong frame type, truncated, oversize, replayed and reordered counter, flipped handshake bytes, wrong psk) and two transcripts (`GET /snapshot`, a three-event SSE stream). `Session.SealAD`/`OpenAD` bind the AD (`Seal`/`Open` are the empty-AD case). `TestGenerateVectors -update` rewrites the file byte for byte, `TestVectors` checks it. All keys are labelled TEST ONLY. See `docs/V6_VECTORS.md`.
- feat(relay): slice T1 of the V6 relay, server and Worker side only (no app, pairing, login or paywall change; nothing is wired into `cmd/aiagent`). New `relayclient.NoiseHandler` ends a Noise IK handshake (keys provisioned, one allowlisted device) and serves one framed `GET /snapshot` that checks `X-Aiagent-Token` and returns a fixed test document. `relaycrypto.Server.AllowDevice` provisions an allowlist entry without pairing; `relayclient.ConnCloser` lets a handler drop per-connection state. Tested against the real Worker (`wrangler dev --local`) with negative tests; see `docs/V6_RELAY_T1_NOTES.md`.

## v1.32.12 (2026-12-10)

- feat(remote): a room may have up to 10 remote workspaces, and one host may have several paths (`demo-host:/home/demo_app`, `demo-host:/home/demo_app_api`, another host). Each entry is `{host, path, label?}` (same strict validators as before; no repeated host+path; order kept; a label is at most 40 characters of `A-Za-z0-9 ._-`). The rules file reads the v1.32.8 single `{host, path}` of a room as a list of one and writes the list on its next save; a stored entry that fails the validators, a repeat or an 11th is dropped on read. API (admin and admin-duty only, audited with counts and no host or path): `GET /rooms/:room/remote-workspaces` (and the old singular path) answers `remoteWorkspaces` plus, for old clients, the first entry as `remoteWorkspace` and `host`/`path`; `PUT .../remote-workspaces {entries:[...]}` replaces the list (empty = none), `POST` adds one, `DELETE .../remote-workspaces/:index` or `DELETE .../remote-workspaces?host=&path=` removes one, `DELETE` clears all; the old `PUT .../remote-workspace {host, path}` replaces the list with that one entry.
- feat(sessions): a new remote session names one entry (`remote: {host, path, index?}`); the server accepts it only if host and path equal a stored entry exactly (no prefix, no normalising, `index` if sent must be that entry's), else 400; `worktree: true` is still 400. The session records the entry it opened with (`remoteWorkspace`, with its label) and its instructions name it as the primary target and list the room's other entries as "also allowed (ask the user before moving)". Snapshot: `remoteWorkspaces` (the viewed room's list) next to `remoteWorkspace` (its first entry), `roomRemotes` is room -> list (admin).
- feat(web): the rules editor has a list editor for remote workspaces (rows host, path, label with remove buttons, Add remote disabled at 10, a count, inline errors per row, one Save remotes); the new-session dialog lists every entry first, the first selected; the session chip shows `host:path (label)`. All five languages. The mobile app is unchanged (see `docs/adr/0001-admin-duty-accounts.md`, addendum v1.32.12).
- feat(packaging): a release also ships `aiagent_<ver>_linux_amd64.deb`, `..._arm64.deb`, `..._amd64.rpm` and `..._arm64.rpm` (Ubuntu, Debian, CentOS, RHEL, Rocky, Alma, Fedora), built by `packaging/build-packages.sh` with nfpm pinned in `packaging/nfpm/go.mod` and `go.sum`. They install `/usr/bin/aiagent` and `agcmd`, the systemd unit templates and helpers, completions and docs; they start nothing, create no user and write nothing under `/etc`. They are listed in their own signed `SHA256SUMS.packages` (+ `.sig`); `SHA256SUMS` still lists only the archives, so an aiagent that is already installed keeps updating itself. `aiagent verify-release DIR` also checks the package list when it is there. `release.sh` gets `--no-packages` and `--build-only [--out DIR]`; `packaging/test-release-build.sh` and `packaging/test-packages.sh` test them. Windows runs the Linux build in WSL2 (docs/INSTALL.md); there is no Windows binary.


## v1.32.11 (2026-12-10)

- fix(send): a slash command typed in the web or the app (`/done`) is verified against the CLI's command menu. Claude Code draws the menu in the rows above the input box, and one Enter runs the menu's selected row, so `/do` would have run `/done`; that is refused (box cleared, nothing sent) with its own message, as is a box that is not exactly the command (`/done/done`) after the menu has had time to redraw. The reads of the pane are kept as fixtures in `internal/world/testdata/slash`. The refusal messages are translated in the web (en, ja, ru, zh); the old "ไม่ครบหรือไม่ตรงกับที่ส่ง" message had no translation either.

## v1.32.10 (2026-12-10)

- feat(web): in the review window, pressing an item in the right-hand list scrolls the framed page to that item's section (centered, heading in view, smooth unless `prefers-reduced-motion`) and marks it for 1.2 s with an outline and a "here" note. The cards are real buttons (Enter and Space work, visible focus). The other way, a pass / needs-changes pressed in the page marks its card as the current item and scrolls it into view. Where the layout stacks (narrow screens) the frame is brought into view first. The frame understands one new message, `aiagentReviewJump` (a whole number, from its parent only), and its reports carry an optional `focus`; the frame stays sandboxed and the CSP is unchanged.

## v1.32.9 (2026-12-10)

- feat(sessions): a CLI that fails on its terminal only (Antigravity's "Individual quota reached ... Resets in 64h30m50s", Codex's "You've hit your usage limit", a login or network error) is no longer silent. After a message started and the session went idle with no answer, the service reads the pane tail once or a few times (on the existing sent tick, never while the agent works, at most four captures per message), names the failure (`quota`, `login`, `rate`, `network`, `model`, `error`; `internal/world/clierror.go`) and shows it: the message becomes `failed` with `cliError`, the conversation gets an entry `type: "cli_error"` (role `assistant`, so an older client shows it as an agent line), and the session carries `lastError {kind,cli,message,resetsAt,errorId}` until the agent answers again or the reset passes. The web shows a red chip on the list row and header and a banner in the conversation, composed from kind and reset time in all five languages. Only the CLI's own sentence is kept, with secrets and link queries cut. All fields are additive; see `docs/CLI_ERRORS.md`.
- feat(web): the quota popover explains "Unknown" in a tooltip: there is no quota reading for that account yet.

## v1.32.8 (2026-12-10)

- feat(web,server): a room's remote workspace. An admin sets one optional `{host, path}` per room (an ssh `Host` alias and an absolute folder on that machine) for a room whose agents work on another machine, reached with `ssh <host>` using the user's own key as before. `GET|PUT|DELETE /rooms/:room/remote-workspace` (admin and admin-duty accounts only; audited as `aiagent.remoteWorkspaceSet|Delete`); the web puts the field pair "Remote workspace (host · path)" in the room's rules editor. "Open new session" lists it first and selected as `host:path (remote, over ssh)`, hides the worktree option for it and sends `workspaceType: "remote"` with the target; the server compares it with the stored value (a different or missing one is 400, `worktree: true` is 400), starts the agent in the room's own default work folder and adds a fixed note (`Work on <host> over ssh: use ssh <host> and stay inside <path>. ...`) to the instructions of Claude (`--append-system-prompt`), Codex (`developer_instructions`) and Antigravity (head of the first prompt). The server never connects to the host, reads no key or ssh config, and builds no shell string. Sessions and the snapshot carry `remoteWorkspace {host, path}` (`roomRemotes` for an admin); the web shows a `host:path` chip on rows and in the session header. See docs/SECURITY.md.

## v1.32.7 (2026-12-10)

- fix(rooms): before every Antigravity start (`packaging/agent-box.sh`, as the room user) `~/.gemini/antigravity-cli/settings.json` gets `"colorScheme": "dark"` when that key is absent, so the first-run colour step is answered ahead; the user's other keys (`permissions`, `trustedWorkspaces`) and any own colour choice are kept, the file is 0600 and written atomically, and a file that is not valid JSON is left alone. aiagent never writes a data-collection choice (Google keeps it with the account, and the default is opt-out). The data-collection page itself still needs one answer per new Google account (see docs/CONTEXT_STANDARD.md section 9).
- packaging (hand-install on existing hosts): copy `packaging/agent-box.sh` to the host's copy; the next Antigravity start in each room seeds the file (no restart of the service needed).

## v1.32.6 (2026-12-10)

- fix(push): a review's push names the agent that filed the page (its session's display name) and carries the page's title as the text, as every other kind does; before, the title was the name, so the lock screen showed the title where the agent's name belongs. The tiers, levels and coalescing are unchanged.
- fix(push): a phone registered as quiet (the app's switch, now "Hide message content in notifications") is sent no text, but still the agent's name (names are not secret, what was said is). Before, it was sent neither. The registration flag `quiet` is unchanged, so a phone that had "hide names" on keeps its content hidden. Needs the app's relay worker (`relay/` of aiagentMobile) redeployed so it also keeps the name for a quiet handle, and a new app build for the new label.

## v1.32.5 (2026-12-10)

- feat(web,app): each sub-agent shows the model it really ran on (the model of its latest assistant line; nothing before its first reply, `<synthetic>` ignored) as a small chip coloured by tier (small green, mid blue, top amber), and the panel header tallies them ("small 3 · mid 1 · top 0"), so the owner can check the quota / right-model skills steer sub-agents to the small model. The server adds `modelTier` (small | mid | top | "" from the admin's tiers; a Claude model counts by family, so dated and `[1m]` ids work) to each `subAgents[]` entry and `tiers` {small, mid, top} to `subAgentTally` (over the listed sub-agents, at most 12). The app falls back to a prefix guess when a server sends no `modelTier`.

## v1.32.4 (2026-12-10)

- fix(web): the quota is back in the header as one chip per CLI (owner, 2026-12-10). The redesign kept a single "Quota NN%" badge that showed only the highest figure of all plans; now Claude, Codex and Gemini each get a small chip with the 18px quota icon and the higher of their 5-hour and 7-day share used. Colours follow the token-budget thresholds of `quotafeed.go`: normal, careful from 70% of 5h or 75% of 7d, tight from 85% / 88% (95% and over also reads as tight). The tooltip of a chip and the popover behind a click give the 5-hour and 7-day figures with their reset times. Same data as before: `GET /snapshot` quotas, polled with the snapshot. Under 700px the chips collapse into one icon-and-percent chip (and the token chip hides) so the header never overflows at 390px; under 1600px the chips carry two letters (Cl, Cx, Gm) and the machine name goes. The token chip no longer prints "null" before its first reading.
- note: the phone app (aiagentMobile) has never had a quota readout; nothing was dropped there, and this release changes the web only.

## v1.32.3 (2026-12-10)

- fix(web,app): review pages are easier to read. The base style (still before the agent's CSS; only the Mali `font-family` is `!important`) sets 17px text at line-height 1.7, a 72ch centered column with 16px padding, a clear h1/h2/h3 hierarchy, readable links, quote bars, code chips, scrolling `pre`, and tables that scroll sideways (never widen the page) with tinted header and zebra rows.
- fix(web,app): the pass / needs-changes buttons are soft green / orange until chosen and solid dark green / orange-brown (AA contrast) with a check / pencil mark once chosen (`aria-pressed` unchanged). Pressing the chosen button again cancels the choice: the section is unjudged again (verdict `""`, the value host and app already read as "not judged"; its note is not reported). No change needed in the app.

## v1.32.2 (2026-12-10)

- fix(web,app): review pages use the Mali font like the rest of the product. A base style (Mali 400/600/700, Thai and Latin, embedded as `data:` fonts because the frame's CSP allows no other font source; `font-family` default on `html`, form controls inherit it) is put at the head of every served review page, before the agent's own CSS, so a page that sets its own font still wins and code stays monospace. The stored file is not changed; the CSP and sandbox are not changed. Mali is forced (`!important`) on every text element except `pre/code/kbd/samp`, so an agent's own serif default no longer shows; form controls use `font:inherit`; `font-synthesis` for weight is off (embedded 400/600/700 only). The pass / needs-changes buttons are restyled as the product's pills (Mali 600, green / amber when chosen, focus ring, 40px touch target on mobile); ids, `aria-pressed`, `data-verdict` and the outline contract are unchanged. The `send-review` skill says not to embed fonts.

## v1.32.1 (2026-12-10)

- feat(token-budget): the world service writes `/run/aiagent-room/quota.json` (0644, atomic, every minute): per CLI (`claude`, `codex`, `agy`) the 5-hour and 7-day `usedPercent` and `resetsAt`, `observedAt`, and a `budget` block (`paceSevenDay`, `ahead`, `mode` = normal | careful | tight | stop; `unknown` when the reading is older than 30 minutes). Numbers only. One rule in `budgetMode` (`internal/world/quotafeed.go`).
- feat(skills): new shipped default skill `token-budget` (17 default skills): what to do in each mode so the tokens last through both windows. `docs/CONTEXT_STANDARD.md` section 5b.
- packaging (hand-install on existing hosts): the binary; `install-skills.sh`, then run `aiagent-room-share.service` once.

## v1.32.0 (2026-12-10)

- feat(web): header redesign (owner-approved, review r20261210-005154-188d5885). The header is icons (game icon set, line and soft, one inline SVG sprite in `index.html`, `currentColor`, no request): Help, New session, Release bell, Connect the phone app (QR) and Account. A room chip `room > workspace` sits beside the machine name (amber with "กำลังดูห้องของ" while an admin looks at another room; click to switch room or workspace). The account button shows the role and opens an account menu: who this token is, AI accounts, paired devices, rule change requests, connect the phone app, and a Language section. Badges (`.navBadge`) sit on the top-right corner of their button and show 1-9 or 9+. The two red dots keep their meaning (rule change requests on Account, new release on the bell) with a tooltip. Nothing else on the page changed.
- feat(web): Help now opens a usage page at `/guide` (also `/aiagent/guide`; 404 while the service is off), Thai text, with the manuals and slides to download at its foot (a signed-in token only). It replaces the four Manual/Slides download buttons.
- feat(i18n): Simplified Chinese (`web/i18n_zh.js`, machine translation, beta) next to Thai, English, Japanese and Russian; the language moved from a header select into the account menu. `Dashboard` stays untranslated. The completeness test covers zh.
- tests: `/guide` routes, zh completeness, sprite and header, badge CSS.

## v1.31.0 (2026-12-10)

- packaging: new shipped default skill `ux-ui` (original text): checklists for one product on iOS, Android and web, covering what differs per platform and what stays identical, touch targets, text that grows in translation, states, feedback, accessibility, responsive web, and a 10-line pre-handoff check. Hand-install on existing hosts: run `install-skills.sh`.
- feat(hooks): `format-after-edit` (PostToolUse: gofmt, ruff or black, shfmt, and the project's own prettier, only if installed, 5 s, silent, one file) and `guard-secrets` now judges writes (Write, Edit, MultiEdit, redirects, `tee`, `sed -i`, `cp`: credential files, secret-looking values into tracked files, fail closed, external rooms stricter). `handoff-note` (SessionStart) tells a new or cleared Claude session to read `HANDOFF.md`. Wired for Claude, Codex and Antigravity where the matrix has the mechanism (`docs/CONTEXT_STANDARD.md` section 8).
- feat(job-end): `/done` slash command (`packaging/commands/done.md`) and `aiagent job-done`: HANDOFF.md (with the old session id and resume command), review, then the room's service types `/clear` once the session is at rest (never while working, asking or with a queued message; once per marker; markers over 10 minutes are ignored), the model returns to the default, all audited. No UI. Codex and Antigravity: next start only.
- feat(branches): policy `deleteMergedBranches` (off by default; `policy.json` or `POST /policy/delete-merged-branches`): a review's merged branch loses its local worktree and branch and, if the forge API allows it with the vault token, its remote source branch; never main/develop/default/release, never with unmerged commits, never forced, audited. Forge settings documented in `docs/CONTEXT_STANDARD.md` and the `safe-git` / `finish-branch` skills.
- packaging (hand-install on existing hosts): the binary; `packaging/hooks/{format-after-edit,handoff-note,guard-secrets}` to `/usr/local/lib/aiagent/hooks/`; `packaging/commands/done.md` to `/usr/local/lib/aiagent/commands/`; `room-share.py`, `agent-loop.sh`, `room-settings.json` (over `/usr/local/share/aiagent/room/settings.json`); the skills `safe-git`, `finish-branch` (`install-skills.sh`).
- feat(hooks): enforced token and safety controls for rooms, the same direction in every CLI. Two shared hook scripts (`packaging/hooks/trim-output`, `guard-secrets`; stdlib Python, no value ever logged) are copied by `room-share.py` root-owned and read-only to `ROOM/hooks`: `trim-output` keeps only the last 120 lines of a shell command plus FAIL|ERROR|panic lines and saves the full output under the room's work dir; `guard-secrets` blocks reading or printing credential files (.env, ~/.ssh, ~/.config/aiagent/env, *.pem, *token*), environment dumps and secrets going into git, and is stricter for `external` rooms. Wired through what each CLI supports: Claude Code (merged into the one `--settings`, and `room-settings.json`), Codex (`-c hooks.PreToolUse`, guard only: its hooks cannot rewrite a command), Antigravity (`~/.gemini/config/hooks.json`). Matrix in `docs/CONTEXT_STANDARD.md` section 8. Hand-install: copy `room-settings.json` over `/usr/local/share/aiagent/room/settings.json` (install.sh keeps an existing one).
- feat(rules): topic rules. A user token's rules take `topics: [{name, text}]` (at most 10; name `[a-z0-9-]`, 40 characters; counted in the same 8000-character cap as `text`, which still works alone). Delivered in the room rules file as `## name` sections; a change restarts the room as before. In `GET`/`POST /tokens/:id/rules`, approve and `GET /rules/mine`. Web: add and remove topics in Accounts, rules; My rules shows them. th/en/ja/ru. Contract in `docs/adr/0001-admin-duty-accounts.md`.
- feat(flow): release-size rule in `choose-flow` (major goes through a SOW to the PM; minor and fixes go straight to the owning session). `pm-base` takes a SOW from outside as the single source, derives `PLAN.md`, assigns jobs by capability. New `docs/SOW_TEMPLATE.md`; `GET /sow-template` downloads it (any token, paired phones too); `POST /pm/sow` (admin) saves a SOW as `SOW.md` in the PM state folder and the brief names it; PM view buttons "Send a SOW to the PM" and "Download the SOW template".
- docs: `docs/CONTEXT_STANDARD.md` section 8, "What each CLI gets", with the gaps left open.
- packaging (hand-install on existing hosts): the binary; the skills `choose-flow` and `pm-base` (`packaging/install-skills.sh`).
- feat(delegate): each session advertises `capabilities` (`shell`, `files`, `vision`, `image`, `handback`), derived from its CLI (only Codex claims `image`; an unknown CLI claims nothing) and adjusted by the admin per room: `POST /rooms/:room/capabilities` `{"add":[...],"remove":[...]}` (room name or `main`; admin only; stored in `<state>/capabilities.json`). Shown as `capabilities` on every session of `GET /sessions` and in the MCP `list_sessions`. `delegate` takes `needs: [...]`: with a session named it is refused (409) when the session lacks one; with none named aiagent picks the first live session that has them all, or answers why none does. An unknown word is 400.
- feat(handback): files come back through a verified exchange, not a path in text. MCP `handback_add {task_id, path}` (worker) and `handback_list {task_id}` (either party). The service copies the file into `<state>/handback/<taskId>/` (plain file inside the worker's own folder, no symlink on the way, owned by the folder's owner, copy mode 0600, 50 files / 100 MB / 24 h, one add a second), records `manifest.json` (taskId, assetId, name, size, sha256) and re-hashes at every list: `delivered` (with a readable path) or `notDelivered` (with why). On `--os-users` the folder gets `setfacl` read for the two parties' OS users only. `report_result` files not in the hand-back reach the orderer marked NOT delivered. See `docs/adr/0002-worker-capabilities.md`.
- packaging (hand-install on existing hosts): the binary; hosts with `--os-users` need `setfacl` (package `acl`) and the state dir traversable (`handback/` is made 0711 by the service).

## v1.30.1 (2026-12-09)

- fix(clis): "CLIs on this machine" and "Update all CLIs" now cover every Codex install, not only the first on PATH. On a host with the system npm copy (`/usr/bin/codex`, the one rooms run) and root's standalone one (`~/.local/bin/codex`), the old list showed only the standalone one as "manual" and the system copy stayed at a version whose model catalog no longer matched (0.142.5 made every Codex session fail with `model_not_in_accessible_catalog`). Each install is listed with its path and method; the one rooms run (outside the service user's home) is marked, in `GET /clis` as `rooms: true`, and per result in `POST /clis/update` status. The npm copy is updated with `npm install -g --prefix <its prefix> @openai/codex@latest` (argv only, no shell); the standalone copy with Codex's own `codex update`. Each install reports its own before/after version. th/en/ja/ru.
- fix(packaging): `install-clis.sh update` updates the standalone Codex with `codex update` instead of failing "was not installed with npm".
- packaging: three more shipped default skills, `receiving-review` and `finish-branch` (adapted from obra/superpowers, MIT) and `frontend-design` (adapted from anthropics/skills, Apache-2.0), each with its `NOTICE`.
- packaging: skills `choose-flow` (pick the lightest way of working) and `create-art-assets` (order art, verify it with a manifest and sha256); `pm-base` gains "Plan only when it pays" (`PLAN.md` for multi-job work only).
- packaging (hand-install on existing hosts): the binary; `packaging/install-clis.sh` if the host runs it by hand.
- feat(skills): six more shipped default skills in `packaging/skills`, all short, on demand and CLI-neutral (Claude Code, Codex, Antigravity): `tdd-loop` and `diagnose-bug` (adapted from mattpocock/skills v1.3.1, MIT; `NOTICE` kept in each folder), and original `self-review`, `security-check`, `safe-git`, `check-frontend`. `docs/CONTEXT_STANDARD.md` lists them and states the license rule for copying a skill. packaging (hand-install on existing hosts): run `install-skills.sh` (installs the missing ones), then `aiagent-room-share.service` once.

## v1.30.0 (2026-12-09)

- feat(reviews): a new review page replaces the earlier rounds of the same work, so the owner rechecks once (owner, 2026-12-09: several rounds of changes each left an open page). A page filed from the same session for the same repo and branch (`aiagent review --repo`) takes the place of every earlier one that is still open or was answered "needs fix": an open one gets status `superseded` (out of the pending list, the counts and push; still readable; a decision on it is refused with 409 naming the newer page), and the newest page lists the rounds and what they asked to fix. `aiagent review --replaces <id>[,<id>]` names pages the rule would not match (same home only); `--new` replaces nothing. An approved page ends its work. The link is kept in the service's own record (`review-decisions`), never taken from the page's file.
- api(reviews) for the phone app, in `GET /reviews` (a room's and the admin's list alike): `status` may be `superseded`; `supersededBy` (id of the newest page of the same work, on a replaced page, also on one answered `revise`); on the newest page `supersedes[]` (ids of the rounds it replaced, oldest first) and `carried[]` (`{reviewId, reviewTitle, item?, note}`: each needs-fix section and note of those rounds; `item` is absent for a note on the whole page); `replaces[]` and `new` echo the agent's flags. Count as pending only `status == "open"`. `POST /reviews/:id/decision` on a superseded page answers 409 `AIAGENT_CONFLICT`.
- feat(web): replaced pages show a "แทนที่ด้วย …" badge and link; the newer page shows "รวมรอบก่อนหน้า N รอบ" with the earlier titles and a tick list of what was asked (the service's record, plus needs-fix notes still drafted in this browser on a replaced page). th/en/ja/ru.
- feat(skills): `send-review`: work is handed in only with `aiagent review` (never an artifact, a chat paste or another tool's document), when to file, what the page holds, building it from `git diff --stat`, `git log --oneline` and the test output's tail, re-filing the same page file for the next round. `room-base.md`'s "Handing work to the admin" is now three lines that point to it (the base file is in every session's context).
- fix(rooms): a room user's own `~/.gemini/GEMINI.md` stays in effect for Antigravity (v1.29.2 moved it to `GEMINI.md.user` and linked root's text over it, so the user's notes stopped applying). `agent-loop.sh` now writes `GEMINI.md` as a file: root's text first (the room's rules, the base rules and the skills index), then the user's notes from `GEMINI.md.user`, written at each start and every 30 s while the session runs (a new skill or an edit of the notes needs no restart). A `GEMINI.md` the user writes is moved into `GEMINI.md.user`; a v1.29.2 link is replaced; when nothing is shared the notes are `GEMINI.md` again.
- packaging (hand-install on existing hosts): `agent-loop.sh` (then restart each room's main session once), `skills/send-review/SKILL.md` into the shared skills folder (`install-skills.sh`), `room-base.md` to `/etc/aiagent/room-base.md` (unless edited locally: then replace its "Handing work to the admin" section), then run `aiagent-room-share.service` once.
- feat(models): one model policy for every CLI: three tiers per provider (owner, 2026-12-09). A session starts on the **mid** model (the existing defaults: Claude Sonnet 5.5, `gpt-6.1-terra`, `gemini-4-hydrogen-medium`), hard work uses **top**, sub-agents and mechanical work **small**. New policy field `tiers` (`claudeTop`, `claudeSmall`, `codexTop`, `codexSmall`, `agyTop`, `agySmall`), set by the admin in settings or `POST /policy/tiers` (validated against each CLI's own model list) and published to the rooms; `GET /models` returns the table as `tiers` (`top`/`mid`/`small` per provider). Seeded for Claude only (Opus 5.5 / Haiku 5.5): nothing ranks the Codex or Antigravity lists, so their top and small stay unset until the admin picks. The seeded room default `claudeNew` is now Sonnet 5.5 (was Haiku 5.5); a host whose policy.json already stores `claudeNew` keeps its value until the admin changes it.
- feat(models): a model raised above the session's default goes back to the default when the task is really finished, and only then: the session's **context is cleared**, or it **hands work in for review** (`aiagent review`, the review tool, a room's spool). There is no timer and no idle window. Only lowered, never raised; never typed into a session that is working, has a question open or has a message waiting; a model no tier names is left alone. Claude Code in a pane the service types into gets `/model <default>`; Codex, Antigravity and terminal / VS Code sessions cannot be changed while running, so they are only told and start on the default next time (`applied: "nextStart"`). Each return is audited (`aiagent.modelRevert`) and the session carries `modelRevert` (`from`, `to`, `at`, `applied` = `now` | `nextStart`) for a day; the web shows "ปรับ model กลับเป็นค่าเริ่มต้น (X → Y)" on the model row (th/en/ja/ru). Setting the model from the web drops the old notice.
- feat(skills): shipped skill `right-model` (`packaging/skills/right-model`): which tier for which work, when and how to get the top model, sub-agents on the small model with the model named in the delegation, drop back after done.
- docs: `docs/CONTEXT_STANDARD.md`, the AI Agent World context standard (rules file budget, skills, memory, `HANDOFF.md` + clear, model tiers and the return to the default, sub-agent briefs and report caps, how an admin measures); linked from `docs/INSTALL.md`. `docs/SECURITY.md`: the return of a raised model.
- packaging (hand-install on existing hosts): the binary; copy `packaging/skills/right-model` to root's `~/.claude/skills/right-model` and run `aiagent-room-share.service` once. In settings, set `claudeNew` to Sonnet 5.5 if rooms should start on the mid model, and pick the Codex and Antigravity top / small models.
- feat(models): the small model is now the enforced default of every sub-agent in every room (owner, 2026-12-09). Claude Code 2.1.334 reads `CLAUDE_CODE_SUBAGENT_MODEL` (found in the installed CLI); `agent-loop.sh` exports it at each start from `/run/aiagent-room/subagent-model`, which the service writes from the policy's Claude small tier (`claude-haiku-5-5` by default) with the room model and again when the tiers change. `model:` on a call still raises one subagent (`_FORCE` is not set). Running rooms get it at their next start.
- feat(agents): shipped agent definitions `finder` (Read, Grep, Glob, read-only Bash; haiku) and `runner` (runs a command, reports the tail; haiku) in `packaging/agents/`, installed by `install-skills.sh` into `~/.claude/agents`, shared by `room-share.py` (`AGENTS=` in share.conf) and linked into each room's `~/.claude/agents` by `agent-loop.sh`. `right-model` documents the rule: a raised subagent model is the delegating agent's explicit choice, and a failed small-model task is retried once on the mid model.
- feat(subagents): each helper shows the model it really ran on and its tokens (input, output, cache read) in the session's helper list, card and panel (th/en/ja/ru). The usage ledger already wrote one line per helper with its own model and the parent's id (`parent`); unchanged.
- api(sessions) for the phone app, in each `subAgents[]` entry of a session: `model` (string, model of its latest assistant line, omitted before its first reply) and `cache` (cache-read tokens); `in` and `out` as before. Ledger lines of a helper: `sid` = `<parent>/agent-<id>`, `parent`, `model`, `in`, `out`, `cache`.
- packaging (hand-install on existing hosts): `agent-loop.sh`, `room-share.py`, `install-skills.sh`, the binary; copy `packaging/agents/*.md` to root's `~/.claude/agents/` (or run `install-skills.sh`), run `aiagent-room-share.service` once, and restart each room's main session once so it starts with the env. Codex and Antigravity: no per-subagent model flag (Antigravity subagents inherit the session's model; Codex not verifiable, login revoked).

## v1.29.2 (2026-12-09)

- feat(rooms): Codex and Antigravity sessions in every room are told about the shared skills and the base rules, as the room's Claude already was (before: the skills index was written only into root's `~/ai-work/{codex,agy}`; a room's Codex and agy got the room's rules alone, and nothing in a room without rules). `room-share.py` writes `ROOM/AGENTS.md` (root-owned, `0644`): one line per skill (path and description; the skill is read when a task needs it), then the text of `ROOM/CLAUDE.md`; and for a room with rules `ROOM/gemini/<room>.md` (root:`<room>`, `0640`): the rules above that text. Codex (`POST /sessions` in a room) gets `developer_instructions` = the room's rules, then `ROOM/AGENTS.md`, capped at 12 KB: the rules are never cut, the shared text is cut at its end (the index is at its start) with the path of the whole file. Antigravity's `~/.gemini/GEMINI.md` is linked by `agent-loop.sh` to `ROOM/gemini/<room>.md` (rules) or `ROOM/AGENTS.md` (no rules); a user's own file is kept as `GEMINI.md.user`, in rooms without rules too. Admin rules stay above everything; a rules change still restarts the room's main session, a change of the skills does not (the rules file never holds the index).
- packaging (hand-install on existing hosts): `room-share.py`, `agent-loop.sh`; then run `aiagent-room-share.service` once and restart each room's main session once (the GEMINI.md link is made when the loop starts).

## v1.29.1 (2026-12-09)

- feat(vault): every room user keeps its own room's tokens for outside services (owner, 2026-12-09: example-room, an `external` room, had no "Tokens for outside services" and could not add its own GitHub token). `GET /vault`, `POST /vault`, `POST /vault/:id/edit|remove` are open to a user token with a room (web, its phone, a browser its phone signed in) and are sent only to that room's own instance, which keeps them in its own state folder (`/home/<room>/.local/state/aiagent/vault.json` + `vault-secrets.json`, the room's OS user, `0600`). Never root's vault, never another room's: a user's `X-Aiagent-As` names nothing. Same rules as the admin's: a value is write-only, shown once when typed, never returned, never in the audit log (the main service records `aiagent.forward`, the room `aiagent.vaultAdd|Edit|Remove` with the name and provider only). The admin keeps root's vault; viewing a room (`X-Aiagent-As`) it manages that room's (before: root's even then). In a room, `git -c credential.helper='!aiagent git-credential --name NAME' push` reads the room's own vault (test: no `--state-dir`, the room's `$HOME`).
- fix(rooms): Google Antigravity said "this CLI is not installed on this machine" in every room: "Update all CLIs" (v1.26) put agy in `/root/.local/bin`, which no room (an OS user of its own, `ProtectSystem=strict`, some with `ProtectHome=tmpfs`) can run. As root on Linux, `aiagent install-agy` (and `install-clis.sh`) now installs to `/usr/local/bin/agy` (root, `0755`, the manifest's SHA-512 checked as before), on every room's `PATH` and visible under both sandboxes; root's own `~/.local/bin/agy` becomes a link to it, so root keeps working from the same path. "Update all CLIs" installs it when `/usr/local/bin/agy` is missing (even if root has its own copy) and, once there, updates it with the same checked install instead of "no known update command". `setup.sh --agy-sandbox` adds the AppArmor profile for `/usr/local/bin/agy` too.
- fix(web): a tab that sat on its sign-in screen across an upgrade kept the old `app.js` (owner, 2026-12-09: example-room's Accounts page showed v1.28's per-provider "Not signed in" cards and an editable "use my own AI accounts" on a v1.29.0 service; the served `app.js` and the room's `/accounts` with `ownAccountsLocked` were right). The v1.28.2 check compared the stream's version with `/me`'s, both read after signing in, so both were already the new one. `index.html` now carries the version that served it (`<meta name="aiagent-version">`), and the page reloads once when `/me` (at sign-in) or the stream names another. The external switch shows 🔒 as well as being disabled.
- feat(rooms): an `external` room is isolated automatically: setting the duty (new token or a change) has systemd run `osuser.sh isolate <room>` (`aiagent-osuser-isolate@.service`), which writes `10-external-isolation.conf` (`ProtectHome=tmpfs`, `BindPaths=/home/<room>`) for the room's two units, or removes it for any other duty, and restarts them only when it changed. It replaces the drop-in added by hand on example-aiagent-host (same file name). A host without the new unit refuses a duty change to `external` (the isolation is the point) and logs it otherwise.
- packaging (hand-install on existing hosts): `osuser.sh`, `aiagent-osuser-isolate@.service`, `install-clis.sh`, `setup.sh`.

## v1.29.0 (2026-12-09)

- feat(rooms): room users open sessions in their own room (owner, 2026-12-09). `POST /sessions` is open to a user token with a room (web and phone), sent only to that room, on the room's AI accounts (v1.25/v1.26); refused without `--os-users`. The "+ เปิด session" button shows for room users. Audited and limited as other writes.
- feat(sessions): every session opened from the web or app records who opened it: `createdBy` (the user's name, the admin-duty account's name, or `admin`) and `createdByRole` (`user`/`duty`/`admin`) in `/snapshot`, `GET /sessions/:id` and the ended list; a chip on the card, the session header and the ended card, and a click on it shows only that person's sessions. A default name starts with the creator (`pattester · Claude · repo (slug)`); a typed name is kept. Older sessions show none. The room learns the creator only from the main service (`X-Aiagent-Creator`), never from a browser.
- feat(rules): rules per user token, set by admins (admin-duty accounts too; never on the root admin's own token): whether the user may open new sessions, which workspaces, CLIs and models, and how many sessions opened from the web may run at once, enforced by the server before the room is reached (403 `AIAGENT_RULES_*`); the model list also holds `POST /sessions/:id/model` and `POST /codex/model`. A rules text (what to do, what is forbidden, where to go) reaches every CLI of the room from a root-owned, read-only file: Claude `--append-system-prompt-file` (the main session also with `--system-prompt-snapshot off`), Codex `developer_instructions`, Antigravity `~/.gemini/GEMINI.md`. Users read theirs ("กฎของฉัน") and send a change request; admins see a dot on 👤, approve (optionally applying edited rules) or reject with a note; all audited. Routes: `GET/POST /tokens/:id/rules`, `GET /rules/mine`, `GET/POST /rules/requests`, `POST /rules/requests/:id/approve|reject` (docs/adr/0001-admin-duty-accounts.md, App contract v1.29.0).
- feat(rooms): duty `external`: the room never inherits root's AI accounts (no Claude token, no Codex key), even if the switch record says otherwise; making a room external drops what it inherited at once and restarts its main session; its "ใช้บัญชี AI ของตัวเอง" switch is on and locked (`ownAccountsLocked`, 409 `AIAGENT_EXTERNAL_OWN_ACCOUNTS`) until an admin changes the duty. It gets no environment files.
- feat(web): the Accounts page is one "AI Account" list of what is signed in or inherited, with "+ เพิ่มบัญชี AI" to sign in another provider, on root's page and in every room; the rooms' Codex API key has its own card. `GET /accounts` is unchanged.
- fix(web): a stray "null" above the AI accounts on a machine without rooms (v1.28.x): `replaceChildren(null)` writes the text "null"; empty entries are now dropped.
- feat(push): a user's new rule-change request is pushed to the admins' phones (the root admin and admin-duty accounts, never a user): kind `rules`, tier normal, `page: "rules"`, `ref` the request id, the requester's name and message; sent once, its own coalescing group. Needs the relay that knows `rules` (aiagentMobile relay); an older relay drops it (`bad_kind`).
- feat(rules): saving a room's rules (or approving a request with rules) restarts that room's main session at once, when the room's text changed: `agent-loop.sh` watches its rules file (`watch_rules`, as `watch_login` does for the account switch) and starts Claude again with the new rules, continuing the conversation. The answers carry `roomRestart`; the web says "ห้องกำลังเริ่มใหม่". Only that room; the same rules saved again restart nothing.
- test(rules): an admin-duty account with rules on its token is not held to them (rules are for role `user`).
- docs: agy 1.5.26 on example-aiagent-host has no system-prompt flag (`agy --help`); the rules keep reaching it through the `~/.gemini/GEMINI.md` link.
- packaging: `room-share.py` writes each room's rules file (root, 0640, the room's group) and knows `external`; `agent-loop.sh` passes the rules to the room's main Claude, links GEMINI.md and restarts the main session when the rules change. Both are installed by hand on an existing host (see INSTALL notes in the release).

## v1.28.2 (2026-12-09)

- fix(web): a page left open across an upgrade loads itself again (owner, 2026-12-09, example-aiagent-host: after v1.28.1 went in, "+ Open session" still showed only "No workspace configured"). Measured on example-aiagent-host: the API with v1.28.1 answers an admin-duty token with its own room's workspace and the other three rooms' (a cold first read too, in about 4 ms; each room's own `/snapshot` answers in under 1 ms), and the real page in a browser lists all four. The desktop tab that showed the empty form had not fetched `app.js` since before the 13:58 install (ingress log) and was signed in with the root admin token (its `GET /models` is the main service's, 2266 bytes; an admin-duty account's goes to its room, 432 bytes), so it still ran v1.28.0's form, which lists only the main service's own workspaces (none). A page reloaded itself only after an update started from that same page. Now `GET /me` names the release that served the page (`version`) and every `hello` of the live stream names the one serving now (`{"rev":N,"version":V}`); the stream reconnects after a restart, and a page whose release differs loads itself again, still signed in. A hidden tab does it when it is shown again.

## v1.28.1 (2026-12-09)

- fix(web): "+ Open session" offered only "No workspace configured" to an admin on an `--os-users` host (owner, 2026-12-09, example-aiagent-host): the form listed only the main service's own workspaces, and root's service there has none (`0 workspace(s)`); every room's workspaces were reachable only after "Enter room". The form now lists every room's workspaces too, grouped by room, and opens the session in the chosen room (`X-Aiagent-As`). An admin-duty account sees its own room's first (as before), then the other rooms'. A plain user is unchanged (opening sessions stays admin-only).
- API: an admin's `GET /snapshot` carries `roomWorkspaces` (`[{room, name, dir, dirExists}]`, read from each room's own instance; the rooms are the token store's). An admin-duty account's home snapshot lists the other rooms' there (its own are its `workspaces`). Never in a user's snapshot or a room's own.
- fix(web): the top bar's version is a chip of its own ("v1.28.1") beside the machine name (owner, 2026-12-09: on a 2000px desktop the name and the version were cut to "S…"). The name shrinks and keeps its full text as a tooltip; the chip never shrinks. At 1320px and below, where the top bar's buttons already fill the row, both step aside as the name did before, rather than show half a chip.
- fix(web): the List and the task board start under the top bar. Both kept the village heading's 72px inset after that heading was hidden, which left an empty dark block (~90px) above "Agent ที่ออนไลน์".
- feat(web): the quota pill warns, then goes (owner, 2026-12-09). It floats under the top bar instead of taking a row of the page, has a ✕, and hides by itself after 8 seconds. It stays gone until the level changes: another mode (`critical` → `reserve`), another window or a reset (remembered per provider, window, mode and reset in `localStorage` `aiagentQuotaSeen`). The top bar's Quota badge is the number that is always there. The rule is unchanged and the same on every page: the pill shows from `critical`, i.e. 30% or less left; the owner's 73% weekly reading is 27% left, which is why it showed.
- fix(web): the session header keeps the 48px avatar (v1.28.0 shrank it to 36px) and stays one row on a wide pane (about 48px tall).
- feat(web): the task board in clear sections: a heading row, one toolbar (filters on the left, pages on the right), the status columns as cards like the List's (they wrap to two or three a row on a tablet instead of squeezing to 128px), and the blocked / failed / cancelled lane with a heading and its count. An empty column says "ไม่มีงาน" (Thai, English, Japanese, Russian) instead of "—". The cards are one size (148px, was 128px, which cut a third line). No action or data changed.

## v1.28.0 (2026-12-09)

- feat(send): every other way a message reaches an agent has the same delivery status as a chat message (owner, 2026-12-09): a review answer ("ส่งให้ agent"), work one session hands another (aiagent MCP `delegate`, and a worker's answer passed back), a message to a workspace (`POST /messages`) and the brief the service types into the PM session. All go through one send path (`sendTracked`, sent.go): a busy session gets it from the outbox as `queued` (with its place), otherwise `sending` → `delivered` → `started` from the transcript; `failed`, `unknown`, `cancelled` as before. Each is a record of the session it reached, so `GET /sessions/:id/sent`, `/snapshot` `sent`, the `sent` event, edit and cancel while queued, and "send again" work for it as for a chat message.
- API: records carry `source` (`message` | `workspace` | `review` | `delegation` | `pm`) in `GET /sessions/:id/sent` and in `/snapshot` `sent`. `POST /reviews/:id/decision` (send) and `POST /messages` answer `messageId` and `status` (and `position`, `queued`, `pendingId` when queued); the MCP `delegate` answer adds `messageId`, `messageStatus` and `position` (its own `status` stays the task's). `POST /pm/messages` adds `status: "started"`: the built-in PM is a model call with no queue, and it starts on the message at once. Cancelling a queued review answer opens the review again. A delegation or the PM brief is nobody's "mine": only the admin may edit or cancel it, and it is never pushed as `started`. The web names the route above each message ("คำตอบรีวิว", "งานจาก agent อื่น", "PM", "ข้อความถึง workspace"), and the review page and the workspace send show the status they got (Thai, English, Japanese, Russian).
- feat(push): no kind of push can be turned off; each carries a tier instead. New fields to the relay: `level` (`urgent` for `answer` and `waiting`, `normal` for `review`, `passive` for `done`), `page` (`session` | `review`: what `ref` names) and, for a coalesced push, `count` (a decimal string, 2 or more). `kind`, `ref`, `name`, `text`, `look` are unchanged. The current relay reads only the fields it knows, so it accepts these and ignores them until it is updated.
- feat(push): one session's items within 2 minutes are one push. The first goes at once; what follows for the same session in the next 2 minutes is held and sent as one push when they end, with the highest tier's kind, `count` and the text "N อัปเดต", linking to that session. An `answer` or `waiting` is never held behind a quieter push: it goes at once with what was held. A question answered meanwhile is dropped. A review page is never merged with another page or a session. A push the relay did not take is sent again on the next tick.
- fix(push): the root admin and admin-duty accounts are now pushed every room's sessions (their questions, waits and finished turns), as their List shows them; before, only rooms' review pages reached them. A user token is still pushed only its own room's.
- feat(web): the session pane's header is one row (owner, 2026-12-09): the back arrow (icon only, named "← ภาพรวม" for a tooltip and a screen reader), a smaller avatar, the name and runtime on one line, the state, the chips, the model and the mode button, and the 🔔 at its right end. The mode button's runtime hint is its tooltip instead of a line. A wide pane fits it in one row (about 36px, was ~100px plus a 42px quota bar on a 2000px desktop); a tablet wraps it to two; a phone keeps its layout. The quota bar under the top bar shows only from `critical` (30% or less left), as a slim pill; at `eco` the top bar's Quota badge carries the number. No button changed what it does.

## v1.27.0 (2026-12-09)

- feat(send): every message sent to a session from the web or the app has an id and a delivery status (owner, 2026-12-09: a message sent while the agent was busy gave no sign it was received until the agent answered). `queued` (held in the outbox, with its place), `sending` (typed, nothing in the transcript yet), `delivered` (Claude Code wrote a `queue-operation` `enqueue` line, or Antigravity a history line: it cannot be lost), `started` (a user turn shows it: a new turn after `dequeue`, or taken into the running turn as `remove` `absorbed_mid_turn` with a `queued_command` attachment), `failed` (refused, interrupted or past the outbox's 6 h), `cancelled`. Read from the outbox and the transcript every 3 s while any message is unfinished (`sent.json`, 24 h).
- API: `POST /sessions/:id/message` adds `messageId` and `status` (and `position` when queued; `messageId` equals `pendingId` then). New `GET /sessions/:id/sent` (`{sessionId, messages:[{id, sessionId, text, status, position?, sentAt, statusAt, error?, mine, canEdit, canCancel}]}`), `POST /sessions/:id/sent/:mid/edit {"message"}` and `POST /sessions/:id/sent/:mid/cancel` (sender or admin only: 403 `AIAGENT_NOT_SENDER`; 409 `AIAGENT_NOT_QUEUED` once typing began; 404 `AIAGENT_NOT_FOUND`; audited as `aiagent.sentEdit` / `aiagent.sentCancel`; one write a second). `/snapshot` carries `sent:[{id, sessionId, status, position?, statusAt, mine, away?}]` without the text, and `/events` sends `event: sent data: {"id":"<sessionId>","rev":N}` when a session's statuses change. Allowed for user tokens and paired phones.
- feat(send): a new status `unknown` for a message typed into a CLI that logs no queue line (Codex): it stayed `sending` for up to 24 h; after 30 minutes with no turn showing it, it is now `unknown` ("ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว", owner 2026-12-09), not `failed`, since it may well have arrived. A later turn that shows it still moves it to `started`; unknown messages are reread once a minute (not every 3 s) until the 24 h horizon. Claude Code and Antigravity, which log their queue, are unchanged. API: `status` may be `unknown` in `GET /sessions/:id/sent`, `/snapshot` `sent` (shown 10 minutes after it became unknown, like `failed`) and the `sent` event; `canCancel` is true for it and `POST /sessions/:id/sent/:mid/cancel` clears it (`cancelled`). The web shows "❔ ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว" with "ส่งอีกครั้ง" and "ล้างรายการ", as for failed (Thai, English, Japanese, Russian).
- fix(push): a relay that refuses an item for good (400, e.g. an unknown kind) is no longer asked again every tick; the item is marked seen. No push is sent when a message starts (owner, 2026-12-09: the sender is watching the reply; only answer, waiting, review and done are pushed).
- feat(web): a status chip under each sent message (🕓 queued (position N) / 🕓 sending / ✓ delivered / ✓✓ started / ⚠️ failed with "send again"), and a "คิว N ข้อความ" bar above the composer that lists the queued ones to edit or cancel. Thai, English, Japanese, Russian.

## v1.26.2 (2026-12-09)

- fix(accounts): on macOS a Claude sign-in from the web Accounts page now ends with Claude Code using the new account. Claude Code reads the login Keychain item first; from the LaunchAgent its update of that item could be refused (`CSSMERR_CSP_NO_USER_INTERACTION`, 2026-12-08), so the new login went to `~/.claude/.credentials.json` and sessions kept the old account (v1.23.0 only said so and pointed at Keychain Access). Measured on the Mac from a LaunchAgent and from a tmux server it started, on throwaway items: deleting an item and creating a new one need no prompt, even for an item whose read does. At the clean end of a web sign-in whose login landed in the file, the service keeps the old item as `Claude Code-credentials.aiagent-backup`, deletes it, creates a new item with the web login (secret on `security -i` stdin, never argv), reads it back and removes the plaintext file; if the Keychain takes no new item, Claude Code reads the file. The Accounts page's "two logins" note gets a "ใช้ login จากหน้าเว็บ" button (`POST /accounts/claude/keychain {"key"}`, admin only, audited as `aiagent.claudeKeychain`) for a mismatch left from before. Linux is unchanged.

## v1.26.1 (2026-12-09)

- fix(ask): answering a multi-question AskUserQuestion from the web or the app stopped on the Submit tab with "หน้าสรุปแสดงคำตอบข้อ "Encryption" ไม่ตรงกับที่เลือก" although the summary showed exactly the options picked (Global PM, 2026-12-09). Claude Code 2.1.325 drew a dim `│` before the summary's first `●` line, so that question was not read from the summary at all and its answer could not be checked. The summary reader now skips that bar, as the question reader already did (`testdata/ask/tabs_review_bar.ansi`, captured from the session). Every answer is still compared with what was picked before Submit is pressed; a summary that differs still stops, and now says what the screen showed.

## v1.26.0 (2026-12-08)

- feat(accounts): rooms inherit Codex through an OpenAI API key the admin enters on the web (Accounts → Codex → "API key for rooms", a password field), with no terminal. `POST /accounts/codex/api-key {"key":"sk-..."}` or `{"remove":true}`: the main service's own route (admin and admin-duty accounts; 403 for users, closed to phones, never forwarded), answers only `{"provider":"codex","apiKey":bool}`, audited as `aiagent.codexApiKey` without the key. The key is kept 0600 in root's state folder; root's own Codex keeps its ChatGPT sign-in. `aiagent room-env-sync` hands it to every inheriting room through the new `aiagent room-codex-write` (as the room's user, key on stdin), which writes the room's `~/.codex/auth.json` the way `codex login --with-api-key` does and keeps the room's own Codex login aside in `~/.codex/auth.own.json` until the switch is turned on. `GET /accounts`: in a room, codex `inherit` is now `root` or `waiting` (was `unavailable`); on the main service with rooms, codex carries `apiKey` (bool).
- feat(accounts): Antigravity stays per room, and says why: `inherit: unavailable` comes with `inheritNote` (its sign-in file holds the Google refresh token).
- feat(clis): "Update all CLIs" installs a missing Antigravity CLI on Linux: `aiagent install-agy` (new), run through tmux, reads Google's release manifest (the one `https://antigravity.google/cli/install.sh` uses), checks the archive's SHA-512 and writes only `~/.local/bin/agy`.

## v1.25.0 (2026-12-08)

- feat(accounts): rooms inherit the root admin's AI accounts by default. A room runs on root's own Claude sign-in at once, with no sign-in of its own; each room has a "ใช้บัญชี AI ของตัวเอง" (use my own AI accounts) switch on its Accounts card: on, it uses the logins it signed in itself; off, root's again. Either way the room's main session restarts on the account now in use (`agent-loop.sh` watches the room's home). A room user (web or phone) flips only their own room's switch; an admin, including an admin-duty account, any room's. API: `GET /accounts` in a room adds `ownAccounts` (bool) and `room`, and each account `inherit` (`root`, `waiting`, `unavailable`); `POST /accounts/own {"on": bool, "room": "name"}` answers `{"room", "ownAccounts", "roomRestart": true}`, audited as `aiagent.ownAccounts`.
- feat(accounts): how root's Claude is handed down: `aiagent room-env-sync` (root, every minute and right after a switch) gives each inheriting room root's access token, expiry, scopes and plan, never the refresh token or root's MCP logins; `aiagent room-claude-write`, run as the room's user, writes it into the room's `~/.claude/.credentials.json` and keeps the room's own sign-in aside in `~/.claude/.credentials.own.json` until the switch is turned on. Claude Code rereads that file when it changes, so root's next token reaches running sessions with no restart. Only root refreshes: the main service runs one short `claude -p --no-session-persistence` as root in the token's last minutes while some room inherits. Codex and Antigravity are not handed down (`inherit: unavailable`): Codex's ChatGPT login renews with a single-use refresh token, so a copy would sign root out; rooms sign in to them themselves. `aiagent-room-env.timer` must be enabled.
- remove(accounts): "Claude for every room" (v1.22.0) is gone: the Accounts card, `GET /claude-token`, `POST /claude-token/start|code|cancel|remove`, `aiagent claude-token save|remove`, `packaging/claude-token.sh` (`aiagent-claude-token`) and the units' `EnvironmentFile=-/etc/aiagent/claude.env`. A `CLAUDE_CODE_OAUTH_TOKEN` still in a room's environment is never used (dropped from everything the room starts, unset by `agent-loop.sh`); remove `/etc/aiagent/claude.env` and `/usr/local/sbin/aiagent-claude-token` by hand. With the switch off, a sign-in a room made itself under v1.24.0 is kept aside and comes back when the switch is turned on.
- fix(accounts): Login for Antigravity answered 200 with `"login": null` and the card stayed "not signed in" with no link and no reason (example-aiagent-host: no `agy` installed). A sign-in CLI that ended at once took its tmux session with it before a separate `set-option remain-on-exit` reached it; remain-on-exit is now set in the same tmux call, so the CLI's last words are shown, and Login for Antigravity refuses up front with `AIAGENT_CLI_MISSING` when `agy` is not installed (the card says so).

## v1.24.1 (2026-12-08)

- fix(send): a message sent from the web or the app to a Claude Code session whose input box held something else nobody was sending (a picture pasted in the terminal and left there, shown as `[Image #14]`) was typed after it, read back as that text plus the message, and refused with "ข้อความในช่องพิมพ์ของ agent ไม่ครบหรือไม่ตรงกับที่ส่ง" after the whole box, the left text included, had been cleared; so the same message went through or not depending on what the box held. Text that stays in the box for 2 seconds is now cleared (logged, redacted) before the message is typed, and the message is sent alone; a box that cannot be emptied gets nothing typed into it. The check that never sends a box that is not exactly the message is unchanged.
- feat(send): what was cleared never vanishes silently. The reply to `POST /sessions/<id>/message` carries an optional `clearedDraft` (at most 40 characters, redacted, nothing after a secret; e.g. `[Image #14]`) when other text was cleared from the box first, and the web adds "ลบข้อความ/รูปที่ค้างในช่องพิมพ์ของ agent ออกก่อนส่ง: …" to its toast (English, Japanese, Russian too). The field is absent otherwise, so older apps are unaffected. Sends through `agcmd dispatch` report it too (a `cleared-draft:` line the service reads back).
- feat(web): a long paste in a message box is one block. Text of 3 lines or more, or over 200 characters, goes in as `[Pasted text #N +M lines]` (was 4 lines or 600 characters, main composer only) in the main composer, the monitor's and the session sheet's, and the whole text is sent. One Backspace or Delete next to or inside the token, or a selection that cuts into it, removes the whole block instead of one character; before, a token cut by one character was no longer expanded and went to the agent as broken text. Edits go through the browser's own editing, so Ctrl+Z brings a deleted block back. Short pastes stay plain text. Sending from one box no longer forgets the pastes of another.

## v1.24.0 (2026-12-08)

- feat(rooms): a user token whose room has duty `admin` is an admin with an account of its own. It may do everything the admin does (tokens, duties, Business Mode, the shared Claude token, vault, environments, policy, PM, tasks, every room's sessions), while keeping its own room (the web starts there; "back" shows the whole machine), photo faces, write limits, phones and AI sign-ins, and is audited by name (`aiagent-admin:<name>@<addr>`). The duty is read from the root-owned duties file at every request, so removing it ends the powers, its phones' included, at once. Root admin only: the root token (host only), its duty, and its phones and browsers (an admin-duty account gets 404 revoking them). Its phone list shows its own phones, every user's with `?scope=all` (never the root admin's). A new token always writes its duty, so a stale `admin` line for a reused name is not inherited. Design: docs/adr/0001-admin-duty-accounts.md.
- feat(rooms): an admin-duty account works from its own room by default, on the web and on its phones (the app needs no change): with no `X-Aiagent-As` the List carries its room's workspaces, new sessions, uploads and its AI accounts go to its room, and every other session on the machine stays listed and writable, each sent to the room that holds it (or to the main service for the root admin's). Machine routes stay the main service's. Plain users still cannot cross rooms.
- feat(accounts): every room user signs in their own Claude, Codex and Antigravity from the web, Business Mode on or off (Business Mode now only decides who picks their own model). Phones and QR-signed browsers may sign their own room's accounts in and out too (a user's device only its own room; the main service's own accounts stay web-only); forwarded and audited as `aiagent.forward`. A sign-in or sign-out of a room's own Claude restarts that room's main session at once, each switch either way (`agent-loop.sh` watches only its own home), and the Accounts card and toasts say it is restarting. A room's own Claude sign-in wins over the shared `claude.env` token: new sessions, `--bg --resume` and the status read drop `CLAUDE_CODE_OAUTH_TOKEN` once the room has its own login, sign-in and sign-out never use it, and `agent-loop.sh` decides it at every start, and the card says when the shared token is in use.
- fix(sessions): a done or parked background job no longer leaves the List, and a send to it no longer fails with "no open session", when one `claude agents` read fails: the last good list stands in for up to 2 minutes (the failure is logged).
- fix(rooms): a room that answers its list late once no longer drops out of the admin's List for a few seconds, and an admin's send to one of its sessions in that window is still forwarded to the room instead of failing on the main service: the room's last good list stands in for up to 30 seconds (logged once).

## v1.23.0 (2026-12-08)

- fix(reviews): "Send to agent" on a review of a background job that has finished (kept by the Claude daemon, reachable with `claude attach`) failed with "this session is open in another Claude Code" although nothing had it open: the send took the stopped-session path and ran `--bg --resume`, which the CLI answers with a copy. A reachable session is now sent by attach, like a message from the web. When the CLI still answers with a copy and no local process holds the session, the error says so (`AIAGENT_SESSION_COPY_ONLY`) and offers a way on from the web instead of blaming a terminal.
- fix(quota): the Claude quota shows the account the instance is signed in as. Every Claude Code process runs `aiagent statusline`, so one file was overwritten by whichever account wrote last (another login's 97% showed after an account switch). Readings are now kept per account under `~/.claude/aiagent-usage/<key>.json` (key: a 16-hex one-way fingerprint, never the token), and the collector picks the account Claude Code itself would use (env token, then the macOS Keychain, then `.credentials.json`). The Accounts page says when the Keychain and the file hold different logins and which one sessions use: on macOS a web sign-in from the launchd service cannot change the Keychain item, so the file and the Keychain can disagree.

## v1.22.0 (2026-12-08)

- feat(accounts): "Claude for every room" on the Accounts page (admin, `--os-users`): the one Claude sign-in every room uses is set, replaced and removed from the web, no terminal needed. Set runs `claude setup-token` on the server the way the Claude sign-in does (open the link, paste the code back); the server takes the token off the setup-token screen itself, checks it with the same pattern as `aiagent-claude-token`, writes `/etc/aiagent/claude.env` in the same format (0600, root-only folder, atomic) and restarts the running rooms. The card shows only whether a token is set and when; the token never reaches the browser, the audit log or a command line. The write runs as `aiagent claude-token save|remove` in a tmux pane (argv, no shell), outside the service's read-only `/etc`. Routes `GET /claude-token`, `POST /claude-token/start|code|cancel|remove`: admin token only (user tokens and phones get 403), audited as `aiagent.claudeToken*`, one write a second. `aiagent-claude-token` stays as the terminal fallback; docs/INSTALL.md and the admin guide now lead with the web.

## v1.21.0 (2026-12-08)

- fix(pair): two people signed in with the same token can each pair a phone. Asking for a pairing code no longer ends the token's other codes (the second "📱 App" a few seconds later made the first phone's fresh code "already used or expired"): up to 5 live codes per token, the token's oldest dropped first, the global cap of 50 kept. `POST /connect/pair` (and `/tokens/:id/pair`) answers an `id` with the code, and `POST /connect/pair/cancel` takes `{"id": "…"}` and ends only that code, and only for the token that asked for it; the web's phone dialog sends its own code's id on close and on "new code". One-time use, the 10-minute life, the failure lockout and "a revoked token's code opens nothing" are unchanged.
- feat(devices): the paired-phones list says which phone is which. The pair redeem body takes optional `name`, `platform` (`ios` | `android`) and `model`, cleaned on the server (trimmed, no control or bidi characters, name 40 and model 60 characters, an unknown platform dropped; no name falls back to the model, then "Phone"); older apps that send only the code still pair. A device keeps its platform, model and the address it paired from; a browser signed in by QR is platform `web` with a short browser description ("Chrome on macOS"). `GET /connect/devices` rows add `platform`, `model` and `pairedFrom` (still the admin's all, a user's own only), and the web list shows an icon by platform (🍎 🤖 🌐 📱), name, model, owner, paired time and address. Older `state.json` loads as before.

## v1.20.4 (2026-12-06)

- fix(sessions): auto-close stops a resting child left running after its tmux session was closed (its parent is the tmux server and no pane holds it, so nobody can type to it any more): `kill -TERM` to its own pid, only while that pid has the start time the session was seen with. A process under any other parent (a terminal app) is left alone.

## v1.20.3 (2026-12-06)

- fix(sessions): auto-close also stops a resting child session that runs in a terminal aiagent did not open (an admin session's helper in its own `tmux new-session`), which has no stop route of its own: its tmux session is closed, and only when that tmux session holds this one agent and nothing else (one pane, no other agent in it). Otherwise it is left as it is.

## v1.20.2 (2026-12-06)

- fix(sessions): a stopped session that aiagent did not open can be removed from the list. Before, only a session opened from aiagent (`aiagent-ws-*`) had a remove; any other stopped session stayed listed for the rest of the day, and the app had no remove at all. `POST /sessions/:id/remove` now takes such a session off every list (List, village, app, push) through `session-dismissed.json`; its transcript stays on disk, and it is listed again once it runs. A running session is refused (409). The web's session page and the app (1.27.1+54) offer "ลบออกจากรายการ" on a stopped session (admin).
- feat(sessions): finished child sessions close by themselves. Once a minute, a session with a parent whose process is gone is taken off the lists, and one that has rested (idle or done, no question waiting, not blocked) for 30 minutes is stopped through its own stop route, then taken off. A child at work or waiting on a person is never touched; a stop that fails is not tried again for an hour. Each close is audited as `aiagent.autoClose`.
- fix(sessions): a sub-agent finished for 30 minutes leaves its main agent's card: neither listed nor counted (a busy session's card said "143 sub-agents", all long finished). Its tokens stay on the Dashboard.

## v1.20.1 (2026-12-06)

- fix(sessions): a session with a parent is never a card, a row or a push of its own, wherever its parent is. Before, a helper whose parent was not listed, or whose parent was itself a helper, stayed in the List and could notify. Now every session with a parent (from `AIAGENT_PARENT_SESSION` or moved under one by the admin) is taken out of the List, the ended list, the village and the push items on the server, so older app builds get it too. It is shown on the session at the top of its parents when that one is listed, otherwise nowhere; its own page still opens. The Dashboard counts a helper's helper on the top session.
- feat(sessions): the admin can put an existing session under another, or back in the list: `POST /aiagent/api/sessions/:id/parent {parent: id|""}` (admin only, audited `aiagent.sessionParent`) and `aiagent adopt PARENT CHILD...` / `aiagent adopt --release CHILD...` on the machine (audited as `cli:<user>`). The choice is kept in `session-adoptions.json` and wins over the variable. A parent may be named by its first 8 characters or by the short id of its background job.

## v1.20.0 (2026-12-06)

- feat(sessions): a session another session opened is folded under it, the way a sub-agent is: it is not a row of the List, a villager, a Dashboard row or a push of its own (web and app). Its parent's card says how many it opened and how many still work, and lists each (name, agent, state; on the web its page opens). The Dashboard counts its tokens, commands and reviews on the parent's row ("N session ย่อย"). A session's parent is the `AIAGENT_PARENT_SESSION` it was started with: read from its tmux session (`tmux new-session -e AIAGENT_PARENT_SESSION=<id>`, every host) and, on Linux, from its process; it is remembered in `session-parents.json`. The snapshot carries `parentSession`, `childSessions`, `childTally` and `foldedSessions`.
- feat(mcp): `delegate` can open a new session for the task (`new_session: {agent, workspace, name, worktree}`): the task is its first message, the caller is its parent, and it answers the task like any worker. A session a user may command opens only what users may open (the room business policy) when the host has user tokens.
- fix(web, app): sending says "ส่ง agent แล้ว" and a resting agent "carries on by itself"; no text a person reads while sending says relay, tmux, headless or ปลุก (wake) any more, in the web, the app (1.27.0+53) or the server's messages on that path.

## v1.19.0 (2026-12-06)

- feat(mcp): sessions hand work to each other. Every session aiagent starts or wakes gets aiagent's own MCP server (`aiagent mcp`, stdio; Claude Code through `--mcp-config`, Codex through `-c mcp_servers.aiagent.*`; nothing is written to the user's own config) with five tools: `list_sessions`, `delegate`, `file_review`, `get_result`, `report_result`. A person talks to one agent (a PM) in the app; it hands a task to another session (e.g. Codex for pictures), which files its work on the Review page; each picture gets its own pass / needs-fix verdict; the verdict goes to the worker by itself, the PM is told of every round, and on approval it gets the approved file paths. The service decides who is calling from the MCP process's parent agent, never from a name the agent passes; only the instance's own sessions are reachable, a session a user may command never reaches an admin-only (protected) one, and every task, answer and wake is audited (`aiagent.mcpDelegate`, `mcpReview`, `mcpReport`, `mcpNotify`) and rate-limited. Room instances (`--listen systemd`) do not offer the tools yet. Design note: docs/maintainers/0001-mcp-in-aiagent-world.md.
- feat(reviews): `file_review` builds the page from pictures (PNG, JPEG, GIF; up to 6), one verdict per picture; a picture too big for the page is shown as a smaller JPEG and its file is left as it is.
- fix(sessions): a Codex session opened from the web or the app no longer exits at once with "the argument '--sandbox' cannot be used with '--approve-for-me'" (Codex 0.172). `--approve-for-me` already runs in the workspace-write sandbox, so `--sandbox workspace-write` is passed only when auto-approve is off; the room launcher does the same.

## v1.18.1 (2026-12-06)

- fix(sessions): sub-agents are never sessions of their own. A run that a program started through the Agent SDK (claude-mem's observer sessions, `claude -p`) was still listed among the day's finished sessions since v1.9.1, 40+ a day on a busy machine; it is not listed any more, while a person's session that was continued headlessly stays. A sub-agent transcript found beside the sessions (`isSidechain` / `agentId`) is never one either. The village no longer draws each sub-agent as its own agent: the main agent's card says how many it launched and how many still run, and its panel lists each one with type, description, status, start, finish and tokens (`subAgentTally`, and `startedAt`, `finishedAt`, `in`, `out` on each sub-agent; finished ones stay listed). The Dashboard row says how many sub-agents the session ran.
- fix(dashboard): every command a person sends is counted, once: "Send to the agent" on a review, an answer to a question or to a job's decision, a tracked job and a new session's first prompt were not counted before, only messages. A room names a counted command in its answer (`commandSid`), so the main service counts what it forwards. "Counted since" gives the time as well as the date: commands sent before v1.18.0 was installed were never counted.

## v1.18.0 (2026-12-06)

- feat(web): the Evening Brief tab ("สรุปเย็น") is replaced by a Dashboard for every role: tokens (input · output) per day over 1, 7 or 30 days, active sessions, commands by channel (Web, iOS, Android; Terminal shows Unknown), review results (approved, changes requested, waiting) and one row per session with its tokens, channels, reviews and topic (the session's title or branch). A sub-agent's tokens are counted once, under the session that launched it. The admin sees every session and the task records that waited on a decision; a user token, and its phone, sees its own sessions (`GET /dashboard`, the same cut as `/usage`). Nothing is estimated: what is not measured reads Unknown. `GET /brief` stays for the app before 1.26.
- feat(server): each command a person sends is counted by channel in a new local ledger, `command-ledger.jsonl` (counters only, never the text; 0600; 90 days), from this release on; the Dashboard says "counted since" the day it began. The web page and the app name themselves with `X-Aiagent-Client`; a paired phone is always the app, a browser a phone signed in is the web, any other token is "api". On an `--os-users` host the main service counts a command it forwards to a room, and the room does not count it again.

## v1.17.7 (2026-12-06)

- fix(relay): a message sent from the web to a background session whose folder is under a trusted root no longer fails with "Claude Code ถามว่าเชื่อถือโฟลเดอร์นี้หรือไม่ … ซึ่งไม่อยู่ใต้ trusted root". Claude Code 2.1.325 asked the folder-trust question on `claude attach` for a worktree (…/LittleDays/.claude/worktrees/T-0001-A1) that ~/.claude.json already trusted, and aiagent, having nothing new to write, left it for the owner and said the folder was outside every root. When the folder the question names is under a trusted root, aiagent now answers "Yes, I trust this folder" itself (audited as `aiagent.autoTrust`), as docs/INSTALL.md says it does; outside every root, the home folder included, the owner still answers. If answering fails, the message says the folder is under a root.

## v1.17.6 (2026-12-05)

- fix(relay): Claude Code's folder-trust question ("Yes, I trust this folder") on a background session's relay pane can be answered from the web and the phone. A session started in the home folder (/root) is asked again on every wake by Claude Code 2.1.337, whose Yes there lasts one session; the question was shown but answering failed with "session นี้ไม่มีหน้าต่างที่เว็บเข้าถึงได้" because the job was not live, and each send replaced the pane with a new one that asked the same. The pane is now kept for the owner, a message sent meanwhile waits until the question is answered, and aiagent still never answers it itself.

## v1.17.5 (2026-12-05)

- fix(reviews): labelling a review page in Safari, on an iPhone, and in the phone app (all WebKit) works: a click on a picture was undone at once ("ยังไม่ได้ตอบ"), because the page read the pass / needs-fix choice from the buttons' outline and WebKit reads an unchosen button's outline as chosen. An unchosen button now has no outline, and the choice is also given as `aria-pressed` and the bar's `data-verdict`.
- fix(reviews): a review page's enlarge view gets the whole window on the web instead of the dialog's frame, so the picture is no longer squeezed into a strip as labels are added; ✕ or Esc in the page gives the frame back. A page that asks for the Fullscreen API gets an in-page cover where the browser has none (iPhone) or refuses it, and the frame allows real fullscreen elsewhere.
- fix(reviews): the frame reports again when asked (`aiagentReviewAsk`), so the phone app, which hooks in after the page has loaded, hears the sections and can hand back kept verdicts. Agents are told to enlarge with an in-page overlay, not the Fullscreen API.

## v1.17.4 (2026-12-05)

- fix(send): a message whose text holds characters the terminal does not draw (a zero-width space, a joiner, an emoji skin tone, a letter plus a separate accent) is no longer cleared from the agent's input box as "not the text that was sent" ("ข้อความในช่องพิมพ์ของ agent ไม่ครบหรือไม่ตรงกับที่ส่ง"). When a box is cleared, the service journal now says, redacted and short, where box and message differed.
- fix(errors): no error is answered with HTTP 502 or 504 any more (now 500), so a proxy in front such as Cloudflare no longer hides the reason and the web shows the real Thai message instead of "No reason came back from the server (HTTP 502)".

## v1.17.3 (2026-12-05)

- fix(push): the phone is no longer told "done" when an agent's turn was started by a sub-agent's hand-back or a background task's notification rather than by a person. A person's own finished turn still notifies, and so does a question (permission prompt) or a blocked agent, whoever started the turn.

## v1.17.2 (2026-12-05)

- fix(reviews): the pass / needs-fix verdicts chosen in a review page are kept in the browser per review, so closing the review dialog, reloading the web page or opening it again shows them as they were, with nothing to copy or paste. They are forgotten once the answer is sent or copied. Agents are told not to build their own save / copy-result / restore-code panels into review pages (an existing page keeps its old panel until the agent files it again).

## v1.17.1 (2026-12-05)

- fix(reviews): "Send to the agent" in a review works on servers whose service cannot write ~/.claude (systemd ReadOnlyPaths): the decision was written into the agent's review page and failed with "internal error" after the answer had already been typed in. The service now keeps decisions in its own state folder, checks it can save before typing, and says the real reason in Thai if it cannot ("ส่งให้ agent แล้ว แต่บันทึกผลรีวิวไม่ได้ … อย่ากดส่งซ้ำ" when the answer did go out).
- fix(codex): trusting a Codex folder works under the same sandbox; the change to ~/.codex/config.toml is applied through the tmux server.
- fix(names): a web name set before 1.15 (for example "Example Project" over "example-prompt-analyze clone") is typed into Claude Code with /rename once the session is idle, so the CLI, `claude agents` and the host menu match the web.

## v1.17.0 (2026-12-05)

- feat(messages): a message to an agent (session, tracked job, PM chat) may be up to 20 000 characters instead of 4 000, so a pasted spec or log is no longer refused with "text is longer than 4000 characters". Long messages reach the agent whole as one paste (1.15.2).

## v1.16.0 (2026-12-04)

- feat(web): a session's pending reviews and its live status line no longer stack above the conversation. They sit behind one bell button at the top right of the pane with a count; it opens a list (a sheet on a phone) with each review's "Open the review" and the latest event. With nothing pending there is no button, and the conversation gets the space.

## v1.15.3 (2026-12-04)

- fix(accounts): Logout of Claude and Codex on the Accounts page works on Linux servers. The service runs sandboxed (ProtectHome=read-only, ~/.claude and ~/.codex read-only), so `claude auth logout` / `codex logout` could not remove the sign-in and always failed with "exit status 1"; the account was never switched. Logout now runs in the tmux server like Login, and a failure shows the CLI's own reason.

## v1.15.2 (2026-12-04)

- fix(send): a long message (for example text with many photo attachments) sent to a background job arrives whole. It was typed key by key; Claude Code treats more than about 800 fast characters as an unmarked paste and kept only the end, so the agent got fragments like "15ab6f9.png" while the web said "sent". Messages are now pasted as one bracketed paste, and the input box is checked before Enter: if it does not hold the message, it is cleared and the send reports an error instead of "ok".

## v1.15.1 (2026-12-04)

- fix(uploads): sending several photos per message no longer fills the attachment store after a few days ("ที่เก็บไฟล์แนบเต็ม"). The folder may hold 3000 files instead of 300; the 1 GiB total, which protects the disk, is unchanged, and files older than 7 days are still removed.

## v1.15.0 (2026-12-03)

- fix(sessions): a resumed background job is shown once, under the conversation it is really writing (Claude Code's own job record: resumeSessionId), whether or not the job has a running process. Before, a job whose process the daemon had parked showed its first, days-old transcript, and the live conversation appeared again as a finished "Claude · <repo>". The job's status line shows again after a resume.
- feat(names): renaming a session on the web while it is not running is kept and typed into Claude Code with /rename once the session runs and is idle (never into a busy session, a question, or a terminal/VS Code session); the web says which happened. A web name stays with a background job when the job moves to a new session id.

## v1.14.0 (2026-12-03)

- feat(web): an ended session is no longer a dead end in the composer. A done background job takes work directly (Send resumes it and types the message); a pinned finished session shows one "Resume to send work" button; a session that cannot be resumed says why in plain words and points to "+ New session". tmux and agcmd are no longer mentioned to users.
- fix(resume): Resume and wake run `claude --bg --resume` in the tmux server instead of inside the service, so they work where the service is sandboxed (systemd ProtectSystem=strict made ~/.claude and /tmp read-only and every resume failed with "exit status 1"). A failure shows the CLI's own last lines; resume and wake failures answer 500, not 502, so a proxy does not replace the reason.
- fix(answer): answering an agent's question from the web works when its screen is taller than 50 rows; relay windows are 220x150, an open relay is resized before answering, and a question that still does not fit says so instead of "the agent is not showing a question any more".

## v1.13.0 (2026-12-03)

- feat(sessions): no agent session disappears silently any more. A session started from the web keeps its last screen when the agent ends and shows under "Session ที่หยุดไปแล้ว" with its name, whether it ended normally or with an exit code and its last lines, until an admin removes it. A configured workspace with no running agent shows under "Workspace ที่ไม่ได้รัน" with a hint to start it; tmux names appear only in Details.
- fix(sessions): opening a session (also from "New job (tracked)") waits about 3 seconds and reports an error with the agent's last lines if it ended at once, instead of "ok". Codex gets its folder marked trusted in ~/.codex/config.toml first (only folders under the trusted roots, appended once, audited).
- Includes v1.12.2, which was tagged but not published.

## v1.12.2 (2026-12-03, tagged, not published)

- fix(service): the service no longer crashes while saving the per-session command counts. A session id taken from a request kept pointing into a reused request buffer, so a later request could change a map key under the encoder ("reflect.Value.Set on zero Value"). Ids are copied, request strings are immutable for every handler, and a failed save is logged instead of taking the process down.
- fix(sessions): programs that drive Claude Code through the Agent SDK (for example claude-mem's observers, names like "563-68") are no longer listed as live agents; the web could neither talk to nor stop them.

## v1.12.1 (2026-12-03)

- fix(phone): a browser signed in with the admin's phone can now choose an answer in an agent's menu, Set as admin, Make PM and use the PM chat, the Job board and run actions, and see the header token count; they all said "ทำจากโทรศัพท์ไม่ได้". Machine settings (vault, updates, policy, accounts, environments, CLIs, rooms), pairing new phones and deleting tasks still need the admin's own token on the web.

## v1.12.0 (2026-12-03)

- fix(jobs): "New job (tracked)" with a provider and no running agent of it now opens a new session, also in a workspace folder that is not a git repository (then without a worktree). When it still cannot, the message says the real reason and the next step instead of only "no configured … workspace has a running agent". A folder the service may not write (e.g. systemd ProtectSystem) is named with the setting to add.
- fix(web): choosing a provider in the composer always sends a new job, so the "Provider routing is for new jobs (mission) only" dead end is gone.
- fix(web): Evening Brief "Changed today" shows the task cards instead of "[object HTMLDivElement]".
- feat(usage): Claude Code sub-agents' tokens are counted in the usage ledger, once, under the sub-agent's own model and never twice with the parent session.
- test: a browser regression test for the web Evening Brief (`go test -tags browser -run TestBriefInBrowser ./internal/world/`, needs Chrome).

## v1.11.2 (2026-12-03)

- fix(phone): an admin's phone can open a new agent session (the app's New session screen) and a browser signed in by a phone can send "New job (tracked)"; both got "ทำจากโทรศัพท์ไม่ได้" (`AIAGENT_DEVICE_FORBIDDEN`). A user's phone is still refused.
- fix(relay): the Worker closes a socket with 1013 when it floods (more than 256 frames or 4 MiB per 10 s for a device) or when more than 1 MiB waits unsent to it; a test guards that no more than 8 devices are admitted even when they connect at once. Worker tests now use `@cloudflare/vitest-plugin`.
- docs: Noise Explorer / ProVerif results for the IK and IKpsk2 patterns of the E2EE prototype (`docs/RELAY_NOISE_EXPLORER.md`; pattern level, not a code audit).

## v1.11.1 (2026-12-03)

- fix(relay): findings of an independent QA review of relay v0 (still test frames only, not end-to-end encrypted). The Worker now refuses (503) when its per-IP limiter is missing or fails, instead of letting the request through; a server socket that has been replaced can no longer change the allow list or pairing window or receive device frames; connection ids skip ids still in use after they wrap; control text over 8 KiB closes the socket before it is parsed. The relay client no longer reads a half-written key when two starts race.
- feat(relaycrypto): a Go prototype of end-to-end encrypted pairing (Noise IKpsk2 with a 6-digit confirmation, IK reconnect, revoke), not used by anything yet and not independently reviewed. See `docs/RELAY_E2EE_PROTOTYPE.md`.

## v1.11.0 (2026-12-03)

- feat(records): `aiagent records list | create | status | evidence | metrics` writes the task and evidence records behind the Evening Brief on the machine itself: no token and no network (the permission is write access to the state directory), JSON on stdin, the same checks as the admin API, every write audited. The service and the command share the records file under a lock, so the Brief shows a write at once and neither overwrites the other. Phones still only read the Brief.

## v1.10.1 (2026-12-03)

- fix(brief): the app's Evening Brief screen loads on an admin's phone. The server refused `GET /brief` to every phone token (`AIAGENT_DEVICE_FORBIDDEN`); an admin's phone may now read it, a user's phone is still refused, and the task records stay web-only.

## v1.10.0 (2026-12-03)

- feat(web): each session shows how many commands you typed and how many the PM relayed (detail panel and list rows), and the header has a chip with today's tokens (admin only; it opens the Token use panel).
- feat(brief): an Evening Brief page (admin) built only from local task and evidence records: today's missions and changes, verified deliverables with their evidence, what needs a decision or is blocked or failed, provider usage and quota with their source (Antigravity tokens and unrecorded human time show as Unknown), and next work. No progress bars or estimated numbers. Task records (`/task-records`, admin only, audited, strict input checks, mode 0600) follow assigned → running → reportedDone → evidenceVerified → humanAccepted → delivered; a task is verified only when every acceptance criterion has passing evidence bound to a revision.
- feat(relay): relay v0 prototype, not end-to-end encrypted and for test frames only: a Cloudflare Worker with one Durable Object per server (WebSocket hibernation, `relay/`, not deployed) and an outbound client in the server, OFF unless `--relay-url` is given (`--relay-echo` answers test frames; nothing else is reachable through it). See `docs/RELAY_V0.md`.
- Japanese and Russian texts for the new labels.

## v1.9.1 (2026-12-02)

- fix(sessions): since v1.6.0 every finished Claude transcript of the day counted as an agent that a message could wake, so sessions that other programs start with the Agent SDK (for example claude-mem's observer sessions, `entrypoint: sdk-ts`) filled the village lounge as sleeping agents. Only sessions a person ran (`entrypoint: cli`, or none on older Claude Code) can be woken now; the others are listed as before, among the finished sessions.

## v1.9.0 (2026-12-02)

- feat(setup): `GET /setup/status` (admin only, cached 5 seconds) tells the app what a new computer still needs: for Claude Code, Codex and Gemini (Antigravity) whether the CLI is installed and signed in, whether tmux works, how many workspaces there are, whether a session can start, and the next step (`install_cli`, `install_tmux`, `login`, `add_workspace`, `ready`). Read-only: it never starts a sign-in or an install and never returns a token. See `docs/SETUP_WIZARD.md`.
- feat(cli): `aiagent enable --pair <https-url>` (and `aiagent pair`) prints the one-time pairing link and a QR for the mobile app right after the token. The link is a secret for 10 minutes; it goes to the terminal only. On a terminal the QR is drawn black on white, so a dark theme does not invert it.

## v1.8.0 (2026-12-02)

- security(accounts): when the service does not run with `--os-users` (shared mode), it now refuses to make a new user identity: a user token (create or reissue), a phone paired to a user, and a browser signed in by a user all answer 409 `AIAGENT_SHARED_MODE`. In shared mode a user token can see and type into the admin's unprotected sessions, which run as the service's own account (root on Linux), so it was never a safe thing to offer. Admin tokens and admin-issued pairings are unaffected, and existing user tokens keep working (nothing is revoked on upgrade). The Accounts panel (admin only) shows a warning with the number of user tokens that should be revoked. `AIAGENT_ALLOW_SHARED_USERS=1` at start allows it again for those who accept the risk (a warning is logged).
- docs: `docs/SECURITY.md` explains shared mode versus `--os-users`; `packaging/install.sh` prints it at the end when `--os-users` is not used. `packaging/setup.sh` already turns `--os-users` on.
- Japanese and Russian texts for the warning.

## v1.7.0 (2026-12-02)

- feat(uploads): the web can attach Markdown and plain-text files (`.md`, `.markdown`, `.txt`, up to 1 MB each). A text file is accepted only if it is valid UTF-8 with no control characters other than tab and line breaks; it is stored under a fixed `.md` or `.txt` name (never the name the browser sent), mode 0600, and is never opened, run or served back. The message the agent reads gets a "text file N: path" line.
- security(uploads): the uploads folder is now capped at 300 files and 1 GiB in total (a new file over the cap is refused with 507 `AIAGENT_UPLOAD_FULL`; newer files are never deleted to make room), old files (7 days) are removed every hour even when nobody uploads, the folder mode is forced to 0700 on every save, a symlinked folder is refused, and each file is created exclusively (`O_EXCL`, 0600) so an existing file or a planted symlink is never written through. Uploaded files are still never executed by the service, and zip archives are still stored whole and never unpacked by it.
- Japanese and Russian texts for the new labels and messages.

## v1.6.0 (2026-12-02)

- feat(sessions): a message to a finished Claude Code agent now wakes it and is delivered (`claude --bg --resume`, up to 20 seconds, `woken: true` in the reply). It runs only after the same permission checks as any message, never for protected sessions, at most 3 wakes a minute per identity (429 `AIAGENT_SLOW_DOWN`), 504 `AIAGENT_WAKE_TIMEOUT` when it does not come up, and each wake is written to the audit log (hash only, never the text). Sessions the server can wake carry `resumable: true`. Codex and Antigravity sessions that have exited still cannot be woken.
- feat(web): a finished main agent is shown as idle and asleep in the lounge ("พัก"), not under "finished sessions", and its message box works. Sub-agents keep saying "finished".
- Japanese and Russian texts for the new labels.

## v1.5.0 (2026-12-02)

- feat(sessions): every session now carries `commands` {human, pm}: how many text commands a person sent to that agent through the web or the app, and how many the PM relayed to it with `agcmd dispatch`. Only numbers are kept (`origin-counts.json` in the state dir, 90 days after the last command); no message text. Text typed inside the terminal itself never reaches the server and is not counted. Counting starts at this version; nothing is counted backwards.
- feat(agcmd): `agcmd dispatch` appends one line (time and workspace name, no text) to `dispatch-log.jsonl` in the state dir after the command was typed; the service reads it to count PM-relayed commands. agcmd and the service must share the same state dir (the default, or the same `AIAGENT_STATE_DIR`).

## v1.4.0 (2026-12-01)

- feat(web, app): a menu in an agent's terminal (such as Claude Code's `/mcp`) now shows the whole screen, scrollable, with Up, Down, Left, Right, Enter, Esc and Tab keys, as in the terminal. Before, only the numbered rows were shown.
- feat(api): `POST /sessions/:id/keys` presses one key from a short allow-list. It sends the key only while the pane shows a menu (409 otherwise), is limited to 10 keys per 5 seconds per identity (429 `AIAGENT_SLOW_DOWN`), is written to the audit log, and a user token may use it like `answer`.

## v1.3.0 (2026-11-30)

- feat(web): the page opens in English (a Thai, Japanese or Russian browser gets its own language; a saved choice always wins). Japanese and Russian are new, machine translated and marked beta, with a language picker in the header. Dates and times follow the page language.
- feat(quota): each quota window shows how long until the reset and where the current pace ends (a straight line from the window start, "at this pace", not a forecast), and the page warns once when a quota drops below 40% or 15% left or is on pace to run out before the reset.
- feat(usage): a ledger of token use per agent (counters only, kept 90 days in the state dir, mode 0600) and `GET /usage?days=N` (admin); the AI energy panel shows the use per agent, provider and day. Claude counts come from live sessions' transcripts, Codex from its rollout; Antigravity has no token numbers. The numbers are estimates, not a bill.
- feat(web): the quota advice now covers every provider at 60% used or more and names the agents using the most tokens in the last 24 hours. It only recommends: a model is never changed on its own (a person presses the button).
- fix(install): the installer finds Homebrew's keg-only `openssl@3`, so a Mac can verify the release signature after `brew install openssl@3`.
- docs: the README says the open-source part stays free and the iOS app is the optional way to support the project; the pricing table is gone (paid add-ons are planned, not on sale).

## v1.2.0 (2026-11-30)

- feat(push): a notification on the phone now carries a short text (at most 80 characters): the agent's question for an answer, the chat's title for a waiting or finished turn. The relay and Apple's or Google's push service see it and the lock screen shows it; a phone with "hide names" on is sent none. Never a token, never a full message, never a question's options. `docs/APP_PRIVACY.md`, `docs/SECURITY.md` and the README say so.
- docs: the phone app runs on iPhone and iPad (README); the app's privacy policy, terms and support page no longer mention Android or Google Play.

## v1.1.0 (2026-11-30)

- feat(world,packaging): the admin's "start in auto-approve mode" switch now reaches the room launchers on a Linux server with rooms: the service publishes it as `/run/aiagent-room/autoapprove` (`1` or `0`, written atomically at startup and on every change), `agent-loop.sh` (a room's Claude Code) and `agent-box.sh` (Codex and Antigravity, including resume and continue) read it at each start, and while it is off no auto-approve flag is passed and the Shift+Tab step toward auto mode is skipped; a missing or unreadable file keeps the old behaviour (on); a running session keeps its mode. New docs: `docs/AUTO_APPROVE.md` (what the switch covers and its limits) and `docs/QUOTA_RUNBOOK.md`. This closes the known limit listed in v1.0.0.

## v1.0.0 (2026-11-30)

The first stable release. Nothing in the code changes from v0.50.0; the version marks the feature set below as the supported surface, and the README status moves from alpha to 1.0.

- Supported: the village and live updates for Claude Code, Codex and Antigravity (agy) sessions; answering questions and permission prompts from the web or the phone; roles (admin, user, Business Mode), QR login and per-device tokens; default models per provider set by the admin and no automatic model downgrade; new sessions in each CLI's safe auto-approve mode and the Shift+Tab mode button; any live session as the working PM with the `pm-base` skill; the review page with pictures and a zip; signed releases for macOS and Linux with a verified installer, including the README prompt for installing with your own AI agent.
- Known limits (also in the README): no outside security audit and a single maintainer; on a Linux server with rooms the admin's auto-approve start switch does not yet reach the rooms' own launchers; Antigravity is read from its terminal screen (no history or sub-agent view, and its usage is not in the quota panel); Codex presence on macOS comes from rollout files only; server-side reason strings are Thai only.

## v0.50.0 (2026-11-29)

- feat(world,web): a "สลับโหมด (Shift+Tab)" button in the session detail sends exactly one Shift+Tab (the key `BTab`, never text or any other key) to a running session through `POST /aiagent/api/sessions/{id}/mode`, then reads the footer and reports the mode: Antigravity cycles `accept-edits`, `auto`, `plan`; Claude Code cycles its permission modes (the footer is read, for example `auto mode on`); in Codex the key toggles plan mode, which is not an approval mode (the note says so). Admin only, audited, refused for a protected session and while the session shows a question or permission prompt, allowed for the admin's paired phone; the footer text returned is one sanitized line of at most 80 characters

## v0.49.0 (2026-11-29)

- feat(world): a new Antigravity (agy) session that aiagent starts is put in Auto mode ("edits & safe commands auto-approved"): once the agy screen shows its footer, aiagent sends one Shift+Tab and accepts the result only when the footer reads `auto` (if it lands on `plan` it is corrected back to `accept-edits`); only when the auto-approve start switch is on, only for agy (Codex uses Shift+Tab for its plan mode), nothing for running sessions, and the wait runs in the background without holding the managed-sessions lock
- feat(world,web): the seeded Antigravity default model is Gemini 4 Hydrogen (`gemini-4-hydrogen-medium`); a value the admin stored is not touched

## v0.48.1 (2026-11-29)

Security fixes from a review of v0.44.0 to v0.48.0:
- fix(world): a user token can no longer message a workspace whose live session is pinned or protected by the admin guard (single-host installs); an uploaded zip is refused when its declared sizes would wrap past the limit, or when it holds a special file, a duplicate or case-folded name, or a `.` or `.git` path part; each token now caps its own SSE tickets (4) so one token can no longer evict another token's or the admin's ticket
- fix(world): Business Mode for a Claude session's model needs an `--os-users` room user, like the Codex path; a model id in `policy.json` that is not a model id (for example one starting with `-`) is dropped on load and re-seeded; the files under `/run/aiagent-room` are written under one mutex through an atomic writer instead of fixed temp names
- fix(world,packaging): a session name that starts with `-` is not passed to `--name`; the model id check in `agent-loop.sh` runs in the C locale
- fix(docs): the security advisory link, the push relay host and a word in `docs/SECURITY.md` that an earlier cleanup had broken are restored

## v0.48.0 (2026-11-29)

- feat(world,web,packaging): any live session can be made the working PM by the admin (`POST /aiagent/api/pm/session`, admin only, audited, one PM at a time): the session gets a "PM" badge and a button to give up the role, aiagent writes a short brief (`<state dir>/pm/brief.md`, at most 4 KB, workers with provider, model and status, no tokens or key paths) and types one short message into that session through the normal delivery path; a protected session, an admin-guard session or a session that lives in a room user's account is refused; the PM is told not to spawn sub-agents but to send work to its workers
- feat(packaging): a neutral base skill `pm-base` (the PM/worker protocol: worktree per task, no pushes to main by workers, done markers, quota handling, admin approval for anything outward-facing) is installed by `install-skills.sh`

## v0.47.0 (2026-11-29)

- feat(world,web,packaging): every session aiagent starts begins in its CLI's own safe auto-approve mode, from one table: Claude Code `--permission-mode auto`, Codex `--approve-for-me`, Antigravity `--mode accept-edits`, Gemini CLI `--approval-mode auto_edit`; a test refuses any bypass flag (`--dangerously-*`, `--yolo`, `--full-auto`, `bypassPermissions`) in a start command; the admin can switch it off (`autoApproveStart`, default on) in the settings panel; running sessions keep their mode; the Antigravity start no longer passes `--mode auto`, which that CLI does not offer to every account; the room Codex launcher uses `--approve-for-me` instead of `--ask-for-approval never`

## v0.46.0 (2026-11-29)

- feat(web): the review page's attach button also accepts a zip (up to 50 MB, with the pictures, ten files in all), shown as a name and size chip, so an icon pack can travel with the verdict
- fix(world): an uploaded zip is refused when it has an absolute or `..` entry name, a symlink, more than 5000 entries, more than 500 MB declared unpacked data or an extreme compression ratio; the server never extracts it

## v0.45.1 (2026-11-29)

- fix(web): a Claude background job that the CLI still lists as done (`claude agents` "Completed") is shown in its own "Session ที่เสร็จแล้ว" group with the status "เสร็จแล้ว" instead of the ended list; it still stays out of the village and the online counter, and it can be messaged again

## v0.45.0 (2026-11-29)

- feat(world,web): the automatic model downgrade when quota runs out is removed: aiagent never switches an agent's model on its own again, a request to enable it is refused, old `policy.json` and room-policy files still load, and the quota banner only reports numbers; the admin changes models by hand
- feat(world,web): the admin sets default models per provider (`claudeAdmin`, `claudeNew`, `agy`, `codex`; seeded Sonnet 5.5, Haiku 5.5, `gemini-4-carbon-medium`, `gpt-6.1-terra`) in the settings panel; new sessions started by aiagent use the default for their provider and role (the room default reaches room instances through `defaults.json`); ids are validated; only the admin can change a model, except a user with Business Mode enabled for that AI, who may choose their own

## v0.44.5 (2026-11-29)

- fix(web,world): the admin's Codex model choice no longer writes `~/.codex/config.toml` (the service's unit keeps it read-only on purpose, so the write always failed): it is stored in aiagent's own state (`codexDefaultModel`, validated) and passed as `-m` to the NEW Codex sessions aiagent starts; running sessions keep their model; `--model` is passed to a new Antigravity session only for an id `agy models` listed; a room session shown in the admin's list now carries its room (`room`), so the choice is sent to that room's own instance; the picker names its target (main service or a room) in its label and in every message

## v0.44.4 (2026-11-29)

- fix(web,world): the model picker no longer offers an Antigravity session the Claude model list (it shows the model read-only and `GET /models` now lists the models `agy models` reports, cached and never blocking); the admin's Codex model choice for a room is sent to that room's own instance so it changes the room user's Codex config instead of the service's, and the message says which Codex it applies to and that running sessions keep their model until restarted

## v0.44.3 (2026-11-29)

- chore: examples, comments, docs and tests use neutral names only; the default release key path is `~/.aiagent-keys/aiagent-release-ed25519.pem` (`AIAGENT_RELEASE_KEY` still overrides it); the orchestrator sandbox hides `~/.aiagent-keys` by default and any extra folders listed in `AIAGENT_SANDBOX_HIDE` (colon-separated absolute or `~/` paths)

## v0.44.2 (2026-11-29)

- fix(world,agcmd): an idle Antigravity (agy) pane that prints "esc to cancel" under its input box is no longer taken for an open dialog, so web, app and `agcmd dispatch` messages are no longer refused with 409; an agy pane still counts as a dialog for a real menu, a permission question, the survey bar or a setup picker, and Claude Code and Codex panes behave as before

## v0.44.1 (2026-11-29)

- fix(world): a plain numbered list in an agy report (for example "1. ... 2. ...") is no longer taken for a menu, so the old "Needs answer" card no longer comes back after a real prompt is answered; a menu on an agy screen needs a cursor marker or a known permission question above it, and an agy session shows "needs answer" only for a real prompt

## v0.44.0 (2026-11-29)

- fix(world,web): an admin keeps its own sessions visible to the mobile app and push (the Protected flag is now set only for non-admin callers; users still see stubs)
- feat(world,web): the admin can set the main/PM agent's model (`POST /aiagent/api/policy/model`, admin only, audited, name validated); each workspace and session carries an optional `model`, shown in the session list and cards; Claude CLI spawns receive `--model`

## v0.43.1 (2026-11-29)

- feat(assets,web): add 3 chibi AI mascot character avatars (`cx-claude`, `cx-codex`, `cx-gemini`) to the character picker
- feat(web): add retry (`↻ ส่งซ้ำ`) and cancel (`✕ ยกเลิกข้อความที่ค้าง`) badges in the composer suggestion bar for stuck unconfirmed or failed messages (desktop and mobile sheet)
- chore(release): add `CHANGELOG.md` and keep only the latest 5 GitHub Releases with build binaries in `packaging/release.sh`

## v0.43.0 (2026-11-29)

- feat(world,web): Antigravity chat & delivery, worktree auto-mode sessions, Codex macOS live detection, reload update check, user logout & Business Mode (master + per-AI toggles)

## v0.42.0 (2026-11-29)

- feat(events,web): use browser `EventSource` with single-use SSE tickets for live updates

## v0.41.0 (2026-11-29)

- feat(events,http): push tasks, PM, and policy over SSE; stop 4s polling; add `no-transform` so Cloudflare does not inject scripts

## v0.40.1 (2026-11-29)

- fix(events): newest SSE stream takes the oldest slot; page indicates when falling back to polling

## v0.40.0 (2026-11-29)

- feat(events): live Server-Sent Events so the page refetches only what changed while keeping the reader's scroll position

## v0.39.10 (2026-11-28)

- fix(accounts): Antigravity sign-in works on macOS without `agent-box`

## v0.39.9 (2026-11-28)

- fix(ask): a blocked job's multi-tab dialog lists every tab from its state file

## v0.39.8 (2026-11-28)

- fix(relay): a blocked background job's open question is read off a relay opened by the snapshot

## v0.39.7 (2026-11-28)

- fix(send): never leave a message in an open dialog; queued messages wait for it; ask driver clears stray answer text

## v0.39.6 (2026-11-28)

- fix(relay): attach a background job by its job id rather than its session id prefix so messages reach jobs whose conversation moved to a new session id

## v0.39.5 (2026-11-28)

- fix(collector): read the full process list so live sessions on a busy Mac no longer look ended

## v0.39.4 (2026-11-28)

- fix(daemon): a stopped background job leaves the online list and the village

## v0.39.3 (2026-11-27)

- fix(reviews): review pages always stay light, send button scrolls into view after confirming, answered reviews leave the list without refresh

## v0.39.2 (2026-11-27)

- fix(web): framed review pages keep their light scheme; Accounts bar gets top, close, and sign out; admin's own role is shown and never changed

## v0.39.1 (2026-11-27)

- feat(web): admin role on every install, login QR only when asked for, jump bar in the Accounts window
- fix(packaging): `aiagent-room-env` without seccomp-based hardening so room user exec no longer fails with `EPERM`

## v0.39.0 (2026-11-27)

- feat(prompt): Claude Code menus on screen can be picked from the web and the app
- fix(security): close audit gaps across users, phones, lockouts, and rooms
- fix(auth): no QR carries a token; retire `/connect/qr`
- feat(channels): terminal and VS Code sessions can take web messages and permission answers through Claude Code channels behind `serve --channels` (off by default)
- feat(environments): admin-only dev/uat/prod environments (dev+uat delivered to rooms, prod never)
- feat(admin-list): follow interactive sessions across `/clear`, per-session admin toggle, fullstack duty
- feat(auth): QR login for the web page and pairing QR for a new user token

## v0.38.1 (2026-11-27)

- fix(collector): a parked terminal no longer hides the background job it became

## v0.38.0 (2026-11-27)

- feat(cli): `aiagent gitlab-mr` reads a merge request's state with a vault token without printing it
- feat(web): role badges on admin agent cards

## v0.37.1 (2026-11-27)

- fix(rooms): a pinned background job stays an admin after its conversation moves to a new session id

## v0.37.0 (2026-11-27)

- fix(world): a background session's `AskUserQuestion` can be seen and answered again
- feat(rooms): admin is a room duty and the guard's admin list is explicit; every select is readable
- feat(web): keep phone dialog to one screen; list and revoke paired phones in popup
- feat(devices): give each paired phone its own revocable token
- fix(pair): one live pairing code per token, ended when dialog closes, audited
- fix(reviews): compare review checkout and home by real paths
- docs & ci: English-first README, assets CC BY 4.0 provenance, security docs, multi-platform PR builds

## v0.36.2 (2026-11-27)

- fix(relay): do not start a relay while a terminal or VS Code process holds the session
- feat(scan): add `govulncheck` and `trivy` runner with JSONL store

## v0.36.1 (2026-11-27)

- fix(web): a running task says when nobody is watching its agent
- docs: add agent guidelines and skill configuration

## v0.36.0 (2026-11-27)

- feat(update): prebuilt releases with signed `SHA256SUMS`; admin bell installs newer releases without Go or a checkout
- feat(faces): photo faces stored per token owner as metadata-free PNG
- feat(serve): `--trusted-proxies` support for reverse proxies (`X-Forwarded-For`)
- feat(connect): one-time 10-minute pairing code and public-URL playbook
- feat(push): notifications carry the agent's character avatar
- Earlier milestones (`v0.26.0`–`v0.35.0`): no double send, multi-question answers, room review previews, room duties, web self-update, macOS codesigning
