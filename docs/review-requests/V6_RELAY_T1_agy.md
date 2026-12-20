# Review request: V6 relay slice T1 (Noise IK through the Worker)

Label your report: **AI-assisted review, not an independent cryptographic audit.**

Rules (docs/V6_RELAY_PHASE1_BACKLOG.md section 4): read-only on the repo except the test files named below;
a finding counts only with a failing test, a command output or a file:line that the PM can re-run; if the
sandbox blocks localhost say so, do not guess; no deploys, no `wrangler deploy`, no real credentials, no
network resources of the owner. Use `wrangler dev --local` only (the test does that itself).

Repo / branch: worktree /path/to/worktrees/aiagent-wt-v6t1, branch `feat/relay-noise-t1` (from main a94df5b).
Diff scope: `git diff main...HEAD -- internal/relaycrypto internal/relayclient relay/`
(relay/ is unchanged; relaycrypto has ONE new method `Server.AllowDevice`; relayclient has the new
`noisehandler.go`, the `ConnCloser` hook in `client.go` and tests). Read docs/V6_RELAY_T1_NOTES.md first.

Run:
```
cd relay && npm ci && npm test
cd .. && go test -race ./internal/relaycrypto ./internal/relayclient
go test -race -count=1 -run 'E2ENoise|NoiseHandler' -v ./internal/relayclient   # starts wrangler dev --local
```

## Prompt for agy (agcmd eng "<prompt>" agy)

Focus: the relay as an adversary and the end-to-end test harness (review pack rows 3, 6, 7, 9 as they apply to T1).

"Read docs/V6_RELAY_T1_NOTES.md, internal/relayclient/e2e_noise_test.go, testdevice_test.go, relay/src/*.ts
and relay/test. Act as a malicious relay and as a network attacker, and verify the e2e test really proves
what it claims:
1. Is the 'relay sees only ciphertext' check meaningful? Find a way the recorder could miss bytes
   (a connection not wrapped, text vs binary, fragmentation) or a plaintext that the grep does not look
   for (build a variant that leaks the token in a header, query string, or an unencrypted error and show
   the test catches it; if it does not, that is a finding).
2. Write a Go test relay (internal/relayclient/review_t1_test.go) that sits between device and server and
   duplicates, drops, reorders, truncates, and replays frames, swaps connIds between two devices, and
   forwards M1 to a different serverId. Report which outcomes close which session and whether any
   response is ever produced twice.
3. Do the 'wrong key', 'not allowlisted', 'tampered', 'oversize' and 'two serverIds' tests fail if the
   behaviour they guard is removed? Show a mutation for each (edit a copy, run, restore) and the result.
   Are any expectNoReply/expectClosed checks vacuous (pass on a timeout)?
4. Worker: tenant isolation for the T1 flow (device allowlisted at A reaching B, server key of A taking
   B's socket), per-IP limit config used in the test vs the real one, and what the Worker or its logs can
   learn (deviceHash in the URL, sizes, timing).
5. Resource use: per-connection state in NoiseHandler (leaks after close, relay reconnect, many connIds).
Report using the format below."

Expected output format: a Markdown list of findings, each with: severity (Critical/High/Medium/Low/Info),
title, attempt, the failing test name or the command and its output, file:line, suggested fix. Say clearly
which attacks you tried that did NOT produce a finding. End with the sentence
"AI-assisted review, not an independent cryptographic audit". Put new tests only in
`internal/relayclient/review_t1_test.go` (or `internal/relaycrypto/review_t1_test.go`).
