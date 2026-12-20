# V6 relay: AI-assisted review (round 5, agy) of the round 4 fixes

AI-assisted review, not an independent cryptographic audit. Scope: `git diff 69ef8c9..HEAD -- internal/relayclient internal/relaycrypto internal/relaymux relay/` (commit b852900, branch fix/relay-review-round4). Product code and tests untouched; agy worked in the scratch copy /tmp/r5rev (own throwaway git repo, plus R5_DIFF.patch), my verification in /tmp/r5chk.

Reviewer: agy, model reported on its first line as `Gemini 4 Neon (High)` (flag `--model gemini-4-neon-high`). Raw: R5_agy.raw.txt. Demonstrating test: R5_review_test.go.txt (copy to internal/relayclient/review_r5_test.go).

How it was run (no secrets): `cd /tmp/r5rev && timeout 1500 agy --model gemini-4-neon-high --mode accept-edits --settings '{"permissions":{"allow":["read_file(/tmp/r5rev)","read_file(/tmp/r5rev/*)","command(go test)","command(go vet)","command(go build)","command(git diff)","command(git log)","command(cat)","command(grep)","command(sed -n)","command(ls)"]}}' -p="<prompt>" </dev/null`. Notes: `-p "<prompt>"` with a later flag fails (-p swallows --model), so `-p=` is needed. Attempt 1 was auto-denied ("a tool required the command permission"); attempt 2 added "one simple command, no pipes/cd/&&" to the prompt and worked (about 14 min). No --dangerously-skip-permissions, no network.

Verdict (agy): R4-1 fixed with a residual leak, R4-2 fixed except duplicate/case-folded keys, R4-3 fixed, R4-4 fixed. My verification agrees on all four fixes (see below). No High.

| id | sev | claim | reproducible | triage |
|---|---|---|---|---|
| R5-1 | Medium (pre-existing, not a regression) | A worker already inside ServeGen when `closed` arrives: ClosedGen(id,g) runs first as a no-op, then the handshake installs `conns[{id,g}]`, the worker exits on cancelled ctx and nothing ever closes it; NoiseHandler.conns has no cap, key is unique per gen so it is never overwritten | yes: TestReviewR5ServeGenAfterClosedGenLeaks fails under -race ("leaked 1 Noise session(s)"), deterministic via a gate handler. agy's own test was not run (it relied on scheduling) | valid; needs owner decision (fix: handshake re-checks a closed mark, or worker calls ClosedGen on exit when ctx is cancelled). The same window existed with id keys before round 4 (not re-run on 69ef8c9) |
| R5-2 | Low | `json.Unmarshal` is last-key-wins and case-insensitive: `{"gen":null,"gen":2}` and `{"GEN":2}` are accepted as gen=2 (Go). In TS `"GEN"` is ignored, so a close would widen to id-only | yes (Go part: run, gen="2" for both); TS part not run | valid, only the authenticated Worker sends control messages; needs owner decision (use a strict decoder as headerPairs does) |
| R5-3 | Low (test quality) | Mutant "worker never calls ServeGen" survives the whole relayclient suite; also `s2.Seal(nil)` in TestNoiseHandlerClosedGenEndsOnlyThatGeneration checks the device side session, so it asserts nothing about the handler | mutant: yes (I ran it, suite passes). Seal point: read only | valid; add a test that session lands at `{7,gen}` and not `{7,0}` |
| R5-4 | Info | After a server reconnect the Worker re-announces the same (id,gen); a custom GenerationHandler whose ClosedGen stalls past TeardownTimeout could tear down the new session state | no, not run | needs owner decision; NoiseHandler.ClosedGen never blocks, so only custom handlers |

R4 fix verification (mutations I ran in /tmp/r5chk, each restored after):
- R4-1: ClosedGen also calls Closed(id): TestLateClosedOfOldGenerationKeepsReplacementSession and TestNoiseHandlerClosedGenEndsOnlyThatGeneration fail.
- R4-2: drop the `g == 0` check: TestControlGenerationValidation fails.
- R4-3: `hung.Add(1)` again: TestHungCallbacksCountsEachCallback fails.
- R4-4: read only: the lock is now taken in a closure with defer, assertions run unlocked.
Invalid gen table (Go, run): 4294967296, -0, 1.0, 1e0, " 1", nested object, null, 0 are dropped; 01 and +1 are invalid JSON; 4294967295 and 1 are accepted. Only duplicate keys and key case slip through (R5-2).
`go test -race -count=1 ./internal/relaymux ./internal/relaycrypto ./internal/relayclient`: all ok (my run; agy reported the same and said the socket tests and the 8 wrangler subtests also passed in its sandbox, which I did not re-check).

Quality of agy compared with the Codex rounds: it did run the tests, vet and build and printed real output, and its R4-3 reasoning (no race, bounded 0..16) is sound. It found something Codex did not: the ServeGen/ClosedGen leak (R5-1, real) and the weak R4-1 test and mutant (R5-3, real). Weaknesses: it ran no mutations and said so, its R5-1 test depends on scheduling, it needed a prompt tweak to get past permissions, and the report is long. Codex rounds were more careful about running their tests before claiming a failure, agy did not run its own proposed tests.

NOT verified: wrangler/Cloudflare e2e (agy says it ran, I did not), Dart/web interop, crypto audit, the relay TypeScript tests (agy did not run them), R5-4, and whether R5-1 exists on 69ef8c9.
