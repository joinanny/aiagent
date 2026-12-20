# V6 relay slice T1, round 2: re-review of fix commit cfdbc13

AI-assisted review, not an independent cryptographic audit.

## Result: the review did NOT run

Codex CLI v0.172.0 (model it selected: `gpt-6-astra`) refused every attempt with the same message, twice (initial run and the one allowed retry):

`ERROR: You've hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at Dec 11th, 2026 3:37 AM.`

(A first attempt also failed for a setup reason, no `.git` in the scratch copy; fixed with `--skip-git-repo-check`.) agy was not used (it is only the fallback for a Codex failure of another kind; the owner said Codex only). Raw: T1_round2_codex.raw.txt. Verdict: none; Codex produced no findings. Retry after Dec 11 2026 03:37.

## What was done instead (not an AI review, just checks)

- Scratch copy /tmp/t1rev2 of cfdbc13: `go test -race ./internal/relaycrypto ./internal/relayclient` passes (both ok). The wrangler e2e was not run.
- Prompt for the retry is ready (scope C1-C4, new locking, M1 lockout, memory bound, mutation, secrets); patch at /tmp/t1rev2_diff.patch.

## PM notes from reading the diff (my own reading, unverified by a tool, not Codex findings)

| id | sev | observation | reproducible | triage |
|---|---|---|---|---|
| R1 | Info | noisehandler.go handshake: `seen[sum]` is reserved before AcceptReconnect and removed in `fail`, so a junk M1 can no longer flush the FIFO (C4 fixed by reading). The FIFO `order` is appended only on success, cap 4096 still enforced. | no test run by me | looks fine; needs the Codex pass |
| R2 | Info | An allowlisted device's reconnect sends a fresh M1 (new ephemeral), so a different hash; no lockout from its own remembered M1 unless the device re-sends identical bytes. | not tested | looks fine |
| R3 | Low | If a second M1 arrives on the same connId while the first is in flight, `pending[connID]` is overwritten; the first fails with "closed during handshake" and deletes its own `seen[sum]` (a legit retry of that exact M1 is then accepted). Sound but untested by me. | no | needs the Codex pass |
| R4 | Info | client.go `dropConn` with a stale `own` cancels only the old state and sends no close to the relay (C2 fixed by reading). | no | looks fine |
| R5 | Info | Test recorder `noteMeta` stores dial URL and header values in memory (test only, includes any token header). Not logged. | n/a | acceptable |

Nothing was verified as Medium/High, so no demonstrating test was needed.

AI-assisted review, not an independent cryptographic audit
