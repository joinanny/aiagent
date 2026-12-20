# V6 relay: AI-assisted re-review (round 3) of the round 2 fixes

AI-assisted review, not an independent cryptographic audit. Scope: `git diff 6f8a508..HEAD` (d9d9c6b, 82c85ce) on branch fix/relay-review-round2. Product code and tests untouched. Reviewer ran on a scratch copy (/tmp/r3rev, no .git, no node_modules).

Reviewer: Codex CLI v0.172.0, model `gpt-6-astra`, reasoning effort medium, sandbox workspace-write, `--skip-git-repo-check`, `</dev/null`, exit 0, no quota/login error. agy not used. Raw: R3_codex.raw.txt. Codex tests (copy to the named package to run): R3_codex_review_t1_test.go.txt (internal/relayclient), R3_codex_review_a2_test.go.txt (internal/relaymux).

Verdict (Codex): changes required, but nothing High. Mux fixes (A2-01..06, tombstones) hold; R2-2 is incomplete across the relay boundary. I re-ran the three TestR3* tests in the scratch copy with `go test -race`: all 3 FAIL as claimed.

| id | sev | claim | reproducible | triage |
|---|---|---|---|---|
| R3-1 | Medium (conditional on id reuse) | Waiting before installing the local replacement does not protect a replacement already installed at the relay: the old teardown's `sendClose` is id-only (client.go:445) and the Worker closes every socket tagged `c<conn>` (relay/src/room.ts:195-196), so it can close the relay-side replacement | yes: `TestR3OldCloseCannotCloseRelaySideReplacement` FAILS (confirmed by me) | valid by reading room.ts; Worker allocates ids monotonically so reuse is rare; wrangler not run. Proposal: generation-aware close or no id reuse per server connection |
| R3-2 | Medium (conditional on a blocking Closed callback) | `open()` first calls synchronous `drop()` (client.go:379); a `Closed` that never returns is not interruptible, and a worker stuck there blocks `wg.Wait()` so the session cannot reconnect. Pre-existing dependency, not worsened by the fix; the new wait itself exits on ctx.Done | yes: `TestR3CanceledOpenDoesNotWaitForClosedCallback` FAILS (confirmed) | valid, conditional; the supplied NoiseHandler.Closed does not block. Proposal: document a bounded, cancellable Closed contract |
| R3-3 | Low (theoretical) | uint64 generation wraps to 0 and an absent `pending[id]` also reads 0, so a closed handshake can install at wrap | yes: `TestR3GenerationWrapCannotResurrectClosedHandshake` FAILS with gen seeded at MaxUint64 (confirmed) | not reachable in practice; cheap fix: check map membership too |
| R3-4 | Low (CI hardening) | relay-e2e uses mutable action tags (@v5/@v6) and checkout persists the token while running PR-controlled `npm ci`/`npm test`/go test. Workflow has `permissions: contents: read` (ci.yml:11), no secret injected in this job | static checks | no exposure found. Proposal: pin SHAs, `persist-credentials: false` |
| R3-5 | Low (test quality) | Tests that survive mutation: CI test with e2e step replaced by echo; A2-02 test with `upCanceled` removed; A2-04 with the WriteHeaders cap removed; receive-memory test with window/admission checks removed. `TestDropConnReusedIDRace` polls without a deadline | yes by Codex mutation run (17 mutations; not re-run by me) | valid; add targeted assertions |

Answers: (1) no mutex deadlock or lock-order inversion with the read loop; a wait on `closing[id]` exits on session cancel; the read loop is delayed while waiting (see R3-2). (2) see R3-3. (3) A2-02 follows the notes: END then CANCEL keeps the response, upload writes return ErrCanceledByPeer; CANCEL before END discards the response; plan 4.3/4.5 do not state the post-END exception, add it. (4) skipped ids never evicted (cumulative cap 256, a larger jump fails the session), so none becomes replayable; tomb at most 256, tombQ at most 2*256+16; a tombstone evicted only loses late-DATA tolerance. The 512 KiB bound covers unread payload only. (5) see R3-4. (6) most new tests fail without the fix (R3-5 lists exceptions).

Full mux and crypto suites passed with -race inside Codex.

## What was NOT verified
- Wrangler e2e and `TestDial*` did not run inside Codex (no socket bind); R3-1 relay behaviour was checked by reading room.ts only.
- Dart/web interop not reviewed.
- Codex's 17 mutation results are its own word (I re-ran only the three TestR3 failures).
- Not a cryptographic audit.

## Fix round (branch fix/relay-review-round3)

R3-1..R3-4 fixed test-first (see the review filed with `aiagent review`). R3-5, mutants that survived Codex's run, and the test that now kills each (mutant re-run here, red, then restored):

| surviving mutant | now killed by |
|---|---|
| CI e2e step replaced by `echo skipped` | `TestCIRequiresWrangler` checks the `relay-e2e` job for `npm ci`, `npm test` and the E2E `go test` line |
| `upCanceled` never set (A2-02) | `TestA202WriteAfterEarlyResponseReportsCancellation` |
| WriteHeaders cap removed (A2-04) | `TestA204LoweredFrameBodyRejectsHandlerHeaders` |
| stream receive bound removed | `TestReceiveMemoryBoundDerivedFromLimits` now sends one byte past a full window (E_FLOW) |
| stream admission bound removed | same test now opens one stream too many (E_LIMIT); other tests already killed both |
| `TestDropConnReusedIDRace` polled forever | now has a 3 s deadline |

AI-assisted review, not an independent cryptographic audit
