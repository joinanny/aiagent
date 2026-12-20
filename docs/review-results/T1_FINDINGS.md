# V6 relay slice T1: AI-assisted review findings

AI-assisted review, not an independent cryptographic audit. Branch `feat/relay-noise-t1`, commit 4fcff9f.
Nothing was fixed. Reviewers ran in scratch copies under /tmp (git archive of 4fcff9f); the product tree was not touched.
Triage was done by the PM-side agent (reading file:line, and re-running the Codex tests).

## Codex (OpenAI Codex CLI v0.172.0, model `gpt-6-astra`, sandbox workspace-write, scratch copy)

Given: the prompt in docs/review-requests/V6_RELAY_T1_codex.md, the diff, the notes, the repo copy.
Run 1 was stopped by the account's content filter ("flagged for possible cybersecurity risk", mid-run, the test file it wrote did not compile, no report). One retry (the allowed one) with the same scope reworded as a defensive review of our own code succeeded. Raw: T1_codex.raw.txt. Its test file: T1_codex_review_t1_test.go.txt (copy into internal/relayclient/ as review_t1_test.go to re-run: `go test -race -run TestReview ./internal/relayclient`).
Verdict: 2 Medium, 1 Low, 1 Info; many checks clean. The full socket-based run was not possible in its sandbox (bind not permitted), so Codex did not run the E2E/wrangler test.

| id | sev | claim | reproducible | triage |
|---|---|---|---|---|
| C1 | Med | A handshake that finishes after `Closed(connId)` installs a session anyway (resurrects the connection) or overwrites a reused connId's session without closing it. noisehandler.go:106-116 | yes: `TestReviewCloseDuringHandshake` FAILS (re-run by PM: "closed handshake returned 48-byte reply"; "late handshake resurrected/overwrote") | valid. Code read: `handshake` takes no lock across `AcceptReconnect`, then `h.conns[connID]=sess` with no closed/generation check. Needs the relay to send close/reuse during an in-flight handshake, so only a relay-side actor; the session is useless to it (no device ephemeral) but leaks state and can break the reused connId |
| C2 | Med | An old worker's error path calls `drop(id)` and removes the replacement connection that reused the id. client.go:450 and :394 | yes: `TestReviewOldWorkerCannotDropReusedID` FAILS (PM re-run) | valid. `drop` deletes `s.conns[id]` without checking it is still the same `connState`. Fix: compare pointer/generation |
| C3 | Low | Duplicate token headers: identical JSON keys take the last; differently cased duplicate keys give 200 or 401 from map iteration order for the same input. noisehandler.go:132,142-146 | yes: `TestReviewDuplicateTokenHeaders` FAILS (200 x221, 401 x35 of 256) | valid but Low: a correct token is still required, no tokenless bypass; non-deterministic though. Fix: reject duplicates after case folding |
| C4 | Info | 4096 junk messages flush the M1 replay memory; a replayed M1 then costs a full handshake and returns a new M2. noisehandler.go:98-106 | yes (test passes, demonstrating behaviour) | valid as a design note; captured ciphertext still fails (fresh ephemeral). The "replay" test name overstates: replay protection is cost-limiting only. Same as A1 |

Clean checks reported: no answer before handshake / after failed Open / after Closed; reflection; concurrent Serve nonce use; empty token fails closed; AllowDevice length, clone and Revoke; prologue/serverId binding; no secret logging.

## agy (Antigravity CLI, `agy`; it did not print its model/version)

Given: run 1 `--mode plan` with file access: it read files for ~minutes and ended with no report. Run 2 `--mode accept-edits`: "a tool required the command permission that headless mode cannot prompt for, auto-denied" (no output). Run 3 (fallback as instructed): `--mode plan`, prompt + full diff + T1 notes inline, no tools. Its report says every command, test and mutation is "not run": it is a pure reading review, so nothing is "reproduced" by agy. Raw: T1_agy.raw.txt (includes a proposed adversarial relay test, not compiled or run).
It did not read relay/src/*.ts or relay/test (not in the diff), except where noted in its text; the Worker part is weaker.
Verdict: 5 Medium, 2 Low, 1 Info.

| id | sev | claim | reproducible | triage |
|---|---|---|---|---|
| A1 | Med | Junk frames flush `seen`; replayed M1 gets a second session and M2 (seen is filled before AcceptReconnect authenticates). noisehandler.go:88-107 | yes, via Codex's `TestReviewReplayCostAndEviction` (passes = behaviour exists). agy "not run" | valid; severity lowered to Low/Info (no usable session for the replayer). Fix: insert into `seen` only after AcceptReconnect succeeds; plus per-peer throttling |
| A2 | Med | `Closed` during handshake leaks the session and breaks connId reuse | yes, same as C1 (Codex test) | valid (duplicate of C1). The agy "teardown loop never notifies" point is plausible, not tested |
| A3 | Med | "Relay sees only ciphertext" recorder wraps only the post-dial Conn: dial URL/headers, close reasons, read errors are not recorded; Text frames are not counted; grep list is a blacklist. testdevice_test.go:27-86, e2e_noise_test.go:227 | not run by agy. PM read: recorder.note is only called from recConn after dial, URL/headers never recorded: confirmed | valid test-quality finding, not a product bug; severity Low-Med. Fix: record URL/headers/close reason, fail on unexpected Text frames |
| A4 | Med | Oversize tests survive removal of the guards (zero bytes fail AEAD anyway; write error discarded; `maxRequestJSON` untested). e2e_noise_test.go:344-362, noisehandler_test.go:156 | not run (mutation analysis only). PM read: frames are `make([]byte, N)` zeros, so the claim is logically sound | valid (needs mutation run to be certain). Fix: seal a real oversized frame; test 8 KiB JSON |
| A5 | Med | `startWorker` calls `t.Skip` when wrangler.toml changes shape or the Worker crashes at start-up, so CI can go green silently. e2e_noise_test.go:59-63, 95-106 | PM read: confirmed (Skip at lines 62, 98, 106) | valid; Low-Med. Skip only for missing node/wrangler; Fatal otherwise |
| A6 | Low | After the connection is closed, `expectNoReply` is vacuous (returns nil on any read error/timeout); M1 re-sent on the live conn is not a handshake replay path; wrong-key and two-serverId tests survive removing M2 authentication / the serverId prologue because keys differ anyway. e2e_noise_test.go:268-309,335-394 | PM read of testdevice_test.go:191-203 and e2e_noise_test.go:305-309,335: vacuity confirmed; mutation survival not run | valid (tests prove less than they claim) |
| A7 | Low | `NoiseHandler.conns` grows without cap if the relay never sends `closed`; `order` slice re-allocated | not run | plausible, low risk; relay already limits connections (maxOpenConns in client.go). Needs owner decision whether a cap is wanted |
| A8 | Low | Worker TOFU: `serverKeyHash` is bound on first connect (relay/src/room.ts:115-116), so a party who knows a serverId can pre-claim it (availability DoS); no test with real rate limit 20/min; `"device"` in open is not bound to the M1 key | PM read room.ts:115-116: TOFU confirmed. Rest not run | needs owner decision (known design for Phase 1? serverId is derived from the server key, so the squat needs the id only) |
| A9 | Info | Metadata visible to the relay/Worker: deviceHash in URL, frame sizes (200 = 70 B, 401 = 30 B), timing; no padding | not run | valid Info; accepted-in-design question, owner decision on padding |

agy's relay attack matrix (duplicate, drop, reorder, truncate, replay, connId swap, M1 to other serverId) concluded that no response is ever produced twice and the affected session closes; this is by reasoning only, the test it proposed was not compiled or run.

## Summary

- Real, reproduced defects: C1 and C2 (Medium, connId lifecycle races), C3 (Low, header ambiguity).
- Test-quality gaps (valid by reading): A3, A4, A5, A6.
- Design notes for the owner: A1/C4 (replay memory only throttles), A7, A8, A9.
- Neither reviewer found a way to answer without a handshake, a tokenless 200, reflection, a doubled nonce, or a wrong-server handshake. No secret logging.
- Proposed fixes (not applied): per-connection generation in `NoiseHandler`/`session.drop` (C1, C2); reject duplicate headers (C3); insert M1 hash only after AcceptReconnect succeeds (A1); stronger tests and Fatal instead of Skip (A3-A6).
- Not done: Codex could not run the wrangler E2E (sandbox); agy ran nothing. The E2E run and agy's mutations remain unverified.

AI-assisted review, not an independent cryptographic audit
