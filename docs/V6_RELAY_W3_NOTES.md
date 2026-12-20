# V6 relay slice W3: web SSE over the relay, with reconnect and cancel

Status: branch `feat/relay-w3` (from main 1ff0485, v1.32.27). Test path only. AI-assisted work, **AI-assisted review,
not an independent cryptographic audit**. Gates G1 to G3 are unchanged: the relay is off by default (`--relay-noise`),
the "Relay (test)" switch is off by default, test data only, no mutation route over the relay (the client can ask for
`GET /me`, `GET /snapshot` and `GET /events`, nothing else), no production Worker, no token or credential file, only
`wrangler dev --local`. No iOS or app change. No version bump. No review page was filed.

## What exists

| Piece | Where |
|---|---|
| Incremental SSE parser: any split of the bytes, UTF-8 across chunks, LF / CRLF / lone CR (a CR ending a chunk and the LF starting the next are one line end), one BOM, multi-line `data`, comments and keepalives, `id` (not with a NUL), `retry` (digits only), unknown fields ignored; **caps** (line 16 KiB, event data 32 KiB, event name 64, id 256) that are fatal for the stream, never a silent cut | `web/relay/src/sse.mjs` |
| Event stream state machine (pure: clock, random and the mux are injected): `off, opening, streaming, reconnecting, revoked, failed`; exponential backoff 1 s doubling to 30 s with equal jitter; 1013 floor 5 s; stable-stream reset; refused-dial stop; give-up after 12 failures; idle watchdog (75 s without a byte; the server's keepalive is 20 s); head timeout 30 s; bounded event queue; flow control | `web/relay/src/eventstream.mjs` |
| Mux client: concurrent request streams, **one long-lived stream** (`openStream`), credit given back by the caller, credit for the bytes of a stream we already cancelled, session-level ERROR classes (`revoked` = E_REVOKED, `session_limit` = E_LIMIT), WebSocket close code kept on the error (`wsCode`) | `web/relay/src/muxclient.mjs`, `channel.mjs` |
| Client: `client.events({onEvent})` returns the one controller of this client; opens `GET /events` with the token inside the Noise frame; stops with the client (`close`, `forget`); an in-flight connect that was cancelled no longer writes the client state | `web/relay/src/client.mjs` |
| Panel row "Live events over the relay" (state, reason, retry countdown, "Try again" when stopped), multi-tab note, `attachEvents` for the page, the tab lock | `web/relay/relay-ui.js`, `web/styles.css` |
| The page: `ensureEvents` takes the relay source when the switch is on and the browser is paired (and no other room is being viewed); the same `onEvent` receives the events; `stopEvents`, sign-out, switch off, hidden tab all cancel it | `web/app.js` (`runRelayEvents`, `relayEventsStatus`) |
| Strings in en, th, ja, ru, zh (11 new keys). **ja, ru and zh are machine translation** | `web/i18n*.js` |

### What the page does with the switch on

`ensureEvents()` (called by `poll()`, as before) picks the source: switch on, token present, no `X-Aiagent-As` room in
use (the relay carries no such header) -> `runRelayEvents`; anything else -> `runEvents`, **byte for byte the old HTTP
path (ticket, then `EventSource`)**; a Go test (`TestRelayEventSourceIsBehindTheSwitch`) pins that `runEvents` does not
mention the relay. `runRelayEvents` loads the client, then asks `AiagentRelayUI.attachEvents`. It gets `null` (and the
HTTP stream starts as always) when this browser is not paired, the browser is unsupported, or another tab holds the
stream. A pairing made or forgotten in the panel fires `aiagent-relay-changed`, and the page picks the source again.
Events go to the same `onEvent(ev, name, data)`; `hello` marks the stream up, as for HTTP. While the relay stream is not
streaming, the page's poll runs at its normal pace (`relayEventsStatus`), exactly as for a dropped EventSource.

### Reconnect rules

| Situation | What the client does |
|---|---|
| clean END (the service's 30 min max age, a newer stream took the slot) | reconnect on the same connection after about 0.5 to 1 s |
| stream ERROR `E_TIMEOUT` / `E_INTERNAL` / `E_LIMIT`, or a CANCEL from the server (slow reader) | backoff, same connection |
| session ERROR(0, `E_LIMIT`) (A7 lifetime: 24 h, 2^20 frames, 512 MiB) | connection dropped, **fresh WebSocket and fresh IK**, stream reopened (backoff counts) |
| socket closed, any code | connection dropped, backoff, fresh IK |
| **WebSocket close 1013** (the Worker's budget) | backoff with a floor of 5 s, panel says "The relay asked to wait (1013)" |
| ERROR(0, `E_REVOKED`), WebSocket close 1008 (the Worker's deny), or HTTP 401/403 inside the session (also a one-shot GET) | `revoked`: **stop, no timer, no dial**; the client state says revoked too |
| dial refused 3 times in a row (an unlisted device and a down relay look the same to a browser) | `failed`, class `refused`: stop. The panel says "refused, or this device was revoked" and offers "Try again" |
| HTTP 404 / 400 / 405 / 501 for `/events` | `failed`, stop (asking again will not change the answer) |
| HTTP 429 / 408 / 5xx | backoff |
| not paired (store wiped), unsupported browser | `failed`, stop |
| a line over the cap, a hostile or broken stream | CANCEL, backoff |
| event queue over 1024 events or 256 KiB | CANCEL, backoff (class `overflow`). Round 1 found that this was only true for a queue that drained: the queue, its drain timer and the unconsumed credit now reset on every new stream and every terminal state, so one 1100-event chunk costs one reconnect, not twelve |
| no byte for 75 s | connection dropped (not trusted again), backoff |
| 12 failures in a row | `failed`, class `gave_up` |

A stream that lived 10 s resets the backoff. Nothing reconnects after `stop()`.

### Last-Event-ID and `id:` / `retry:`: what the server supports

`internal/world/events.go` writes only `event:`, `data:` and the comment `: ping` (every 20 s). **It sends no `id:` and
no `retry:`, and does not read `Last-Event-ID`** (no such string in `internal/`). The relay bridge forwards only the token
and `Accept` to the app (A5), so a `Last-Event-ID` header could not reach it anyway. The parser still keeps `id` and
honours `retry` (clamped 250 ms to 30 s) so a future server works, but the client **does not send `Last-Event-ID`**.
Catch-up after a reconnect is the existing mechanism: every new stream starts with `hello {rev, version}`, and the page
answers `hello` with `poll()`.

### Flow control and memory

The server's window per stream is 64 KiB, the connection's 256 KiB. The client credits a chunk (connection and stream
window, `WINDOW_UPDATE`) only when fewer than 32 events wait for the page; a tab that stops consuming stops crediting,
so the server's stream stalls (and is cancelled by the bridge at its own bound, A6). Because one stream's window (64 KiB)
is far below the connection window, a stalled event stream cannot stall `/me` or `/snapshot` on the same connection
(node test `one-shot GETs and the stream share one session`; the Go side proved the same for the server in A6). Bytes of
a stream the client already cancelled still use connection window, so they are credited at the connection level only
(a late stream credit is harmless in `relaymux`, a connection credit too: the cap is 2^31-1).
Memory bound per tab: parser line 16 KiB + event 32 KiB, queue 1024 events and 256 KiB of event data, the channel's
receive queue 256 messages (W2), response bodies 4 MiB for one-shot GETs.

### One stream per tab, and the multi-tab policy

* One `/events` per client: `client.events()` returns the same controller; a second `start()` does nothing; the mux client
  refuses a second concurrent stream (`too_many_streams`). The server caps a token at 4 streams (the oldest gives way) and
  each holds one of the session's 8 slots (A6 notes: with one stream open a device has 7 slots for `/me` and `/snapshot`).
* **One tab per signed-in user holds the relay stream: a Web Lock** `aiagent-relay-events:<role:name:osUser>` taken with
  `ifAvailable`. A tab that cannot take it keeps the normal HTTP stream and the panel says another tab holds it. The lock
  is released by `stop` (hidden tab, sign-out, switch off). A tab that was refused does **not** wait for the lock: it
  tries again the next time `ensureEvents` runs for it (a tab becoming visible again, a token change, a pairing change).
  Browsers without the Locks API get no guard (every tab takes its own stream; the server's cap of 4 applies).
* Different accounts in one browser profile have different identities, hence different locks and different databases (W2).

### Sign-out, switch off, timers

`signOut()` now calls `stopEvents()` first (CANCEL to the server, stream lock released), then `AiagentRelayUI.reset()`,
which stops the controller before it closes the client (so nothing reconnects while the connection goes), drops the
connection and the panel. Every timer of the stream machine (retry, idle, stable, drain) is cleared by `stop()`; a test
asserts that no timer is left. The browser test checks that after sign-out no new socket is opened for 6 s.

## Decisions

1. **The page switches source, it does not duplicate it.** Switch on + paired = relay; otherwise HTTP unchanged.
2. **No fallback from a failed relay stream to the HTTP EventSource.** The ordinary poll (HTTP, with the page's own login
   token, as always) keeps the page fresh, and the panel shows the state. A silent switch to the plain path would hide a
   relay problem from a test path whose purpose is to test the relay. *Review item 11 of the plan asks about "a fallback
   to plain HTTP when the relay fails": what exists is the page's 4 s poll, because the page itself is served over HTTP
   and the relay test client is a side channel for `/events`.* Not paired, another tab, unsupported: HTTP stream.
3. **Stop on refused after 3, not forever.** A browser cannot tell a revoked device from an outage; three refusals in a
   row stop, so a revoked device never loops. Cost: a relay outage of more than about 4 s (1 + 2 s backoff) ends the stream
   with "Try again". A longer-lived policy is a G1 question.
4. **The lifetime ERROR is treated as an ordinary session end** (fresh IK, small delay): the plan gives it no code of its
   own (A6/A7 question 2).
5. **Allowlist.** `client.get` accepts only `/me` and `/snapshot` (`/events` as a GET is refused with class `route`, test);
   the stream route is the constant `/events` and `events()` takes no path.
6. `signOut()` now also clears `st.meFor`. Before, signing in again with the **same token** without a reload left `st.me`
   null (it is only loaded when `meFor` differs); found while testing sign-out then sign-in. One line, web only.

## Tests

| Test | What |
|---|---|
| `web/relay/test/sse.test.mjs` (9) | table of 21 wires, whole; every single cut and every pair of cuts of every wire; byte by byte; 300 seeded random cuttings; a multi-byte character cut anywhere; CR/LF across chunks; caps (giant line, giant event, name, id; fatal and poisoned; stops within the cap when fed 8 bytes at a time); 100k tiny events not retained; random bytes never throw anything but `SSEError` |
| `web/relay/test/eventstream.test.mjs` (22; the round 1 tests are in `review-w3.test.mjs`) | state machine on a fake clock: one stream; stop clears every timer and ignores late callbacks; clean end; backoff ladder 1,2,4,8,16,30,30 s and jitter bounds; 1013 floor; session 1013; revoked (session ERROR, HTTP 401, 403): no timer, no reopen over 24 h of fake time; refused x3; lifetime end; stable reset; head statuses; non-SSE 200; flow control (credit follows the consumer, backlog withholds it, overflow cancels, byte bound); consumer that throws; idle watchdog; head timeout; parse failure; give up; stale generation; `retry:` |
| `web/relay/test/events.test.mjs` (15) | the shipped client (Noise, mux, SSE, machine) against the fake relay on the real wire: an event arrives (chunks split anywhere, token only inside the frame, credit returned); GETs and the stream share one session and the allowlist stays strict (nine path variants refused); one stream; stop sends CANCEL; close() cancels and never reconnects; END then reconnect, dropped socket then fresh IK; 1013 with floor; lifetime ERROR gives a fresh connection; E_REVOKED stops (no dial, client says revoked); 403 head; refused x3; wiped store; hostile 20 KiB line; forget; a forget during an in-flight reconnect does not get overwritten by the late failure (mutation: removing the guard turns it red) |
| `go test ./web` -> `TestRelayEventSourceIsBehindTheSwitch`, `TestLiveStreamStopsFourSecondPollingForEveryView` (pollMs uses 3 -> 4, named) | the relay source sits behind the switch, the HTTP path text is unchanged and does not mention the relay, sign-out stops streams first; strings in all tables (existing test, now 11 more keys) |
| `go test -tags browser -run EventsInBrowser ./internal/relayclient` -> `TestRelayEventsInBrowser` | headless Chrome, real page and world app, real `wrangler dev --local`, Go server as `--relay-noise`. In order: switch on unpaired keeps HTTP; **another tab holds the lock** (a lock held by the page): after pairing the page keeps HTTP and says so; lock released: relay stream, `hello` arrives over the relay, **a real transcript change arrives as an event through the relay**, no EventSource open; **stop sends CANCEL and the bridge's stream pump is gone within 3 s** (Go side: `relayPumps()` counts `pumpStream` goroutines), one stream per tab (ensure x2 opens nothing), the poll starts it again; **a flood of 400 frames makes the Worker close the socket with 1013**, the panel shows reconnecting with "(1013)", the stream recovers on a **new** socket; sign-out: panel gone, `AiagentRelayUI` off, `st.ev` null, relay pump gone, no new or open socket for 6 s, the tab lock released; signing in again resumes from the stored pairing; **revoke at the server**: the stream ends and for 12 s no new socket is dialled and no pump runs; no token or ticket in console, DOM or address bar |
| `TestRelayTestClientInBrowser` (W2) | still passes with the new code in the page |

Screenshots at 360, 768 and 1280 px (other-tab note, streaming, reconnecting after 1013, stopped after revoke) are
written with `RELAY_W3_SHOTS=<dir>`; not committed.

## What the real server does on revoke (observed, then fixed in round 1)

Before round 1 revoking the paired device did **not** deliver `ERROR(0, E_REVOKED)`: `Server.RevokeDevice` closed the Noise
session first (nothing could be sealed), `NoiseHandler.RevokeDevice` used `conn.Close()` (no frame), and the Worker closed the
socket with 1000. The browser saw a closed socket, then three refused dials (1006), and ended as `failed` / `refused`.
After the fix the order is: revoke in the allowlist and the store (new IK refused at once), `conn.Revoke()` on every mux of the
device (ERROR(0, E_REVOKED) sealed and sent), wait for the mux to end (at most 2 s), then close the sessions and the relay
connection. The browser test now reaches `revoked` and opens no further socket. See "Review findings and fixes".

## NOT verified, and limits

* **Never on a real Worker**, never over the internet, never on a phone, **never in Safari or Firefox** (Chrome 159-class,
  Node 24). The Web Locks API and X25519 in WebCrypto in other browsers are unchecked.
* **No long-running soak.** A real 24 h session, 2^20 frames and 512 MiB were only reached with lowered limits (A7, Go) and
  with a faked ERROR in JS. The 30 minute server max-age END was simulated, not waited for. Keepalive timing (20 s) and the
  75 s idle watchdog were tested on a fake clock, not in real time; the browser test ran under a minute per scenario.
* **The JavaScript is not independently audited**; AI-assisted reviews exist: agy neon on W2, and agy neon round 1 on W3
  (see "Review findings and fixes (round 1)" below, fixes in f78a710). No Codex round and no independent review of W3, and no
  review page was filed.
  The SSE parser follows the WHATWG text but is tested against its own table and splits, not against a browser's parser.
* The 1013 close was produced by a frame flood from the page, which also sends garbage to the Go server on that connection;
  the real budget-exceeded cases (a slow reader seen from the Worker, a Worker restart) are not reproduced.
* A tab that lost the lock does not take over when the other tab goes away until its own next `ensureEvents`.
* No `Last-Event-ID`: events between two streams are covered by the `hello` + `poll()` resync only.
* Stream-open requests carry only the token and `Accept` (A5); the event stream cannot use `X-Aiagent-As`, so viewing another
  room uses HTTP.
* The page's HTTP stream, once closed by the switch, frees its server slot at the next failed write (up to the 20 s keepalive,
  existing behaviour), so `worldStreams()` is not a clean count while both sources were used; the test counts the bridge's pumps.
* `npm audit` was not run; no new dependency was added.

## Review findings and fixes (round 1)

AI-assisted review, **not an independent cryptographic audit**. agy neon (Gemini 4 Neon High) reviewed W3 by reading; a verifier
confirmed each finding with a failing test and ran a differential test of the SSE parser against the real `EventSource` of
headless Chrome 159 (55 of 60 streams identical; the 5 differences were the four size caps, by design, and a double BOM).
Severities are the verifier's, after downgrade. The proof tests were copied in, seen RED, then the fixes were made. Tests are
`web/relay/test/review-w3.test.mjs` (node), `internal/relayclient/review_w3_test.go` (Go), `relay/test/w3-fifo.test.ts`
(Worker), `internal/relayclient/browser_sse_diff_test.go` (Chrome).

| Finding (severity) | Fix | Test |
|---|---|---|
| M1 (Medium, server gap, access control stayed fail-closed): a revoked device never got ERROR(0, E_REVOKED) | `Server.RevokeDeviceDeferred` revokes (allowlist, pending pairing, store) at once and returns `finish()` that closes the sessions; `NoiseHandler.RevokeDevice` revokes, calls `conn.Revoke()` on each mux of the device, waits for `Done()` at most 2 s, then `finish()`, closes the sessions and `CloseConn`. The 2 s only delays the teardown of a session that is already ending; the refusal of a new IK does not wait. The Worker already relays frames FIFO before a close or deny (test added, no Worker change needed). The client also treats WebSocket close 1008 (the Worker's deny) as revoked | `TestW3RevokeDeliversEREVOKEDToTheDevice` (Go, was red), `TestSSEDeviceRevokeEndsTheStream` (now asserts `CodeRevoked`), `R1` (close 1008), `relay/test/w3-fifo.test.ts` (2), browser `TestRelayEventsInBrowser` step 8 expects `revoked` (was `failed`/`refused`) |
| H2 (Medium): one chunk over the queue bound wedged the stream until `gave_up`; events queued before revoke were delivered after | queue, bytes, credit owed and the drain timer reset in `attempt()` and cleared in `terminal()` and `stop()` | `A-H2` (was red: six reconnects all overflowed), `A-H2b` |
| M2.3 (Medium): `pair({replace:true})` while a stream ran lost the SAS screen to a reconnect | `pair()` stops the stream before dropping the connection; `rearm()` after a successful pairing | `A-M2.3` |
| M2.1 (Low): revoked was not sticky (a tab coming back redialled three times) | `start()` is a no-op while revoked; only a new pairing (`rearm`) or `forget` clears it | `R3` |
| M2.2 (Low): a one-shot GET answered 403 left the stream reconnecting and flipped the client state back | `markRevoked()` on the stream before the connection is dropped | `A-M2.2` |
| M3 (Low): `forget()`/`close()` during `connect()` left `connecting` and could dial with a forgotten key | `my !== gen` is checked after every await in `doConnect` | `A-M3` |
| M4 (Low): DATA before HEADERS (or a second HEADERS) reached the page | per-stream head flag; the stream is cancelled and reported `bad_response` | `A-M4` |
| H1 (downgraded to Low): bytes parsed but not credited, or sent with DATA+END, leaked connection window | the unconsumed credit and the failing chunk are credited on cancel, end and error (connection level once the stream is over); a GET's DATA+END payload is credited at the connection | `R2`, `R4` (`R5` was already clean) |
| L1 (Low): a second BOM was stripped; Chrome keeps it | `TextDecoder` with `ignoreBOM: true`, the first BOM is stripped by hand | `double-bom`, `double-bom-split`, `triple-bom` in the Chrome differential test |
| L2b (Low): the 1013 floor was exactly 5000 ms | the floor is 5 s plus up to 50 percent jitter | `A-L2b` |
| L5 (Low): `showLogin()` kept the relay client of the previous user | `showLogin()` calls `resetRelayTest()` | `TestRelayEventSourceIsBehindTheSwitch` (extended) |
| L4 (Low): the events row was hidden while the client was `failed` | the row is shown there too | browser screenshots (checked by eye at 360, 768, 1280) |
| L2 first half (rejected): a dial-time 1013 | a browser reports every close before open as 1006; 1013 only arrives after open | none |
| L3 (Info): `retry:` with 10 digits or `0` | not changed (the server sends neither) | none |

The Chrome differential test (`TestSSEMatchesChromeEventSource`, 62 streams) is part of the browser suite: every stream
matches `EventSource` except our four size caps.

Still unverified after this round: a real Worker; Safari, Firefox and a phone; a long soak (the 2 s revoke grace was only
exercised with a device that reads; a device that never reads was not run against the real Worker); `retry:` cannot be
compared with `EventSource` (not observable through its API); the JavaScript has had one AI-assisted review and no independent
audit; ADR 0004 condition 4 is open.
