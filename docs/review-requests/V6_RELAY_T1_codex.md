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

## Prompt for Codex (agcmd eng "<prompt>" wD1)

Focus: crypto transport and the handler logic (review pack rows 1, 2, 3, 4, 5, 10 as they apply to T1).

"Read docs/V6_RELAY_T1_NOTES.md, internal/relayclient/noisehandler.go, internal/relaycrypto/handshake.go
(AllowDevice, AcceptReconnect), session.go and the tests. Attack, and for each attempt write a Go test in
internal/relayclient/review_t1_test.go and run it with -race:
1. Make NoiseHandler answer without a completed IK handshake, or after a failed Open, or after Closed
   (connId reuse, relay reconnect, M1 arriving on a connId that already holds a session).
2. Replay: same M1 on another connId; M1 whose bytes differ but whose ephemeral key repeats; replay
   after the 4096-entry FIFO evicts it; what server work does one replayed M1 cost (allocations, ms)?
3. Reflection: send the server its own M2 or its own response frame back as a request.
4. Nonce/counter: can two frames be sealed with one (key, nonce)? concurrent Serve on one connId;
   a frame that fails Open then a good one; Seal after Close.
5. Token check: any way to get 200 without the token (header name tricks, duplicate keys, unicode case
   folding with EqualFold, empty configured token, length side channel); is the comparison constant time
   in practice? Is 404/405 before the token check an information leak?
6. AllowDevice: can it be reached to add a key without the caller's consent; key length, aliasing of the
   slice (clone), interaction with Revoke and with live sessions.
7. Domain separation: prologue binds serverId; show a device pinned to server B cannot complete at A.
8. Does anything log a key, token or payload? (grep and run with a logger that fails on secrets.)
Report using the format below."

Expected output format: a Markdown list of findings, each with: severity (Critical/High/Medium/Low/Info),
title, attempt, the failing test name or the command and its output, file:line, suggested fix. Say clearly
which attacks you tried that did NOT produce a finding. End with the sentence
"AI-assisted review, not an independent cryptographic audit". Put new tests only in
`internal/relayclient/review_t1_test.go` (or `internal/relaycrypto/review_t1_test.go`).
