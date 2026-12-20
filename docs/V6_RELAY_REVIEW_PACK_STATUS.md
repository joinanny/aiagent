# V6 relay: review pack status before gate G1

> **2026-12-16: the owner signed G1 in the session chat**, knowing that this status says G1 could not be signed on the evidence (the review pack P1 was not run as a whole, the whole of it is AI-assisted, no independent audit, no real phone or Safari run). The risks below are accepted by the owner, not removed. Everything public stays worded "AI-assisted review, not an independent audit".

Date: 2026-12-15. Repo state: `main` f6fb0de (v1.32.29). Written for the owner, who reads this one file before deciding
on gate G1 ("no real customer data over the relay", `V6_RELAY_PHASE1_BACKLOG.md` section 2).

**This document does not say G1 can be signed. On the evidence below it cannot yet.** Every claim in it is
**AI-assisted review, not an independent cryptographic audit**: no human cryptographer and no outside firm has read this
code. Reviewers were AI models (Codex CLI 0.172.0 `gpt-6-astra`; agy neon = Gemini 4 Neon High, `gemini-4-neon-high`),
and their findings were checked by the PM-side agent. The relay is a test path: `--relay-noise` is off by default, the web
switch "Relay (test)" is off by default, only `GET /me`, `/snapshot`, `/events` pass, and no production Worker exists.

How this was made: from the repo notes (`docs/V6_RELAY_*_NOTES.md`, `docs/review-results/*`, ADR 0003 and 0004,
`docs/V6_VECTORS.md`, CHANGELOG, `git log`) and the private agy verification records under
`/Users/hotkhwan/joinanny-v3/review-scratch/` (`a3-`, `w2-`, `w3-`, `pl-` verification files, read only). A count in this
file is copied from a note or record; where I could not see it I say so. Nothing in this file was newly reviewed by me.
Other files in that scratch folder (`bp1`, `r1` to `r5ui`) are reviews of the V3 broker and social code, not of the
relay, and are out of scope here.

## 1. Summary in ten lines

1. Built (test path): T1, V1, A2, A3, A4, A5, A6, A7, R1, R2, V2, W1 (decision W-B), W2, W2b (pairlink), W3. Not built: V3, M1, M2, M3, M4, P1, G1. R3: harness ready, long run pending. X1 is partly built (Go and Node rows in CI, Dart row by hand; row 9). A8 (Worker key binding) is open.
2. AI review rounds recorded: Codex rounds 1 to 4, agy round 5 and 6, a round 7 whose reviewer the notes do not name, then one agy neon round each on A3, W2, W3 and the pairlink slice. One live smoke test against the preview Worker (2026-12-11).
3. No finding is recorded as open at High after verification. That is **not** the same as "zero open High" for G1, because the review pack P1 was not run as a whole (section 4).
4. No owner acceptance of any open finding is recorded anywhere. G1 needs "fixed or accepted by the owner".
5. Not done at all: Flutter (M1 to M3), the Dart row of the interop matrix X1 in CI, cost note R3 (harness ready, long run and dashboard numbers pending), export-compliance questions M4, privacy wording for the relay, independent review.
6. ADR 0004 conditions: 1, 2, 3 done; 4 (JS Noise in the review pack) only partly: one agy round on W2.
7. Never tested: a real or production Worker, any phone, Safari, Firefox, a soak, real Cloudflare limits and billing (section 6).
8. Today's re-run (section 9): Go `-race` relay packages pass; `web/relay` 145/145 pass; **`relay` `npm test` was not stable on this machine** (1 to 3 flood tests of 160 timed out in 4 of 4 runs, load average 31 to 42).
9. CI did not run the real-Worker tests for pairing, SSE, revoke and the bridge (section 8, item C1); the `relay-e2e` job now selects them all with `AIAGENT_REQUIRE_WRANGLER=1` (fixed on branch `fix/relay-ci-flaky-docs`; the workflow itself has not been run on GitHub yet).
10. G1 checklist: 14 rows, 2 done, 6 partial, 4 not started, 1 blocked on owner, 1 blocked on missing slices (section 7).

## 2. Slice status (from the code history and the notes; the backlog table itself is stale for several rows)

| Slice | State | Branch or commit | Evidence |
|---|---|---|---|
| T1 | built | `feat/relay-noise-t1` | `V6_RELAY_T1_NOTES.md` |
| V1 | built | with A2 | `V6_VECTORS.md`, `TestVectors` |
| A2 | built | `feat/relay-mux-a2` | `V6_RELAY_A2_NOTES.md` |
| A4, R1 | built | 843fee3, 52c1b30 | ADR 0003, round 6 file |
| A3 | built | `feat/relay-a3` (a6c150a) | `V6_RELAY_A3_NOTES.md` |
| A5 | built | `feat/relay-a5-bridge` (ef534b3) | `V6_RELAY_A5_NOTES.md` |
| A6, A7 | built | `feat/relay-a6-a7` (afbe498) | `V6_RELAY_A6_A7_NOTES.md` |
| R2 | built (tests only) | 996ce38 | `V6_RELAY_R2_NOTES.md`, 31 tests |
| R3 | **harness ready, long run pending** | `internal/relayclient/cost_live_test.go`, `V6_RELAY_R3_NOTES.md` | client-side counts and a dated price table exist; no DO duration from the dashboard, no 1-hour run yet |
| V2, W1 | built; W-B chosen | 1034d38 | ADR 0004 |
| W2, W2b, W3 | built (test path) | 05670f5, b343def, f17289b | notes |
| A8 | **open** (Worker TOFU) | none | backlog section 6 |
| V3, M1, M2, M3, M4 | **not started** | none | no Flutter work in this repo's docs |
| X1 | **partial** (`feat/relay-x1`) | `scripts/relay-interop.sh`, CI job `relay-interop` | `V6_RELAY_X1_NOTES.md`: Go and Node clients over one live local stack; the Dart row runs by hand (SKIPPED, not green, without `AIAGENT_MOBILE_DIR`); the CI job has not run on a GitHub runner |
| P1 | **not run as a pack** | none | section 4 |
| G1 | not signed | none | this file |

## 3. Review rounds, one by one

Reviewer column: what ran. "Verified" means the PM-side agent re-ran a failing test or read the file and line.
Test names are copied from the notes and result files; I did not re-run each one individually (section 9 says what I ran).

### 3.1 Older rounds (files in `docs/review-results/`)

| Round | What was reviewed | By what | Counts as reported | Confirmed and fixed (tests) | Open, accepted, or not re-checked |
|---|---|---|---|---|---|
| 1 (T1) | `feat/relay-noise-t1` 4fcff9f | Codex (run 1 stopped by a content filter, retry ran; it could not bind sockets, so no wrangler e2e) and agy (read-only, nothing run) | Codex 2 Medium, 1 Low, 1 Info; agy 5 Medium, 2 Low, 1 Info | C1 to C4 fixed: `TestReviewCloseDuringHandshake`, `TestReviewOldWorkerCannotDropReusedID`, `TestReviewDuplicateTokenHeaders`; C4 replay memory flush (T1 notes) | agy items are reading-only claims; I did not re-triage them (`T1_FINDINGS.md`) |
| 2 (T1 fixes, V1, A2) | T1 fixes, V1, A2 | Codex only | T1: 2 Medium, 1 Low. V1/A2: Codex said 1 High, 3 Medium, 1 Low, 1 Info | R2-1, R2-2 and A2-01 to A2-06 fixed (`TestReviewA2QueueBoundOnHandlerErrors`, `...EarlyResponseSurvivesRequestCancellation`, `...FinishedReadDoesNotRestartIdleTimer`, `...LoweredFrameBodyRejectsLocalHeaders`, `...NeverOpenedLowerID`, `...PlanHeaderLengthMatchesCodec`). The A2-01 "High" is in the Codex column only; the A2 notes list it as fixed | R2-3 (CI skip) became `TestCIRequiresWrangler`. Wrangler e2e not run inside Codex |
| 3 | round 2 fixes | Codex | 0 High, 2 Medium, 3 Low | R3-1 to R3-4 fixed; R3-5 surviving mutants each now killed (`TestCIRequiresWrangler`, `TestA202WriteAfterEarlyResponseReportsCancellation`, `TestA204LoweredFrameBodyRejectsHandlerHeaders`, `TestReceiveMemoryBoundDerivedFromLimits`) | Codex's 17 mutation results are its own word; I (PM) re-ran 3 tests |
| 4 | round 3 fixes | Codex | 0 High, 1 Medium, 3 Low | R4-1 to R4-4 fixed; checked by mutation in round 5 | wrangler e2e did not run in Codex |
| 5 | round 4 fixes | agy neon (ran tests, vet, build) | 0 High, 1 Medium, 2 Low, 1 Info | R5-1 (ServeGen after ClosedGen leak) and R5-2 (control key repeat or case) fixed in T1 notes "Closed pairs and strict control messages"; R5-3 tests strengthened; R5-4 pinned by a test | the Worker's TypeScript tests were not run by agy |
| 6 | round 5 fixes, R1, A4 | agy neon, Go and Worker runs separately | agy rated 3 High; PM verified: 0 High, 3 Medium (G-01 revoke durability, G-02 hook coverage, G-07 test quality), the rest Low or Info | fixed in 5b3dc64 ("revoke durability, hook coverage, Worker pair window and query") | the fix status of each Low (G-03 to G-06, G-10, W-1, W-2, W-5, W-6) is not listed in the file; I did not check them. **G-08** and **W-7** stay open as Info (backlog section 6). The Worker run was a retry after a hang, and its tier line printed "Gemini 4 Neon" without "(High)" |
| 7 (A5 bridge) | A5 | not named in `V6_RELAY_A5_NOTES.md` | 0 High, 2 Medium, 2 Low, Info | M1 (`TestR7CanceledStreamHandlerStillCountsAgainstLimit`, `TestR7SlotFreedWhenHandlerReturns`, `TestR7FiberAppSkipsCanceledContext`), M2 (`TestR7HandshakeDeadlineClosesSilentConnection`, `TestR7IdleTimeoutAfterHandshake`, `TestR7TrafficResetsIdleTimer`, `TestR7NoDeadlineForHandlerWithoutHandshake`, `TestR7NoiseHandlerReportsEstablished`), L1 (`TestExternalWriteTellsTheDevicesHookOnNextLoad`, `TestWatchStateTellsHookAboutCLIRotate`). L2 became A7 (done) | **A8 open.** No Worker alarm for device sockets while no server is connected (recorded, not done). A canceled stream's handler still runs to its end (bounded to 8) |

The "Codex rounds r1 to r7" the owner mentioned are these seven rows; Codex ran rounds 1 to 4 only, agy ran 5 and 6, and
the round 7 reviewer is not recorded.

### 3.2 agy neon rounds, 2026-12-12 to 2026-12-15 (private verification files read)

Method for all four: agy neon read the diff, ran `go vet` and some `go test`, but **did not run node or the browser
tests** (no `node_modules`, sockets blocked), so its findings were "by reading". A verifier then wrote a failing test per
finding and downgraded severities. Counts "agy -> verified".

| Round | What was reviewed | agy count | After verification | Confirmed and fixed (tests) | Open, accepted, not tested |
|---|---|---|---|---|---|
| A3 pairing (`feat/relay-a3`) | IKpsk2 pairing, `PairGate`, confirm route | High 2, Medium 5, Low 6, Info 2 | **High 0, Medium 1, Low 11, Info 4**. No finding exposed a ticket or token, or let an unconfirmed device in | H1 await counter (`TestReview_H1_AwaitCounterUnderflowsWhenCloseRacesBegin`, `...ReleasedExactlyOnce`, `...CloseDuringCompleteLeavesNothingBehind`); H2.1, M1, M2, M3a, M3b/c, L3, L5, L6 each with a `TestReview_*` test (020da67) | **Not fixed, owner decisions:** M5 (a squatter can burn a ticket, take at first message), H2.2 (a room-admin token can confirm a pending pairing), H2.3 (a user token replaced the single offer; later fixed per ticket in the pairlink slice), L1 (IK has no outer header), M4 (`wirePairing` startup race, Info). **Fixed without a test:** L2 (8-cap overshoot race against IK), L4 (secret zeroing). One recheck in `serve()` after `Complete` is not hit by any test. Not run: `TestPairOverRealWorker` by agy, preview Worker |
| W2 browser client (`feat/relay-w2`) | JS Noise, key store, pairing UI, CSP | High 2, Medium 6, Low 5, Info 3 | **High 0, Medium 3, Low 9, Info 7** | per-user IndexedDB (`M1 the pairing lives in a database per signed-in user`), no silent replace (`M2 a second link does not replace a live pairing`), vectors with reasons (`TestVectorsV2HandshakeFaults`, `TestVectorsV2HandshakeSets`), CSP injection (`TestRelayTestOriginRefusesCSPInjection`), atomic store, JS session limits (`TestXcheck_JSSessionStopsAtTheFrameLimit`), dial timeout, link strictness (commit dfa56a6). A separate JS to Go cross-check ran 359 negative rows and found no incompatibility | M4.2 rejected as Medium. Zeroisation of JS key bytes is best effort. `npm audit` not run. Browser test not in CI. The cross-check and the vectors are made by the Go side they test |
| W3 web SSE (`feat/relay-w3`) | SSE parser, stream state machine, E_REVOKED on revoke | High 2, Medium 4, Low 6, Info 4 | **High 0, Medium 3, Low 9, Info 6** | M1 revoke now delivers `ERROR(0,E_REVOKED)` (`TestW3RevokeDeliversEREVOKEDToTheDevice`, `TestSSEDeviceRevokeEndsTheStream`, `relay/test/w3-fifo.test.ts`), H2 queue wedge (`A-H2`, `A-H2b`), M2.3 (`A-M2.3`), M2.1, M2.2, M3, M4, H1 credit leak, L1 double BOM, L2b jitter, L5 (f78a710). Chrome differential test of the SSE parser: 62 streams, all match `EventSource` except our own four size caps | A device that never reads, on a real Worker, was not run. `retry:` cannot be compared. Never a soak (a 24 h session and 30 min max age were simulated) |
| Pairlink (`feat/relay-pairlink`, reviewed commit a96c996) | link, relay-only ticket, 6-digit UI | High 1, Medium 4, Low 4, Info 1 | **High 1, Medium 3, Low 4, Info 3** (all fixed in 24c2f71) | H1 a leaked link ticket redeemed over HTTP with no SAS: second relay-only ticket (`TestReviewPLLeakedLinkRedeemsOverHTTPWithoutSAS`, `TestReviewPL_H1_LinkTicketIsRelayOnlyPhoneTicketStillWorksOverHTTP`); M1 link not bound to the serving server (`TestReviewPL_M1_MeNamesTheServersRelayIDOnlyWhenTheRelayIsOn`); M2 sign-out (`TestReviewPLSignOutWithDialogOpenEndsTheLink`, browser); M3 parked pairing (`TestReviewPLNewCodeRecoversFromAParkedPairing`); M4 parser asymmetry (shared vectors); offers per ticket | Not done: a real Worker TOFU takeover run, Safari/Firefox, byte diff with the flag off, decoding the QR PNG. The notes file for this slice used to say "No review round ran" (contradiction C2, section 8, now corrected) |

### 3.3 Slices with no recorded AI review round of their own

- **A6, A7:** one "A6 security review" commit (fd15bdf, header injection test) but no review file; A7 was named in round 7 as L2 and built after it.
- **R2:** the notes say "agy and Codex review still to run". The 31 tests are tests written by the same side that built them. No outside round.
- **V1, T1, A2, A4, R1:** reviewed in rounds 1 to 6 only through those rounds.
- **V2 harness:** run by the W2 round (a wrong byte, a lax decoder, a wrong reason, an extractable key all fail by name). No separate round.
- **W1 spike:** no review round; the owner decided W-B on the measurements (ADR 0004).
- **M1 to M4, V3:** not built. **X1:** partial (Go and Node rows; the Dart row is manual).

### 3.4 Live smoke test of the deployed preview Worker (`V6_RELAY_LIVE_TEST.md`)

One run, 2026-12-11 21:12 +07, Mac to the BKK edge, test payload only. Observed: IK works, 200 and 401, a non-allowlisted
device 403, legacy `?device=` 404, replayed M1 refused, no plaintext in 4553 and 4076 captured bytes, revoke closes the
live session in 50 ms. It was a Worker built from main d69fbc3: **it predates A3 pairing, A6, A7, R2, W2, W3 and the pairlink
slice**, so none of those has run on a real Worker. Not tested: a second network, hibernation, load, a 429, the stale-allowlist
revoke path, pairing, Cloudflare-side logs.

## 4. Review pack coverage (backlog section 4, rows 1 to 11) as I read the evidence

This is my reading of the notes, not a record the reviewers signed. "Not done" means the exact prompt in section 4 of the
backlog was not run and no equivalent test is documented.

| # | Attack | Evidence found | My status |
|---|---|---|---|
| 1 | Handshake misuse, pairing without SAS | A3 round, `TestConfirmBoundSASMismatchMintsNothing`, `TestPairOverRelaySASMismatchRefuses`, vectors with 64 faults | partial (no run of the section 4 prompt; no `review_handshake_test.go`) |
| 2 | Nonce reuse, 64-goroutine stress | Codex round 2 checked "a failed OpenAD blocks later SealAD", concurrent writes contiguous | partial (the stress test and the call-site list are not in the repo) |
| 3 | Replay, relay in the middle that duplicates and reorders | `TestReplayedFirstIKMessage`, `TestReplayedFrameRejected`, `TestReplayedAndReorderedWireClosesTheSession`, round 1 replay cost test | partial (no per-replay cost numbers) |
| 4 | Key confusion, domain separation | `TestSquatterWithOwnSigningKeyIsRejected`, `TestServerIDIsSelfCertifying`, vectors `serverId_mismatch_refused` | partial (no label-by-label review file) |
| 5 | Downgrade, every (ver, type) in every state | `TestWrongHeaderOrSizeClosesTheSession`, early data case | **not done** as the table test the prompt asks for |
| 6 | Tenant isolation in the DO | `relay/test/isolation.test.ts`, 31 tests, no isolation bug | done as tests; **no agy or Codex round on it** |
| 7 | Rate limits, worst case work per IP per minute | R2 flood tests | partial: R2 notes defer the per-IP worst case to R3 |
| 8 | Cost abuse | R3 harness (short run only) | **not done** (needs the R3 long run and dashboard numbers) |
| 9 | Metadata leakage | test `no request URL, header or payload reaches console.*`; ADR 0003; A9 in T1 notes | partial: privacy wording not proposed or written |
| 10 | Token layer, no extra privilege | A5 parity tests, `TestBridgeRefusalsOverRealWorld`, round 7 | partial (no round that ran the row 10 prompt) |
| 11 | Web and mobile client | agy rounds on W2, W3, pairlink | web: partial; **Flutter: not applicable, not built** |

## 5. Findings still open or accepted (nothing here is owner-accepted yet)

| Item | Severity as recorded | Why it is open | Needs |
|---|---|---|---|
| A8: Worker trusts the first claimant of a serverId (TOFU) | Info (round 7), Medium by T1 owner decision A8 | needs a Worker change and an owner deploy | owner: accept for preview, or build option (b) before any non-test use |
| A9: relay sees sizes, timing, deviceHash; no padding | design | by T1 decision A9 | owner: wording in the privacy text, padding decision before real data |
| R2 limits: slot squatting while a pair window is open; budget is per socket and a reconnect restarts it; requests without `CF-Connecting-IP` share one bucket | not isolation bugs | not measured on real Cloudflare | R3 measurement, owner acceptance |
| A3 M5: a squatter can burn a ticket | Low (plan decision) | plan 4.2 take at first message | owner decision 2 |
| A3 H2.2: a room-admin token can confirm or burn a pending pairing | Low | no escalation found | owner decision 3 |
| A3 L1: IK has no `01 03` outer header, pairing uses `01 01`/`01 02` | design | would change T1, vectors, W-B | owner decision 1 |
| A3 M4 (`wirePairing` startup race), W-7 (`dec.More()` trailing `}`), G-08 (empty `DeviceID` cannot be revoked), W2 zeroisation, A3 L2 and L4 (fixed without tests) | Info or Low | never fixed or untested | accept in writing or fix |
| Round 6 Lows G-03 to G-06, G-10, W-1, W-2, W-5, W-6 | Low | fix status not recorded | PM check |
| No Worker alarm closes a device socket when no server is attached | Low | recorded in the A5 notes, not built | owner |
| Idle limit: about 5 minutes after the device's confirm frame, not shown to the owner | UX | A3 decision 4, pairlink decision 3 | owner |

## 6. Never tested

| Not tested | Where it is recorded |
|---|---|
| The Worker built from current main on a real Cloudflare account (the only live run used d69fbc3) | LIVE_TEST, all W notes |
| Safari, Firefox, any phone, any browser other than headless Chrome 159-class; Web Locks and X25519 in WebCrypto elsewhere | ADR 0004, W2, W3, pairlink notes |
| A soak: a real 24 h session, 2^20 frames, 512 MiB, the 30 min stream end, the 75 s watchdog in real time, a run through `serve` of more than 60 s | A6/A7, W3 notes |
| Real Cloudflare behaviour: hibernation, eviction, `bufferedAmount`, the real rate-limit binding, close codes, a 429, Cloudflare logs for the subprotocol hash | R2, LIVE_TEST |
| Cost: DO duration per server per day, messages, the pricing page with a date. Only one 13 s run with message counts exists | R3 harness ready, short run done, long run and dashboard numbers pending (`V6_RELAY_R3_NOTES.md`); LIVE_TEST; C05 ledger |
| A second network or carrier, mobile data | LIVE_TEST |
| A device that never reads, against the real Worker (the 2 s revoke grace) | W3 |
| The preview Worker with the A3 pairing flood, wrangler-free Go harness for the 4.2 caps against a Worker | A3, R2 |
| `npm audit` on `web/relay`; independent timing analysis of the JS Noise | W2, W3, ADR 0004 |
| Flutter, Dart interop, Keychain/Keystore, the stolen-phone checklist | not built |
| A QR scanned by a camera; a non-admin page in a browser | pairlink notes |

## 7. G1 checklist

Statuses: done, partial, not started, blocked on owner. Count: **done 2, partial 6, not started 4, blocked on owner 1,
blocked on missing slices 1 (14 rows)**.

| # | Criterion (backlog section 2 and 1) | Status | Evidence | What exactly is missing |
|---|---|---|---|---|
| 1 | Gate rails: `--relay-noise` default off, Worker preview only, test payloads only | **done** | `cmd/aiagent/relay_noise_test.go`, `TestWirePairingJoinsWorldAndRelayOnlyWithTheFlag`, `LEGACY_DEVICE_QUERY` absent from `relay/wrangler.toml` | nothing, but a CHANGELOG or help text must keep saying "test only" |
| 2 | Zero open High findings | **partial** | all recorded rounds end with no open High (section 3) | P1 not run as a whole (row 4 of this file); two of eleven prompt rows not done; the verified High of the pairlink round was fixed, not accepted |
| 3 | Every finding fixed or accepted by the owner | **blocked on owner** | section 5 | the owner has accepted none in writing; no sign-off record file exists |
| 4 | Review pack P1 on A2..A7 | **partial** | rounds 1 to 7 (A2 to A5), A3 round; none for A6 (one security commit), A7 | a dedicated pack run per section 4 prompts, findings files `docs/V6_RELAY_REVIEW_<round>.md` (none exist) |
| 5 | Review pack P1 on R1 | **partial** | round 6 (agy) | prompts 6, 7, 9 on the Worker as written |
| 6 | Review pack P1 on R2 | **not started** | 31 tests, no reviewer | an agy or Codex round on `isolation.test.ts` |
| 7 | Review pack P1 on W2 | **partial** | agy neon round on W2, W3, pairlink | prompt 11 as written; Safari, Firefox; independent review |
| 8 | Review pack P1 on M2 | **blocked on missing slice** | M2 not built | M1 to M3 (Flutter) |
| 9 | Interop matrix X1 green on a clean checkout | **partial** | `scripts/relay-interop.sh` runs Go and Node clients (pair, SAS, IK, /me, /snapshot, /events, revoke) over `wrangler dev --local` + `aiagent serve --relay-noise`, green locally; CI job `relay-interop` runs those two rows; a deliberately mutated client turns it red (`V6_RELAY_X1_NOTES.md`) | the Dart row is manual (`AIAGENT_MOBILE_DIR=...`, needs the aiagentMobile checkout and Flutter; reported SKIPPED, not green, otherwise); the CI job has not run on a GitHub runner yet; M1/V3 slices are not in this repo |
| 10 | Cost note R3 with dated numbers | **partial** (harness, price table dated 2026-12-15, short run; long run pending) | LIVE_TEST has message counts from one 13 s run, no DO duration, no pricing date, no `scripts/` | R3 run on the preview Worker, dashboard numbers, pricing page date |
| 11 | ADR 0004 conditions 1 to 4 | **partial** | 1 done (`web/relay/vectors.test.mjs` in `go test ./web` and CI); 2 done (3 more key sets, 64 faults); 3 done (noble 2.4.0, `npm ci --ignore-scripts`); 4 open | condition 4: JS Noise in the review pack, an independent read (an agy round exists on W2) |
| 12 | Export-compliance questions M4 | **not started** | only the paragraph in `V6_RELAY_PHASE1.md` section 5 (`ITSAppUsesNonExemptEncryption`) | an owner-facing question list, the owner's decision; lands with M2 |
| 13 | Legal and privacy items | **partial** | metadata list in plan 4.6 and ADR 0003; `docs/APP_PRIVACY.md` covers the push relay only | privacy wording for the V6 relay (sizes, timing, deviceHash, no padding), the Keychain limit text, G3 wording "AI-assisted review, not an independent audit" in any public text |
| 14 | Owner signature recorded in aiagent Review, knowing the review was AI-assisted | **not started** | none; no review page was filed for these slices | the owner's decision after rows 2 to 13 |

Independent cryptographic review: **not done and not planned** (owner decision 2026-12-10). This is the reason the
signature at G1 must say it accepts AI-only review.

### Owner decisions still open

1. **A3 decisions 1 to 5** (`V6_RELAY_A3_NOTES.md`): (1) IK without outer header vs a retrofit of `01 03`: open. (2) Take the ticket at the first message vs at the confirm frame: open (follows the plan). (3) Who may confirm: admin only today, open. (4) Confirm window of about 5 minutes: open, the page does not warn. (5) UI for the digits: web done in the pairlink slice; **app (M2) not built**.
2. **`joinanny.com/pair` and the relay link:** on 2026-12-14 the live page's parser accepted only `c` and `u` and refused `v`, `s`, `k`, `t`, `r`. Keep the link on the aiagent's own origin (today), or give that page a parser (another repo).
3. **Signed-out browser:** may a link work for a first, signed-out browser? Today it needs a login.
4. **Production Worker (G3):** no deploy, no `joinanny.com/<customerId>` routing, no public "secure" statement. Open until the owner decides.
5. **Keep W-B?** ADR 0004 accepted W-B with four conditions and no raw-key fallback; W-A is not kept. Whether W-B stays depends on condition 4 and on the browsers of section 6; the owner has not re-confirmed after W2 and W3.
6. **A8, A9 and the R2 limits** (section 5): fix, or accept in writing.
7. **A7 follow-ups:** a separate code for lifetime end (`E_EXPIRED`), a missing PONG ending the session, 512 MiB per direction or both (`V6_RELAY_A6_A7_NOTES.md`, questions 1 to 4): not answered in any note.
8. **D3:** Android internal builds during the iOS freeze. M2 and M3 need a new app build, so G4 applies.
9. **Withdrawing the Phase 1 pause** was done (2026-12-14); no new pause or scope change is recorded.

## 8. Contradictions between the documents and the code or each other

| # | Where | What does not match | Status |
|---|---|---|---|
| C1 | `V6_RELAY_T1_NOTES.md` "How to run" and the CI comment ("the e2e tests must run, or fail") vs `.github/workflows/ci.yml` line 96 | the `relay-e2e` job runs `go test -run 'E2E' ./internal/relayclient`, which matches only `TestE2EEchoThroughRelay` and `TestE2ENoiseSnapshotThroughRelay`. `TestPairOverRealWorker`, `TestSSEOverRealWorker`, `TestRevokeOverRealWorker` and `TestBridgeOverRealWorker` do not contain "E2E", so with no wrangler in the other jobs they skip, and the job that has wrangler does not select them. I ran them locally with `AIAGENT_REQUIRE_WRANGLER=1` and they pass; CI is the gap. `TestCIRequiresWrangler` only checks the `E2E` line | **Resolved** (branch `fix/relay-ci-flaky-docs`): the job runs `-run 'RealWorker|E2E'` with `AIAGENT_REQUIRE_WRANGLER=1`; `TestCIRequiresWrangler` now checks that the pattern selects every untagged `e2e_*_test.go` test. Not yet run on GitHub. `TestE2EEchoThroughRelay` carries the build tag `relaye2e` and needs `RELAY_E2E_URL`, so it never ran in CI either way |
| C2 | `V6_RELAY_PAIRLINK_NOTES.md` "NOT verified" ("No review round (Codex, agy) ran on this slice") vs its own "Review findings and fixes" and commit 24c2f71 | an agy neon round did run (verified High 1, Medium 3, Low 4) | **Resolved**: the "NOT verified" bullet of `V6_RELAY_PAIRLINK_NOTES.md` now names the agy neon round (a96c996, fixed in 24c2f71) |
| C3 | `V6_RELAY_W3_NOTES.md` "NOT verified" ("one AI-assisted review of W2 exists, none of W3") vs its own "Review findings and fixes (round 1)" | an agy neon round on W3 did run | **Resolved**: `V6_RELAY_W3_NOTES.md` now names the agy neon round 1 (fixes in f78a710) |
| C4 | `V6_RELAY_W2_NOTES.md` "NOT verified" (condition 2 "not done") vs the same file's round 1 table, ADR 0004 status and `V6_VECTORS.md` | condition 2 is done (3 further sets, 64 faults); the stale text was not removed | **Resolved**: `V6_RELAY_W2_NOTES.md` now says condition 2 was done in the review round; condition 4 stays open |
| C5 | `V6_RELAY_PHASE1_BACKLOG.md` rows A3 ("review pack not run yet") and V2 ("68/68") | A3 had an agy round; the harness now replays 149 results. Rows T1, V1, A2, A4, A5, R1 carry no "done" mark although they are built; row R2 has an extra table cell; "23 slices" does not match the 24 rows (with W2b) plus A8 | **Resolved**: rows A3 and V2 corrected (A3: agy round, 020da67; V2: 149/149); T1, V1, A2, A4, A5, R1 and R2 carry done marks with the merge commits; R2 has 7 cells; the total reads 24 slices (S x 8, M x 12, L x 4; A8 apart) |
| C6 | `V6_RELAY_T1_NOTES.md` "Known gaps" (no pairing, no revocation wiring, no mux, GET only one path) | stale: A2 to A7 later added these. Not marked superseded | **Resolved**: `V6_RELAY_T1_NOTES.md` "Known gaps" now says which gaps A2 to A5 closed |
| C7 | `V6_RELAY_A3_NOTES.md` "No UI", "QR/link layout is not changed", "newest offer only" | superseded by the pairlink slice; the doc says so inline, so this is only a reader trap | Open, unchanged: a reader trap only, the doc says so inline |
| C8 | `V6_RELAY_LIVE_TEST.md` "Worker version `5a037612...`... deployed from main d69fbc3" | self-declared as told by the owner; the test cannot read the version. Everything after d69fbc3 is untested live | Open, unchanged: only the owner can say what is deployed |
| C9 | A5 notes "Round 7 (AI-assisted review...)" | the reviewer is not named, unlike every other round | **Resolved** as far as the record allows: the heading in `V6_RELAY_A5_NOTES.md` now says "reviewer not recorded"; neither the notes nor commit a09a5cf name it |

I found no case where a documented test name does not exist in the code for the names I searched (the browser tests,
`TestCIRequiresWrangler`, the real-Worker tests, `TestPlanErrorCodeTableMatchesTheCode`, `TestXcheck_JSSessionStopsAtTheFrameLimit`,
`TestGenerateVectors`, `TestVectors`, `TestReviewPLSignOutWithDialogOpenEndsTheLink`). I did not grep every one of the roughly
150 names quoted in section 3.

## 9. How to re-run every test

All commands are from the repo root unless a `cd` is shown. I ran the ones marked "ran" on 2026-12-15 in a worktree of f6fb0de,
with `relay/node_modules` and `web/relay/node_modules` symlinked to the main checkout's installs.

| What | Command | Result today |
|---|---|---|
| Worker unit tests (vitest, workerd) | `cd relay && npm ci && npm test` | ran 2026-12-15 after the flake fix: **160 of 160 pass**, 3 runs on the loaded machine without stress, 10 consecutive runs with `yes > /dev/null` x4 running beside them (the earlier 4 runs had 1 to 3 failures; cause: the flood tests waited 3 s and the default test and `expect.poll` bounds were 5 s and 1 s, while about 2000 frames take 6 to 8 s on a loaded machine, measured; two tests with `until: now + 1` could miss their own window; fixed in the tests, no `relay/src` change). No idle-machine run was possible: the machine's load average was 25 to 45 throughout |
| Worker type check | `cd relay && npm run typecheck` | not run |
| JS relay client (V2 vectors, client, SSE, pairlink, bundle currency) | `cd web/relay && npm ci --ignore-scripts && npm test` | ran: **145 tests, 145 pass** |
| JS client under `go test`, the JS to Go Noise cross-check | `go test -count=1 ./web ./internal/relaycrypto` | `./web` ran, ok (13 s); `./internal/relaycrypto` ran inside the next row |
| Go relay packages with the race detector | `go test -race -count=1 ./internal/relay*` (the glob matches `relayclient`, `relaycrypto`, `relaymux`) | ran: all three ok (37 s, 26 s, 7 s) |
| Real-Worker tests, no skip allowed | `AIAGENT_REQUIRE_WRANGLER=1 go test -count=1 -run 'RealWorker\|E2E' -v ./internal/relayclient` | ran: `TestPairOverRealWorker`, `TestSSEOverRealWorker`, `TestRevokeOverRealWorker`, `TestBridgeOverRealWorker`, `TestE2ENoiseSnapshotThroughRelay` pass |
| Everything with no skip allowed | `AIAGENT_REQUIRE_WRANGLER=1 go test -count=1 ./...` | ran 2026-12-15 on branch `fix/relay-ci-flaky-docs`: every package ok (`internal/world` 183 s, `internal/relayclient` 29 s), exit 0; `relay/node_modules` and `web/relay/node_modules` were real installs (`npm ci`) in the worktree |
| Vectors regenerate byte for byte (CI check) | `go test ./internal/relaycrypto -run TestVectors`; to rewrite: `-run TestGenerateVectors -update` | in the `relaycrypto` run above |
| Mux decoder fuzz, 60 s | `go test -fuzz=FuzzDecodeFrame -fuzztime=60s -run '^$' ./internal/relaymux` | not run today |
| Browser tests (headless Chrome, `wrangler dev --local`; not in CI) | `go test -tags browser -run InBrowser ./internal/relayclient` runs `TestRelayTestClientInBrowser` (W2) and `TestPairLinkInBrowser` (pairlink); `-run EventsInBrowser` runs `TestRelayEventsInBrowser` (W3); `-run TestSSEMatchesChromeEventSource` (Chrome differential, 62 streams); `-run TestReviewPLSignOutWithDialogOpenEndsTheLink` | **not run today** (need Chrome; the last runs are those recorded in the verification files: W2 17.8 s PASS, W3 40.3 s PASS). Screenshots: `RELAY_W2_SHOTS=<dir>`, `RELAY_W3_SHOTS=<dir>`, `RELAY_PAIRLINK_SHOTS=<dir>` |
| Live smoke test of the preview Worker (the owner runs it; touches Cloudflare) | `AIAGENT_RELAY_LIVE_URL=wss://aiagent-relay-v0.hotkhwan.workers.dev go test -race -run TestLive -v ./internal/relayclient` | not run; opens 11 rate-limited connections, wait 60 s between runs |
| Mutation checks for the JS Noise | `web/relay/xcheck/mutate.sh` | exists, not run today |
| CI | `.github/workflows/ci.yml` jobs `build`, `macos`, `relay-e2e`, `release-targets`, `security` | read only; the YAML parses (Ruby `YAML.load_file`), `TestCIRequiresWrangler` checks the `relay-e2e` job. The workflow was **not run on GitHub** (no push from here). `relay-e2e` runs: Worker `npm ci` and `npm test`, `go test -race -count=1 -run 'RealWorker\|E2E' -v ./internal/relayclient` with `AIAGENT_REQUIRE_WRANGLER=1`, `web/relay` `npm ci --ignore-scripts` and `npm test`, and `go test ./web ./internal/relaycrypto`. The `-tags browser` tests are not in CI (they need headless Chrome). No `Makefile` exists in the repo |

Every command above was checked against `.github/workflows/ci.yml`, `relay/package.json`, `web/relay/package.json`, the
test sources and `docs/V6_VECTORS.md`; test names were found by grep in `internal/` and `web/`.

## 10. What this file could not verify

- Whether `relay` `npm test` passes on an idle machine (the machine was never idle); the flake cause is established by measurement under load (section 9), not by a profile of the Durable Object.
- The browser, live-Worker and fuzz runs of today (not run).
- Every one of the older Codex and agy test names (copied, not re-run); the fix status of the round 6 Lows; the agy findings of round 1 that the PM did not triage.
- Anything about Cloudflare billing, real limits or logs.
- Whether main's `web/relay/relay-client.js` bundle equals a clean `npm ci` build (the W2 verifier recorded identical on 2026-12-12; the repo test `link-bundle.test.mjs` passed today inside the 145).

AI-assisted review, not an independent cryptographic audit.
