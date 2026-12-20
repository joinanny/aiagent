# V6 relay: AI-assisted review, round 2 (T1 fixes) and V1+A2 (mux, vectors v2)

AI-assisted review, not an independent cryptographic audit. Nothing was fixed; product code and tests are untouched. Both reviewers ran on a scratch copy (/tmp/r2rev, rsync of main 3fff32b without .git and node_modules). Triage and verification were done by reading file:line and re-running the Codex tests in a second scratch copy (/tmp/r2v) with `go test -race`.

Reviewer: Codex CLI v0.172.0, model `gpt-6-astra` (reasoning effort medium), sandbox workspace-write, `--skip-git-repo-check`, `</dev/null`. The earlier quota limit had expired: both runs completed (exit 0). agy was not needed and not used. Prompts: docs/review-requests/V6_RELAY_T1_codex.md and V6_RELAY_A2_codex.md, reworded as "defensive review of our own open-source Go code ... failing test, no exploits" (no content-filter stop this time). Raw: R2_A_codex.raw.txt, R2_B_codex.raw.txt. Codex's test files: R2_A_codex_review_t1_test.go.txt (copy to internal/relayclient/review_t1_test.go) and R2_B_codex_review_a2_test.go.txt (copy to internal/relaymux/review_a2_test.go).

Note on item numbers: the owner's "#2" (connection credit on receipt, stream credit on read) is item **4** in the [proposal] list of V6_RELAY_A2_NOTES.md; item 1 is the 6 vs 7 header. Both were examined.

## A. T1 fixes (4fcff9f..cfdbc13), round 2, Codex

Given: round 1 findings, the T1 prompt, the full scratch copy. Verdict by Codex: changes required (2 Medium, 1 Low). C3, C4, A3, A4, A6 verified fixed by mutation (removing the fix makes the regression test fail). C1 and C2 only partly fixed.

| id | sev | claim | reproducible | my triage |
|---|---|---|---|---|
| R2-1 | Med | Handshake generation marker `mark := new(struct{})` (noisehandler.go:97, compare at :130): pointers to distinct zero-size values may compare equal in Go, so an old handshake that finishes while a replacement is pending installs its session and consumes the replacement's marker; the legitimate reconnect fails | yes: `TestReviewOverlappingHandshakeGenerations` FAILS in my re-run ("old generation returned 48 bytes", "replacement rejected: connection closed during handshake") | valid. Needs the relay to close and reuse a connId mid-handshake. Fix proposal: monotonically increasing generation counter (or non-zero-size marker) |
| R2-2 | Med | `dropConn` (client.go:409-416) releases the lock, then calls `notifyClosed` and `sendClose` for the OLD connection; a replacement installed in that window gets its Noise session closed and a stale relay close sent | yes: `TestReviewDelayedDropCannotCloseReplacement` FAILS (3 errors: session removed, "session closed", stale close sent). The test pauses the callback to force the window | valid, narrow window, same relay-side trigger as C2. Fix proposal: carry the generation through Closed/sendClose, or do the teardown under the lock |
| R2-3 | Low | A5 still open: startup failure of the Worker only fails when AIAGENT_REQUIRE_WRANGLER=1, and .github/workflows/ci.yml never sets it nor runs wrangler | yes: `TestReviewStartupFailureMustNotSkip` FAILS (it asserts the default environment skips) | valid but it is the documented design (opt-in env var). Owner decision: add a CI job with the variable, or accept |

Clean (Codex, by test or reading): C3 duplicate token rejected, C4 junk cannot flush the FIFO (4097 handshakes keep exactly 4096 entries, no pending/conns left), no new deadlock or lost wakeup, no secret logging, no answer before handshake, reflection/replay rejected, AllowDevice clone/Revoke. Not run: `TestDialSendsHeaderPathAndAllow` panics in the Codex sandbox (bind not permitted), and wrangler e2e.

## B. V1 + A2 (103b374, c857d5e), Codex

Given: the A2 prompt (checklist 1-10), the notes, plus my request to examine proposal items 4 and 1. Verdict: changes needed (1 High claimed, 3 Medium, 1 Low, 1 Info). `go test -race` for relaymux and relaycrypto passed before its tests; `go test -fuzz=FuzzDecodeFrame -fuzztime=30s` passed (8,357,260 executions); its own stateful `FuzzReviewA2Conn` (113,348 runs, 10 s) found nothing. Vectors reproduce.

| id | sev (Codex) | claim | reproducible | my triage |
|---|---|---|---|---|
| A2-01 | High | Handler `Reset` (stream.go:107) enqueues with `peerTriggered=false`, so it bypasses `MaxQueue` (conn.go:298) and frees the admission slot at once; a peer sending requests while not draining responses grows `outq` | yes: `TestReviewA2QueueBoundOnHandlerErrors` FAILS ("queue grew to 15 frames with MaxQueue=4") | valid. I rate it Medium in practice: each frame is a few bytes, the peer is an authenticated device and the relay budget (256 frames/10 s) throttles it, but it is still an unbounded queue and breaks the stated bound. Fix proposal: count handler-triggered ERROR/END/CANCEL against a reserved cap, or fail closed past a hard limit |
| A2-02 | Med | Handler returns before the upload ends: END then CANCEL is sent, and the client's CANCEL handling clears the finished response (conn.go:667, stream.go:79) | yes: `TestReviewA2EarlyResponseSurvivesRequestCancellation` FAILS (body empty, "stream canceled by peer") | valid: an early error response (e.g. 4xx while a body is uploading) is lost. Fix: directional cancel or keep response data |
| A2-03 | Med | `Read` of a finished stream calls `touchLocked` (stream.go:186) and restarts the idle timer, pinning Stream and Conn for 5 min | yes: `TestReviewA2FinishedReadDoesNotRestartIdleTimer` FAILS | valid, but Low in impact (bounded, 5 min, per read of a finished stream). Fix: no touch on terminal streams |
| A2-04 | Med | Open/WriteHeaders check only MaxHeaderBytes, so with a lowered MaxFrameBody a HEADERS larger than the peer's frame cap is sent (conn.go:697, stream.go:215) | yes: `TestReviewA2LoweredFrameBodyRejectsLocalHeaders` FAILS (9-byte HEADERS, cap 8) | valid but only for non-default limits; defaults 65000 vs 8 KiB. Low in practice |
| A2-05 | Low | Server treats every odd id below maxID as opened: CANCEL/ERROR/WINDOW_UPDATE for a never-opened lower id is accepted, but the notes (error table) say never-opened id is E_PROTO (conn.go:474) | yes: `TestReviewA2NeverOpenedLowerID` FAILS (3 subtests) | valid doc/code mismatch; no stream revival. Owner decision: document skipped ids as closed or track them |
| A2-06 | Info | docs/V6_RELAY_PHASE1.md:139 still says "7-byte mux header"; code, vectors and notes use 6 | yes: `TestReviewA2PlanHeaderLengthMatchesCodec` FAILS | valid, doc only; I confirmed the line. Max wire size 65,024 (2+6+65000+16). Proposal item 1 stands: fix the plan prose |

Proposal item 4 (credit on receipt vs on read): Codex found NO deadlock, starvation, credit leak or double count (`FourSlowReadersLeaveConnectionCredit` passes: four unread 64 KiB streams, a fifth still progresses). With the plan's variant, four unread streams would fill the whole 256 KiB window and block every stream (connection-wide stall, not a permanent deadlock). My own reading of conn.go:525-541 and stream.go:176-185 agrees: stream buffering is capped by the stream window, credit batches at half a window, so a sender can always send at least half a window. Caveat from Codex, which I accept: "memory stays at most 8 x 64 KiB" covers unread payload only, not chunk metadata, queues and retired objects (see A2-01, A2-03). Recommendation: keep the proposal, soften that sentence in the notes.

Mutation check (checklist 10): 4 of 5 mutated tests failed as they should; `TestTombstonesAreBounded` SURVIVED the removal of tombQ compaction (test-quality gap: it checks eviction, not `dropTombLocked`). Codex's `TestReviewA2TombQueueCompactsAfterDrops` kills that mutant (not independently re-run by me beyond reading).

Clean: window arithmetic, id reuse and wrap, interleaving, cancel races, error mapping and no echo, downgrade/empty AD, nonce (a failed OpenAD blocks later SealAD), concurrent writes stay contiguous.

## What was NOT verified

- Wrangler e2e (Worker plus Go client) did not run inside Codex (no socket bind); I did not run it either.
- Dart/web interop of vectors v2 and the mux framing: not reviewed.
- Codex mutation results beyond those I re-ran are Codex's word; my re-runs covered every failing test above (all 9 + 3 subtests failed as claimed under -race).
- Not a cryptographic audit; the Noise construction itself was not analysed.

## Recommended fixes (proposals only, none applied)

1. R2-1: generation counter in NoiseHandler. R2-2: pass the generation through Closed/sendClose. Add overlapping-handshake and delayed-drop tests (Codex's are ready).
2. A2-01: bound every enqueue path, reserve capacity for terminal control frames. A2-02: keep the finished response on upload cancel. A2-03, A2-04, A2-05: small fixes or doc change. A2-06: fix the plan prose.
3. Test gaps: tombQ compaction test; CI job that sets AIAGENT_REQUIRE_WRANGLER=1 (R2-3).

AI-assisted review, not an independent cryptographic audit
