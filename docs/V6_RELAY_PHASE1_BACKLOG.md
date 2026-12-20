Paused by the owner on 2026-12-13 after A6/A7; the pause was lifted on 2026-12-14 and A3 was done on `feat/relay-a3`.

# V6 relay phase 1: backlog, gates, review pack

Plan: `V6_RELAY_PHASE1.md`. Date: 2026-12-10. Sizes: S under half a day, M 1-2
days, L 3+ days of agent work (estimates, not measured). Repos: `aiagent` (Go
server, Worker `relay/`, embedded web `web/`), `aiagentMobile` (Flutter).
Reviewer column: Codex = workspace `wD1`, agy = workspace `agy` (both through
`agcmd eng <task> <ws>`), PM = the PM session. All reviews are **AI-assisted
review, not an independent cryptographic audit**.

## 1. Slices, in dependency order

| Id | Goal | Files / areas | Acceptance test | Reviewer | Size | Repo |
|---|---|---|---|---|---|---|
| T1 | **Done on `feat/relay-noise-t1`** (`V6_RELAY_T1_NOTES.md`; merge aebf270). **Thinnest end-to-end:** Go server <-> Go test device over the real Worker (`wrangler dev`, then the preview Worker), Noise IK with keys provisioned by the test, one framed `GET /snapshot`-like call that checks `X-Aiagent-Token` and returns a fixed test document. No pairing, no mux, test payload only. | new `internal/relayclient/noisehandler.go`, `internal/relayclient/e2e_noise_test.go`; reuse `internal/relaycrypto` | `TestE2ENoiseSnapshotThroughRelay`: wrong token gets 401 envelope, right token gets the document, relay-side capture of frames shows no plaintext; `go test -race ./internal/relayclient/` | Codex | M | aiagent |
| V1 | **Done on `feat/relay-mux-a2`** (merge 7d6095f; `docs/V6_VECTORS.md`). Vectors v2: header AD, mux layouts, negative vectors, request/response and SSE transcripts, reproducible generator | `internal/relaycrypto/testdata/vectors.json`, `vectors_test.go` | `TestGenerateVectors -update` reproduces the file byte for byte in CI; `TestVectors` still green | Codex | S | aiagent |
| A2 | **Done on `feat/relay-mux-a2`** (`V6_RELAY_A2_NOTES.md`; merge 7d6095f). Mux framing package with flow control, limits, error codes; frame type as AD of DATA | new `internal/relaymux/`, `internal/relaycrypto/session.go` | table tests for every limit in plan 4.3/4.5; `go test -fuzz` 60 s on the decoder finds no panic; vectors from V1 pass | Codex | M | aiagent |
| A4 | **Done** (merged with round 6 as 5b04a1f; `docs/review-results/R6_FINDINGS.md`). Persisted device allowlist bound to device token and `deviceHash`; revoke ends sessions and tells the relay | `internal/relaycrypto/handshake.go`, `internal/world/devices.go` | restart test: paired device reconnects, revoked one does not; `TestRevokeOverRealWorker` (closes live session, next IK refused even if relay `allow` is stale) | Codex | M | aiagent |
| A3 | **Done on `feat/relay-a3`** (`V6_RELAY_A3_NOTES.md`; AI-assisted; one agy neon review round ran, fixes in 020da67, see `V6_RELAY_A3_NOTES.md`; the review pack of section 4 as a whole has not been run). Pairing over the relay: IKpsk2 with the existing ticket as psk, SAS confirm by owner, token minted by the redeem code path, one atomic ticket `take` shared with HTTP redeem | `internal/world/pair.go`, `internal/relaycrypto`, `internal/relayclient` | `TestPairOverRelayHappyPath`, `...WrongTicket`, `...TicketReusedViaHTTPThenRelay` (and the reverse), `...SASMismatch`, handshake caps (plan 4.2), `TestPairOverRealWorker` | Codex then agy | L | aiagent |
| A5 | **Done on `feat/relay-a5-bridge`** (`V6_RELAY_A5_NOTES.md`; merge ef534b3). HTTP bridge: in-process request to the same fiber handlers; relay route allowlist (`GET /me`, `/snapshot`, `/events`); token-to-device match; root admin token refused | new `internal/relayclient/bridge.go`, hook in `cmd/aiagent` flags (`--relay-noise`, default off) | parity test: every allowlisted route returns identical status and body over HTTP and bridge; `AIAGENT_RELAY_ROUTE` for a non-listed route; `AIAGENT_RELAY_DEVICE_MISMATCH` test; per `docs/SECURITY.md` review | Codex + agy | L | aiagent |
| A6 | SSE over mux: `GET /events` stream, flow control, cancel, slow reader. **Done on `feat/relay-a6-a7`** (`V6_RELAY_A6_A7_NOTES.md`) | `internal/relaymux`, bridge | `TestSSEStreamCancel`, `TestSlowSSEReaderStallsOnlyItsStream`, goroutine-leak check; also `TestSSEParityWithHTTPOverRealWorld`, `TestSSEOverRealWorker` | Codex | M | aiagent |
| A7 | Session lifetime (24 h / 2^20 frames / 512 MiB), error-code table, fail-closed paths. **Done on `feat/relay-a6-a7`** (`V6_RELAY_A6_A7_NOTES.md`); the 4.2 handshake caps stay with A3 | `internal/relaycrypto/session.go`, mux | test with lowered limits; every code in plan 4.5 reachable; `TestPlanErrorCodeTableMatchesTheCode` | Codex | S | aiagent |
| R1 | **Done** (merged with round 6 as 5b04a1f; `docs/review-results/R6_FINDINGS.md`). Worker: decide `deviceHash` transport (query vs subprotocol vs first frame); prove no URL or payload logging; pair window only honored while a ticket is open | `relay/src/{index,room,proto}.ts`, `relay/test/` | new tests `no request URL reaches console`, `pair window closes when the server says so`; `cd relay && npm test` | agy | S | aiagent |
| R2 | **Done on `feat/relay-r2` (2026-12-14)**: 31 tests in `relay/test/isolation.test.ts`, no real isolation bug, 4 non-isolation limits in `V6_RELAY_R2_NOTES.md`; agy and Codex review still to run. Tenant isolation and abuse tests in the DO: two serverIds cannot cross; device allowlisted at A refused at B; replayed `IK_M1` flood; handshake-garbage flood; slow-reader | `relay/test/isolation.test.ts` (new) | tests named in the review pack (section 4) pass | agy then Codex | M | aiagent |
| R3 | **Harness ready on `feat/relay-r3` (2026-12-15), long run pending** (the owner runs the 1-hour version; short 2-minute-per-phase run done; client-side counts only, no dashboard numbers yet; `V6_RELAY_R3_NOTES.md`). Cost test with real HTTP-over-Noise traffic (snapshot polling, an SSE hour, idle) on the preview Worker; extends C05; read DO duration from the dashboard | `internal/relayclient/cost_live_test.go` + `docs/V6_RELAY_R3_NOTES.md` | dated numbers: requests, WS messages, DO duration per active server per day, pricing date; labelled test traffic | PM + Codex | S | aiagent |
| V2 | **Done on `feat/relay-w2`** (`V6_RELAY_W2_NOTES.md`; condition 1 of ADR 0004 met: the harness runs in `go test ./web` and in CI). Node harness that runs `vectors.json` against the web client (W-B) | `web/relay/vectors.test.mjs` | 68/68 at the time, 149/149 now (`web/relay/vectors.test.mjs` after the W2 review round added sets and faults); a mutated candidate fails by name | Codex | S | aiagent |
| W1 | **Done 2026-12-13, decision: W-B** (owner, `docs/adr/0004-relay-web-client-wb.md`, with conditions: V2 in CI, more IKpsk2 vectors, noble pinned to an aged release (2.4.0), JS Noise in the review pack before G1; no raw-key fallback; W-A not kept). Web spike: W-A (Go WASM) vs W-B (noble + JS Noise): bundle size (gzip), vector pass, handshake against `wrangler dev` | `web/relay-spike/` (spike, not served); results `docs/V6_RELAY_W1_SPIKE.md` | both 68/68 vectors (Node, Chrome) and live handshake pass; W-B 20.2 KB gzip, W-A 1.27 MB | agy + PM | M | aiagent |
| W2 | **Done on `feat/relay-w2`, test path only** (`V6_RELAY_W2_NOTES.md`; AI-assisted, not an independent cryptographic audit; never on a real Worker, a phone or Safari). Web client: pairing from `https://www.joinanny.com/pair#...` fragment (the fragment layout is a W2 assumption until phase 0 fixes it), IK reconnect, `GET /me`, `/snapshot` through the relay; token and pins encrypted by a non-extractable AES-GCM key, device key a non-extractable X25519 `CryptoKey`, in IndexedDB; behind a "Relay (test)" switch (off by default) | `web/relay/` (module + bundle), `web/app.js` switch, tests under `web/relay/test` and `internal/relayclient/browser_w2_test.go` | `go test -tags browser -run InBrowser ./internal/relayclient`: pair, SAS confirm, snapshot, revoke, next call fails; negative cases; screenshots 360/768/1280 | Codex + agy | L | aiagent |
| W2b | **Done on `feat/relay-pairlink`, test path only** (`V6_RELAY_PAIRLINK_NOTES.md`; AI-assisted, not an independent cryptographic audit; never on a real Worker, a phone or Safari). Server returns `relayLink`/`relayQr` from `POST /connect/pair` (flag on, admin page only); owner UI in the pairing dialog shows it (switch on, "test only") and takes the 6 digits for `POST /connect/pair/confirm`; shared known-answer vectors Go <-> JS | `internal/relaycrypto/pairlink.go`, `internal/world/pair_relay.go`, `web/app.js`, `web/relay/test/pairlink-vectors.test.mjs` | `TestPairLinkInBrowser` (two Chromes, real Worker): link from the UI, second browser pairs, owner types the digits, `/snapshot`; wrong digits, tampered ticket and key, used twice, replaced code, expiry, nobody waiting | Codex + agy | M | aiagent |
| W3 | **Done on `feat/relay-w3`, test path only** (`V6_RELAY_W3_NOTES.md`; AI-assisted, not an independent cryptographic audit; never on a real Worker, a phone, Safari or Firefox; no soak; no review page yet). Web SSE over relay with reconnect and cancel: incremental SSE parser, stream state machine (backoff + jitter, 1013 floor, revoked stops, fresh IK after the lifetime ERROR), window credit, one stream per tab (Web Lock), the page's event source switches to the relay behind the switch | `web/relay/src/{sse,eventstream,muxclient,client}.mjs`, `relay-ui.js`, `web/app.js` | event arrives, cancel closes stream and the server slot returns, 1013 triggers backoff then recovery, revoke stops, sign-out stops: `go test -tags browser -run EventsInBrowser ./internal/relayclient`; node tests `sse`, `eventstream`, `events` | Codex | M | aiagent |
| V3 | Dart VM harness for `vectors.json` with candidates M-A and M-C | `aiagentMobile/test/relay_vectors_test.dart` (new, test only) | same pass rule as V2; `flutter test` | Codex | S | aiagentMobile |
| M1 | Flutter spike: choose M-A (Dart) vs M-C (gomobile); live handshake from the Dart VM or a host test against the Go server; decision as ADR | `aiagentMobile/tool/` or a scratch package, **no change to `lib/`** | table: vector result, license, size, build steps | agy + PM | M | aiagentMobile |
| M2 | Flutter client: `http.BaseClient` over relay, pairing, IK, `GET /me`, `/snapshot`, SSE; behind a debug/test flag | `lib/` relay module, `AiagentApi` constructor injection (doc 41 section 6) | `flutter test`; integration run on a simulator and an Android emulator against the Go server | Codex + agy | L | aiagentMobile |
| M3 | Key storage: Keychain/Keystore via `flutter_secure_storage`, biometric gate via `local_auth` | `lib/` | unit test with fake storage; manual stolen-phone checklist; revoke test | agy | M | aiagentMobile |
| M4 | Export-compliance prep: list of questions for the owner (Info.plist `ITSAppUsesNonExemptEncryption`, App Store Connect questionnaire, Play questionnaire); no answers filed by us | `docs/` note | owner decision recorded | PM | S | aiagentMobile |
| X1 | **Partial on `feat/relay-x1`** (`V6_RELAY_X1_NOTES.md`). Interop matrix: Go server vs Go, Node and Dart clients over `wrangler dev --local`. Go and Node rows run in CI (job `relay-interop`); the Dart row is manual (`AIAGENT_MOBILE_DIR`, Flutter; SKIPPED, not green, without it); the CI job has not run on a GitHub runner | `scripts/relay-interop.sh`, `scripts/relay-interop-node.mjs`, `internal/relayclient/interop_live_test.go`, `.github/workflows/ci.yml` | matrix green on a clean checkout: locally yes for Go and Node (Dart too by hand); clean GitHub checkout not yet shown | Codex | M | both |
| P1 | Review pack run (section 4) on A2..A7, R1, R2, W2, M2; findings triaged, each fixed or accepted by the owner | `docs/` findings file per round | every finding has a failing test or a tool run; zero open High | Codex + agy | M | aiagent |
| G1 | Gate review and owner signature (section 2) | `docs/` sign-off record | owner signature recorded in aiagent Review | PM + owner | S | aiagent |

Order: T1 -> V1 -> A2 -> (A4, R1) -> A3 -> A5 -> A6 -> A7 -> R2 -> R3 -> (V2, W1) ->
W2 -> W3 -> (V3, M1) -> M2 -> M3 -> M4 -> X1 -> P1 -> G1. Web (V2..W3) and Flutter
(V3..M3) lanes can run in parallel after A5. Totals: S x 8, M x 12, L x 4 (24 slices, with W2b; A8 is listed apart).

## 2. Gates

| Gate | Rule | Lifted by |
|---|---|---|
| **G1** | **LIFTED 2026-12-16 by the owner (signed in the session chat), knowing the review was AI-assisted and not an independent audit.** Was: no real customer data over the relay. | The review pack P1 is not clean of every finding (see `V6_RELAY_REVIEW_PACK_STATUS.md`); the owner accepted that. Wording rule stays: never write that the relay is "secure" or "audited"; write "AI-assisted review, not an independent audit". |
| G2 | **LIFTED for hosts that run `--relay-noise` (2026-12-16): the idempotency design, 45 tests under `-race`, and two AI-assisted review passes are done and the second pass's findings fixed (`V6_RELAY_G2_DESIGN.md`).** Mutations over the relay are limited to the listed routes and need an `Idempotency-Key`. Never tried with a real phone; the phone app and the web page do not send the key yet, so nothing uses it until app 1.39. AI-assisted review, not an independent audit. | Done on main. |
| G3 | **Owner approved a production Worker on Cloudflare 2026-12-16.** Still never `joinanny.com/<customerId>` routing in this phase, and the wording rule of G1 applies to every public sentence. | Deployed Worker name and route are recorded in `V6_RELAY_PRODUCTION.md`. |
| G4 | Any new iOS binary, see section 3. | Apple answers App Review and the owner says go. |

## 3. Freeze constraint

The iOS app is in App Review until Apple answers: **no new iOS binary, and no
change to the login, paywall or demo Worker contract.** This plan changes none of
those contracts. Slices by effect on the freeze:

| Slice | Needs a new app build? | Waits for Apple? |
|---|---|---|
| T1, V1, A2-A7, R1-R3, V2, W1-W3, X1, P1, G1 | no (Go server, relay Worker, embedded web) | no |
| V3, M1 | no (Dart VM tests and a spike outside `lib/`; build nothing shipped) | no |
| M2 (relay client in the app) | **yes** | **yes** for iOS; develop on a branch, do not merge to the branch used for a release |
| M3 (Keychain/Keystore storage) | **yes** | **yes** |
| M4 (export questions) | the answer changes `Info.plist`, so it lands with M2 | **yes** |
| Any Android build of M2/M3 | yes | assumption: Android internal test builds are allowed during the iOS freeze, but the same Flutter branch must not be released; **owner to confirm (decision D3)** |

Server-side changes must keep the existing mobile API behaviour for current app
versions (the relay path is additive and default off). A5's parity test is the
guard.

## 4. Review pack for Codex and agy

Rules for every round: read-only on the repo unless the prompt says "write tests
only under the named test file"; a finding counts only with a failing test, a
command output or a file:line the PM can re-run; if the sandbox blocks localhost,
say so, do not guess (doc 44 had that problem); label the report "AI-assisted
review, not an independent cryptographic audit"; no deploys, no real credentials.
Send with `agcmd eng "<prompt>" wD1` (Codex) or `agcmd eng "<prompt>" agy`.

| # | Attack | Tool or test (reproducible) | Prompt (copy as is) |
|---|---|---|---|
| 1 | Handshake misuse: wrong prologue, psk placement, early data, non-empty M1, reuse of one device key for DH and signing, pairing without SAS | `go test -race ./internal/relaycrypto/ -run 'Pairing|SAS|Squatter|Early'`; new negative tests | "Read docs/V6_RELAY_PHASE1.md section 4 and internal/relaycrypto/*.go. Try to make a device join the allowlist without knowing the ticket, without the owner typing the SAS, or with a prologue/serverId from another server. For each attempt write a Go test in internal/relaycrypto/review_handshake_test.go, run `go test -race ./internal/relaycrypto/`, and report: attempt, test name, result, file:line. End with 'AI-assisted review, not an independent cryptographic audit'." |
| 2 | Nonce reuse and counter handling: concurrent Seal, session clone, state reset after reconnect, failure not advancing the counter | `go test -race` stress test with 64 goroutines; `grep -n 'Encrypt\|Decrypt\|Rekey' internal/relaycrypto internal/relaymux` | "Audit how Session.Seal/Open and any new mux code use flynn/noise CipherState. Show whether two frames can ever be sealed with the same (key, nonce): concurrent callers, handshake reuse after reconnect, retry after error. Write a -race stress test and list every call site with file:line. Report only demonstrated or clearly argued issues, marked as such." |
| 3 | Replay: replayed IK M1, replayed DATA, replay after reconnect, relay duplicating or reordering frames | `TestReplayedFirstIKMessage`, `TestReplayedFrameRejected` plus new relay-in-the-middle test harness that duplicates/reorders | "Build a test relay (in Go, in internal/relayclient/review_replay_test.go) that duplicates, drops, reorders and replays frames between a Noise server and device. Show which outcomes are rejected, which session closes, and what server work a replayed IK M1 causes. Quantify server cost per replayed M1 (allocations, ms)." |
| 4 | Key confusion: serverId squatting, Ed25519/X25519 mix-up, device key presented for another server, domain separation of SAS/challenge/serverId labels | `TestSquatterWithOwnSigningKeyIsRejected`, `TestServerIDIsSelfCertifying`; vectors | "List every hash/signature label in internal/relaycrypto and check domain separation and unambiguous encoding. Try to make a signature or hash made for one purpose valid for another. Try to pair a device to server A using server B's keys. Write tests; report test names and results." |
| 5 | Downgrade: change `ver`/`type`, force IK where IKpsk2 expected and the reverse, strip the confirm frame, send DATA before handshake | new table test in `internal/relaymux` / bridge | "Given the outer header in docs/V6_RELAY_PHASE1.md 4.1, write a table-driven test that sends every (ver, type) pair in every server state (no ticket, ticket open, allowlisted, revoked) and asserts the exact close code. Report any state in which application data is accepted before a verified handshake." |
| 6 | Tenant isolation in the Durable Object | `relay/test/isolation.test.ts` (new) with `cd relay && npm test` | "In relay/, write vitest tests: (a) two serverIds, a device allowlisted at A cannot reach B; (b) a server key for A cannot replace B's server socket; (c) a pairing window at A does not admit devices at B; (d) connId from A never appears in B. Run `npm ci && npm test` if the sandbox allows, else say it did not run. Report per test: pass/fail and file:line of the code that enforces it." |
| 7 | Rate limits | `relay/test/hardening.test.ts` patterns; new flood tests | "Attack the Worker and DO limits: handshake garbage flood, replayed IK M1 flood, 9th device, per-IP limiter missing or throwing, oversize control text. For each limit give the number, the test, and the worst-case work one attacker IP can force on the DO per minute." |
| 8 | Cost abuse | numbers from R3; `scripts/` run on preview | "Using the measured numbers in docs for C05/R3 and Cloudflare's current pricing page (cite the date), compute the cost of an attacker who (a) holds 8 idle sockets for a month, (b) floods up to the budget in relay/src/room.ts, (c) pairs repeatedly. Say which numbers are measured and which are assumed. Do not run any load against a non-preview Worker." |
| 9 | Metadata leakage | read `relay/src`, capture frames in a test | "List everything the relay and Cloudflare logs can learn: URL query (deviceHash), sizes, timing, connect times, close codes. Show with a test that no payload byte or token and no ticket reaches console.log or storage in the Worker. Propose wording for the privacy text; do not edit docs." |
| 10 | Token layer: relay path gives no extra privilege | bridge parity test (A5) | "Compare every route in internal/world/devicegate.go deviceRoutes and userRoutes with the relay allowlist. Show a request that succeeds over the relay and fails over HTTP with the same token, or the reverse. Try the root admin token, a user token, a revoked device token and a token from a different device over the relay." |
| 11 | Web and mobile client review | files from W2/M2 | "Review the browser/Flutter relay client for: key stored or logged in clear text, key sent to any origin, ticket in a URL sent to a server, missing CSP/SRI, a fallback to plain HTTP when the relay fails, a second Noise implementation passing vectors but failing live. Cite file:line." |

Findings file per round: `docs/V6_RELAY_REVIEW_<round>.md` (written by the
reviewer's PM, not by this plan). PM triage: Critical/High = fix before G1;
Medium = fix or owner-accepted in writing; Low = log.

## 5. Not verified by this plan

Library facts in `V6_RELAY_PHASE1.md` section 5 (licenses, bundle sizes, package
maintenance, export-compliance classification) were not checked against live
registries; slices W1, M1 and M4 start with that check. Size estimates are guesses.

## 6. Slices left open by review round 7 (2026-12-12)

Round 7 (AI-assisted review, not an independent cryptographic audit) found no High, two Medium and two Low
issues. M1, M2 and L1 are fixed on `fix/relay-r7` (see `V6_RELAY_A5_NOTES.md`, "Round 7"). Two stay open, as
slices for later; neither blocks the current state because the relay is not wired for real data (gate G1,
`--relay-noise` default off).

| Id | Goal | Files / areas | Acceptance test | Reviewer | Size | Repo |
|---|---|---|---|---|---|---|
| A7 (done on `feat/relay-a6-a7`, R7-L2) | Enforce the session lifetime of plan 4.5: 24 h, 2^20 frames or 512 MiB per Noise session, then a fatal ERROR and a fresh IK. Nothing in `internal/relay*` counts frames or bytes or checks age today (this is the existing A7 slice, not new). | `internal/relaymux` (`Conn`) or `internal/relaycrypto/session.go` | test with lowered limits for each of the three; every code in plan 4.5 reachable | Codex or agy | S | aiagent |
| A8 (open, R7 Info) | The Worker room binds `serverKeyHash` on first connect (TOFU, `relay/src/room.ts`). Bind the first claim to a signature by the server's Ed25519 key before any non-test use (T1 notes, A8 option b). Needs a Worker change, so the owner deploys it with `npx wrangler deploy`. | `relay/src/room.ts`, `relay/test/`, `internal/relayclient/client.go` | vitest: a second claimant without the signature is refused; Go client signs the challenge | agy | M | aiagent |

Still open from round 7 as Info only: W-7 (`dec.More()` accepts a trailing `}` or `]` in a control message, only
from an authenticated Worker) and G-08 (an empty `DeviceID` in `AllowBoundDevice` cannot be revoked by
`ByDeviceID`; no production path calls it).
