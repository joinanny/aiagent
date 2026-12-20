# V6 relay: AI-assisted review (round 6, agy) of round 5 fixes, R1 and A4

**AI-assisted review, not an independent cryptographic audit.** Scope: `git diff 36ec674..HEAD -- internal relay .github docs/adr` (branch feat/relay-r1-a4, HEAD fa1d996). Product code and tests untouched. agy worked in the scratch copy /tmp/r6rev (own throwaway git repo); my verification and mutations ran in a second copy /tmp/r6chk, never in the product tree.

## Reviewer and invocation

- Go run: agy printed `Gemini 4 Neon (High)` on its first line. Worker run: `Gemini 4 Neon` (no "(High)"; same `--model gemini-4-neon-high` flag, so I cannot tell if it was the same tier).
- Exact invocation (no secrets), once per side, in /tmp/r6rev, `</dev/null`, stdout to the raw file:
  `timeout 1500 agy --model gemini-4-neon-high --mode accept-edits --settings '{"permissions":{"allow":["read_file(/tmp/r6rev)","read_file(/tmp/r6rev/*)","write_file(/tmp/r6rev/internal/*)","command(go test)","command(go vet)","command(go build)","command(git diff)","command(git log)","command(git status)","command(cat)","command(grep)","command(sed -n)","command(ls)","command(sed -i)","command(cp)","command(git checkout)","command(git stash)"]}}' -p="<prompt>"` (Worker run: `write_file(/tmp/r6rev/relay/test/*)` and `command(npx vitest)` instead of the go commands). Prompt = docs/review-requests/V6_RELAY_R1_A4_agy.md questions plus the rule "single commands only: no pipes, no cd, no &&".
- Go run: about 25 min, worked first time, ran the tests, mutations and its own new tests.
- Worker run: attempt 1 hung ~12 min on `npx vitest run` from the repo root (no vitest there, npm exec waited) and was killed by me (raw: R6_agy_worker_attempt1_hang.raw.txt). Not a quota or login error. Retry (once): I symlinked /tmp/r6rev/node_modules to relay/node_modules and told it to use `npx vitest run --root relay`; that worked.
- Raw: R6_agy_go.raw.txt, R6_agy_worker.raw.txt. agy's tests: R6_agy_review_*.txt. My tests: R6_review_relaycrypto_test.go.txt, R6_review_relayclient_test.go.txt (copy to `internal/<pkg>/review_r6_test.go`).

## Verdict

No Critical or High after my verification. agy rated R6-01/02/03 High; I rate them Medium, Low, Low (reasons below). Baseline: `go test -race -count=1 ./internal/relaymux ./internal/relaycrypto ./internal/relayclient ./internal/world -run '...'` all ok (agy and I, I re-ran relaycrypto and relayclient fully with -race); `npx vitest run` 119/119 (agy and I). The designs asked about hold: constant time token binding (SHA-256 of the token, `subtle.ConstantTimeCompare`, one error for every cause), token never stored or logged, no console.* in relay/src, legacy `?device=` only behind `LEGACY_DEVICE_QUERY === '1'` which exists only in wrangler.test.toml, `X-Relay-Device` always rewritten by the Worker, subprotocol echo is the marker only, store fails closed on corrupt/symlink/loose-mode/unknown-field files and never rewrites them.

## Findings (every Medium or higher reproduced by me with -race or vitest in /tmp/r6chk)

| id | sev (mine) | claim | reproducible | triage |
|---|---|---|---|---|
| G-01 (agy R6-01, also found by me independently) | Medium (agy High) | `DeviceStore.Revoke` is memory-first; after a failed write the documented retry returns `(false,nil)` and never writes, so the file keeps the device active and a restart re-admits it (devicestore.go Revoke, handshake.go RevokeDevice). Mitigated only if a later write happens (MarkRelayRemoved after the relay's denied, Touch) | yes: TestR6RevokeRetryAfterFailedPersistNeverWritesTheFile and agy's test fail | valid; fix: Revoke rewrites when the entry is revoked but not persisted (dirty flag), or retry always writes |
| G-02 (agy R6-02) | Medium (agy High) | `OnDevicesRevoked` fires only in `Store.RevokeDevice`. RevokeUser, ReissueUser, Enable (admin rotation) and Disable also drop device rows without the hook, so the relay device stays allowed with live sessions (world layer 2 still rejects the token; A5 not wired yet) | yes, 4 subtests fail (-race) | valid; owner decision on scope |
| G-03 (agy R6-03) | Low (agy High) | `deny`/`denied` has no version: a late `denied` of revocation 1 clears RelayPending of revocation 2 (revoke, re-pair, re-revoke inside one relay round trip). Server side already refuses the IK, and the next `allow` replaces the relay list | yes (fake conn) | valid, low impact |
| G-04 (agy R6-04) | Low (agy Medium) | no file lock: a second process on the same state dir clobbers a revoke | yes (two stores) | owner decision; one daemon owns the dir, add flock if two can run |
| G-05 (agy R6-05) | Low | MarkRelayRemoved retry after a write failure is a no-op. Fail-safe direction: the file stays pending and the deny is re-sent after restart | yes | valid, same dirty-flag fix as G-01 |
| G-06 (agy R6-06) | Low | static `Client.Allow` plus `Revocations` (no AllowFn) re-adds a revoked device on the next allow after the ack | yes | valid footgun; production should use AllowFn |
| G-07 (agy R6-07 + mine) | Medium (test quality) | both handshake allowlist rechecks survive the shipped tests | yes, see below | valid; add the deterministic tests |
| G-08 (agy R6-08) | Low | validateRecord accepts RelayPending on an active record and an empty DeviceID (then ByDeviceID can never revoke it) | yes | valid |
| G-09 (agy R6-09) | Info | `readKey` uses os.Stat (follows symlinks) | yes | pre-existing (same at 36ec674), not part of this diff |
| G-10 (agy R6-10) | Low | RevokeDevice runs the store write (fsync) under s.mu before closing live sessions; revoked entries are never pruned so after 1000 lifetime pairings Put refuses new devices | read; the 1000 limit by reading `Put` | valid, owner decision (prune old revoked entries) |
| W-1 (agy R6-1) | Low (agy Medium) | pair window survives a DO-initiated close of the server socket (1009/1013) if the peer never answers the close, so unlisted hashes get 101 until `until` (max 10 min). Only the relay layer; pairing still needs the secret | yes, but the test models a stalled peer by calling the DO handler directly | valid in the model; real Cloudflare close delivery not verified |
| W-2 (agy R6-2a/b) | Low (agy Medium) | a denied socket stuck in CLOSING can still forward a frame and is re-announced as `open` to a reconnecting server. The Go server refuses it anyway | yes, same modelling caveat | valid, defence in depth |
| W-3 (R6-3) | Info | marker echoed even when the legacy query path admitted a client that offered nothing | yes | test config only; false positive for production |
| W-4 (R6-4) | Info | legacy mode takes the first of several `?device=` | yes | test config only |
| W-5 (R6-5) | Low | `trim()` accepts VT/FF/NBSP around tokens; 512 cap counts UTF-16 units | yes | valid, harmless; the stderr leak claim was seen in the vitest runtime only |
| W-6 (R6-6) | Low | `?DEVICE=<hash>` plus a valid offer is admitted (the check is case-sensitive), a hash can land in the URL | yes | valid; reject any query on the device route |
| W-7 (R6-7) | Info | TS accepts `1e0`/`2.0` and a U+017F key fold; Go `decodeControl` accepts trailing `}` or `]` (I confirmed: `{"op":"denied",...}}` ok=true) | yes | only the authenticated Worker/server sends control text; fix `More()` with a final Token read |
| W-8 (R6-8) | Info | prefers native timingSafeEqual | n/a | style |

## Mutations I ran (restored after each)

Go (/tmp/r6chk): Server.RevokeDevice does not close sessions: killed (3 tests). NoiseHandler.RevokeDevice without CloseConn: killed (incl. TestRevokeOverRealWorker). Without `delete(h.conns,k)`: SURVIVES (only a leak of a closed session). Server.AcceptReconnect final allow recheck removed: SURVIVES. NoiseHandler.handshake IsAllowed recheck removed: SURVIVES (TestNoiseHandlerRevokeRacingHandshakes...). CheckBinding without the revoked check: killed. Revoke without RelayPending: killed. allowList not skipping pending: killed. `denied` ignored: killed. Hook not fired: killed. Hash/key check on load removed, file-mode check removed: killed. Backoff cap removed: killed.
Worker (vitest): legacy query always on: killed (3). Pair window not cleared on server close / on replace: killed (1 each). deny not closing sockets, not removing from allow, no `denied` reply: killed. Echoing the hash in the subprotocol, no marker echo, second device entry accepted, hash in URL beside a valid offer: killed. Stripping the client's X-Relay-Device before `set`: survives, equivalent (set overwrites). Surviving, found by agy and confirmed by me: 512-byte cap removed, and the `a.gen === serverGen` condition in webSocketClose removed (a late close of a replaced socket would end the new socket's pair window).

## Is the IsAllowed recheck in NoiseHandler.handshake needed? Yes, not dead code

Interleaving: AcceptReconnect returns OK (session tracked), then a full NoiseHandler.RevokeDevice runs (Server.RevokeDevice closes the session, the conns scan finds nothing), then the handler takes h.mu. Without the recheck it stores a closed session, answers msg2 and never calls CloseConn, so the device believes it is connected and the relay socket stays open. My deterministic test (hold h.mu, revoke through h.Server, release): passes with the recheck, fails without it, and TestNoiseHandlerRevokeRacingHandshakes... passes either way. Same for Server.AcceptReconnect's last recheck: my test uses Options.Rand as a seam (revoke inside the ephemeral key read); without the recheck it returns a usable session of a revoked device. Both fail on the mutants, pass on the real code (R6_review_*_test.go.txt). The shipped tests are the weak part, the code is right.

## Quality of agy versus earlier rounds

Better than round 5: it ran the baseline, wrote and ran failing tests for almost every claim, ran its own mutations and printed commands. It found two real things the A4 author and I had not listed (G-01 retry no-op, G-02 hook coverage) plus the TS pair-window and `?DEVICE=` gaps. Weaknesses: severity inflation (3 High, none held), tests that simulate runtime behaviour (W-1, W-2) by driving the DO handler directly, W-7/W-8 are low value, it hung on npx from the wrong directory, and the model id differed between runs. My independent G-01 reproduction matched its test.

## NOT verified

Dart/web client interop; any cryptographic audit (Noise pattern, key handling); real Cloudflare behaviour of Sec-WebSocket-Protocol and of close delivery in production (only workerd under vitest); wrangler e2e (AIAGENT_REQUIRE_WRANGLER) was not run by me; two-process store use beyond agy's test; the world paths G-02 beyond the 4 tests; A5/A3 wiring (not built).
