# Review request: V6 relay slices R1 (deviceHash transport) and A4 (persisted allowlist, revoke), for Codex

Label your report: **AI-assisted review, not an independent cryptographic audit.**

This is a defensive robustness review of our own open-source code (`aiagent`: Go server side, a Cloudflare
Worker in TypeScript). Please check that the properties below hold and report where they do not. Do not write
exploit code or tools aimed at any system other than the test harness in this repository.

Print the id of the model that is running you at the top of your report, and run the tests below yourself:
say for every claim whether you ran it ("ran") or only read it ("read"); proposed tests you did not compile are
fine, marked "not compiled".

Rules (docs/V6_RELAY_PHASE1_BACKLOG.md section 4): read-only on the repo except the new test files named below; a finding counts only with a failing test, a command output or a file:line that the PM can re-run; if the sandbox blocks something (localhost, wrangler, fuzz cache), say so, do not guess; no deploys, no real credentials, no network resources of the owner.

Repo / branch: worktree /path/to/worktrees/aiagent-wt-r1a4, branch `feat/relay-r1-a4` (from the round 5 fix
branch tip e71e883, which contains main 36ec674).
Diff scope: `git diff fix/relay-review-round5...HEAD` (two commits: R1, A4).
Read first: docs/adr/0003-relay-devicehash-transport.md, docs/V6_RELAY_PHASE1.md sections 4.4 and 4.5,
docs/V6_RELAY_T1_NOTES.md, docs/review-results/R5_FINDINGS.md.

Not in scope (not built yet): the HTTP bridge and `cmd/aiagent` wiring (slice A5), pairing over the relay (A3),
the iOS app and the pairing contract (unchanged). `CheckTokenBinding` and `DeviceRevoker` exist and are tested,
but nothing calls them yet.

Run:
```
go test -race -count=1 ./internal/relaymux ./internal/relaycrypto ./internal/relayclient
go test -count=1 ./internal/world -run 'RevokeDevice|RevokeOverHTTP'
cd relay && npm ci && npm test                     # 119 tests in workerd
AIAGENT_REQUIRE_WRANGLER=1 go test -count=1 ./internal/relayclient -run 'TestRevokeOverRealWorker|TestE2ENoise' -v
```

## Prompt for Codex (agcmd eng "<prompt>" codex)

"Read docs/adr/0003-relay-devicehash-transport.md, then relay/src/{proto,room,index}.ts, internal/relaycrypto/devicestore.go,
internal/relaycrypto/handshake.go (AllowBoundDevice, RevokeDevice, AcceptReconnect), internal/relayclient/{revoke,noisehandler,client,transport}.go,
the `OnDevicesRevoked` hook in internal/world/devices.go, and the tests next to them (relay/test/r1.test.ts, relay/test/a4.test.ts,
internal/relaycrypto/devicestore_test.go, internal/relayclient/revoke_test.go, internal/relayclient/e2e_revoke_test.go).
For each item below, try to find an input or interleaving that breaks the stated property. Where you find one,
write a test (Go: a new file internal/relayclient/review_a4_test.go or internal/relaycrypto/review_a4_test.go;
Worker: relay/test/review_a4.test.ts), run it, and report it. Where you find none, say what you tried.

1. Allowlist TOCTOU. `relaycrypto.Server.AcceptReconnect` reads the allowlist, runs the handshake, then re-checks
   it under the lock; `NoiseHandler.handshake` installs the session and re-checks `IsAllowed` under `h.mu`;
   `RevokeDevice` removes the entry, then scans `conns` under the same lock. Look for an interleaving of
   {handshake, `AllowBoundDevice`, `RevokeDevice`, `ClosedGen`} that leaves a usable session of a revoked
   device, or resurrects a revoked device in memory (AllowBoundDevice after Revoke), or leaves the store and
   the in-memory list disagreeing after a restart.
2. Revoke racing an in-flight handshake. A revoke that lands between message 1 read and message 2 written, between
   `AcceptReconnect` returning and the handler installing the session, and while the same device has a session on
   several (id, gen) pairs. Is `CloseConn` called for every ended pair, and never for one that a newer
   connection reused (compare the gen)?
3. Persisted file. `relaycrypto.DeviceStore` (devicestore.go): truncated, partial, duplicated, symlinked,
   group-readable, oversize and trailing-data files; a crash between temp file and rename; a leftover temp file;
   two processes on one state dir; a failed write after the in-memory change (Revoke is memory-first, Put is
   write-first: is each the right way round?); lastSeen writes as a write storm. Does any path replace a file
   it could not parse?
4. Token confusion. `DeviceStore.CheckBinding` and `relayclient.CheckTokenBinding`: another device's token, the
   root admin token, an empty token, a token of a revoked or re-paired device (same deviceHash, new token), a
   token hash with different case or length. Is the comparison constant time and the answer the same for every
   cause (no oracle)? Is the token (not only its hash) ever written to the store, a log line or an error?
5. Logging. Search the Worker (`relay/src`) and the Go packages for anything that could print a URL, a header,
   a `Sec-WebSocket-Protocol` value, a deviceHash, a token or a payload (console.*, Logger.Printf, error texts that
   include them). Run `cd relay && npm test` and read `no request URL, header or payload reaches console.*`:
   does it exercise enough paths (refusals, close, errors) to mean something?
6. deviceHash transport (docs/adr/0003-relay-devicehash-transport.md). Is the subprotocol parser strict enough
   (repeated marker, two device entries, case, whitespace, 512-byte cap)? Can the internal `X-Relay-Device` header
   be set from outside? Can the query form be reached when `LEGACY_DEVICE_QUERY` is not exactly "1"? Is the
   decision itself sound (compare with the first-frame option)?
7. Pending-removal retry. `relayclient/revoke.go`: a deny that is never acknowledged, an ack for a device that is
   not pending, an ack that arrives twice, a relay that acknowledges falsely, the loop and `session()` both
   sending, `NotifyDevicesChanged` flooding, a restart in the middle (pending is persisted: is it re-sent?),
   and the backoff (1 s to 30 s). Can a stale `allow` list put a revoked hash back at the relay? (The list is
   built at send time without pending hashes and every allow is followed by the pending denies.)
8. Replay of an old allow or deny. The Worker accepts control only from the current server socket
   (`serverGen`). Can a replaced socket, a replayed frame or an old `allow` re-admit a denied device? Is a
   `pair` window left open after the server socket closes or is replaced (Worker: `pairUntil`)?
9. Strict control decoding. Duplicate and case-variant keys are refused whole in the Worker (`hasAmbiguousKeys`,
   now including `device`) and in the Go client (`decodeControl`). Find a control text that the two read
   differently, including `denied`.
10. Test quality (lesson of T1 and round 5). Pick five tests of your choice, mutate the code they claim to protect
   and say which survive. We know one: removing the `IsAllowed` re-check in `NoiseHandler.handshake` does not fail
   `TestNoiseHandlerRevokeRacingHandshakesLeavesNoLiveSession`, because `Server.RevokeDevice` already closes
   every tracked session. Say if any test passes without the behaviour it is named after.

Report format below."

Expected output format: a Markdown list of findings, each with: severity (Critical/High/Medium/Low/Info), title, what
you tried, the failing test name or the command and its output, file:line, suggested fix, and "ran" or "read".
Say clearly which checks you ran that did NOT produce a finding. Start with the model id. End with the sentence
"AI-assisted review, not an independent cryptographic audit".
