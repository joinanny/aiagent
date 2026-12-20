# V6 relay: AI-assisted re-review (round 4) of the round 3 fixes

AI-assisted review, not an independent cryptographic audit. Scope: `git diff 1be96db..HEAD` (3689806; b48524d only added docs) on branch fix/relay-review-round3. Product code and tests untouched; reviewer worked in the scratch copy /tmp/r4rev (no .git).

Reviewer: Codex CLI v0.172.0, model `gpt-6-astra` (GPT-6 based, serving variant not exposed), effort medium, sandbox workspace-write, exit 0. An earlier attempt hit the usage limit (R4_codex_quota_error.raw.txt); this run is the rerun after the reset. agy not used. Raw: R4_codex.raw.txt. Test copy: R4_codex_review_test.go.txt (copy to internal/relayclient/review_r4_test.go).

Verdict (Codex): changes recommended, no High. I re-ran the three TestReviewR4* tests in the scratch copy with `go test -race -count=1`: all 3 FAIL as claimed, no race reports.

| id | sev | claim | reproducible | triage |
|---|---|---|---|---|
| R4-1 | Medium (conditional) | After the 5 s teardown timeout, a late `Closed(old id)` deletes by id (noisehandler.go:170) and closes the replacement's Noise session | yes: TestReviewR4LateClosedDeletesReplacement ("replacement is unusable: session closed") | confirms the documented R2-2 weakening; needs a Closed callback hung >5 s (the test delays it artificially, normal cleanup does not stall). Fix: carry connection identity (gen) into handler cleanup |
| R4-2 | Low | Go treats present `gen:null`/`gen:0` as absent: echo `closed` drops by id, Noise `open` emits id-only close instead of ignoring the message (client.go:403) | yes: TestReviewR4MalformedGenerationIgnored (4 subtests) | valid; only the authenticated server in the same room can send these, no device route |
| R4-3 | Low | HungCallbacks() counts abandoned batches, not callbacks (3 hung callbacks report 1; client.go:546) | yes: TestReviewR4HungCallbacksCountsCallbacks | valid, metric/doc only |
| R4-4 | Low (test quality) | TestReceiveMemoryBoundDerivedFromLimits (conn_test.go:938) defers Unlock and unlocks manually, so a failing assertion panics "unlock of unlocked mutex" | yes (mutants admission-bound, receive-bound) | mutants are killed, but the failure report is defective |

Answers: (1) gen is chosen only by the Worker per room; devices cannot supply it; repeats after 2^32-1 allocations but matching needs conn id and gen; no cross-tenant path found; a replayed valid open from the authenticated server is accepted (no control-message replay filter), the id-only close is not enforced echo-only on the Worker. (2) the 17th hung callback is skipped and logged (no block, no panic); each abandoned call can keep a waiter goroutine, so 16 is not a total goroutine bound; late Closed does not touch replay memory directly. (3) mux, crypto and vector tests and all socket-free relayclient tests pass under -race. (4) existing Worker hardening tests could not run (EPERM); 32 pure proto tests plus a new local-double routing test pass, and removing the generation comparison or validation makes them fail. (5) 12 pins, all full 40-hex, consistent tags (checkout v5, setup-go v6, setup-node v5, gitleaks v2), persist-credentials false everywhere. R3-5 mutants (skipped CI e2e, upload-cancel flag, header cap, receive bound, admission bound) all fail the suite.

NOT verified: wrangler/Cloudflare e2e (sockets blocked, so echo e2e and 5 socket-dependent client tests did not run), Dart/web interop, crypto audit, existence of the SHAs online.
