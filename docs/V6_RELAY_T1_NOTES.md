# V6 relay slice T1: Noise IK through the real Worker

Status: built on branch `feat/relay-noise-t1` (from v1.32.12 + V6 docs). Server and Worker side only.
Not wired into `cmd/aiagent`, no CLI flag, no app change, no pairing contract change. Gate G1 applies:
test payloads only. AI-assisted work, not an independent cryptographic audit.

## What it is

- `internal/relayclient/noisehandler.go`: `NoiseHandler`, a `relayclient.Handler`. Per relayed connection:
  first payload = Noise IK message 1, answered with message 2; every later payload = one Noise transport
  frame holding one request, answered with one frame holding the response.
- Request (JSON, inside the frame): `{"method":"GET","path":"/snapshot","headers":{"X-Aiagent-Token":"..."}}`.
  Response: `{"status":200,"body":{"test":true,"relay":"noise-t1"}}`.
  200 only if the token equals the configured token (SHA-256 of both, then `subtle.ConstantTimeCompare`;
  an empty configured token never matches), 401 otherwise, 404 for any other path, 405 for a non-GET on
  `/snapshot`, 400 for unparsable JSON. Order: path, method, token.
- Any handshake or frame error returns an error: that one connection is closed (the client sends `close`
  to the Worker). Nothing logs keys, tokens or payloads. The handler imports no `internal/world`, no API,
  no files, no shell.
- Replay memory: SHA-256 of every message 1 that AUTHENTICATED (an allowlisted device's key), 4096 entries,
  FIFO. A repeated M1 is refused before any handshake work, so it creates no session and no reply. A hash is
  reserved while its handshake runs (two identical messages racing cannot both pass) and removed again if
  the handshake fails, so junk first messages cannot flush real entries (review finding C4). Residual risk:
  after 4096 successful handshakes of allowlisted devices an old M1 is forgotten; a replay of it costs the
  server one handshake and returns an M2 that only the original device's ephemeral key can use, so no
  second authenticated session arises. A restart forgets the memory too.
- Lifecycle (review findings C1, C2): `Closed(connId)` also cancels a handshake still in flight on that id
  (a per-handshake mark under the handler lock), so a late handshake never installs or overwrites a session.
  In `client.go` a worker only drops its own connection (`dropConn` compares the `connState`), so a slow
  old worker cannot close or tell the relay to close a newer connection that reused the id.
- Token header (C3): the token header must appear exactly once (case-insensitive, duplicates inside the
  JSON are kept by a pair parser); any duplicate gives 401.
- `relayclient.ConnCloser` (optional Handler extension) lets the handler drop per-connection state when
  a connection ends, including when the whole relay connection drops (connIds are only valid inside one
  relay connection, so stale state must not survive a reconnect).
- Test device: `internal/relayclient/testdevice_test.go` (dials `/v0/device/<sid>?device=<hash>`, runs IK
  with `relaycrypto.Device`, seals requests). Recorder wraps both WebSockets and keeps every message in
  both directions, decoded from the WebSocket frame (so WebSocket masking cannot hide plaintext).

## Changes to `internal/relaycrypto` (for the crypto reviewers)

Only one, plus its test:

- `handshake.go`: `func (s *Server) AllowDevice(devicePub []byte) (string, error)`. Adds a 32-byte X25519
  key to the allowlist without pairing (T1 has no pairing); returns the deviceHash. Why: the allowlist map
  is private and pairing is the only other way in. It does no key confirmation: the caller vouches for the
  key. `Revoke` undoes it. No handshake, cipher or key-schedule code was touched.
- `relaycrypto_test.go`: `TestAllowDeviceProvisionsAllowlist` (admits the provisioned key, refuses a
  short key, refuses an unprovisioned device, refuses again after `Revoke`).

Also `internal/relayclient/client.go`: `ConnCloser` hook (called from `drop` and when a relay session
ends). The Worker (`relay/`) is unchanged.

## How to run

```
cd relay && npm ci                                  # once; provides wrangler 4.135.0
go test -race ./internal/relaycrypto ./internal/relayclient
go test -race -run 'E2ENoise|NoiseHandler' -v ./internal/relayclient
```

CI (`.github/workflows/ci.yml`, job `relay-e2e`) runs `cd relay && npm ci && npm test` and the e2e tests with
`AIAGENT_REQUIRE_WRANGLER=1` (checked by `TestCIRequiresWrangler`); the plain `build`/`macos` jobs have no
wrangler and skip those tests. Locally, set `AIAGENT_REQUIRE_WRANGLER=1` to turn every "no Worker" skip into a FAILURE; without it the test
skips with a message so developer machines without node still run `go test ./...`.

`TestE2ENoiseSnapshotThroughRelay` starts `relay/node_modules/.bin/wrangler dev --local` on a free
127.0.0.1 port with temp persistence (`--persist-to`, `WRANGLER_SEND_METRICS=false`, no account token) and
kills it at the end. It skips with a reason when node or relay/node_modules is missing, in `-short`, or if
the Worker cannot start in 90 s. It never runs `wrangler deploy` and touches no account resource.
One deviation from the real config, in a temp copy of `relay/wrangler.toml`: the per-IP connection limit is
raised from 20/min to 100000/min (the test opens dozens of sockets from 127.0.0.1; the limit itself is
covered by `relay/test`). The preview Worker run is for the owner.

## Wire, one request (bytes the Worker carries)

Device WebSocket (binary messages, no prefix) and server WebSocket (binary messages, 4-byte big-endian
connId prefix; text messages are relay control JSON).

1. Server -> Worker (text): `{"op":"allow","devices":["<deviceHash>",...]}` (plaintext, relay-level allowlist).
2. Device -> Worker: GET `/v0/device/<serverId>?device=<deviceHash>` (WebSocket upgrade; hash visible).
3. Worker -> Server (text): `{"op":"open","conn":N,"device":"<hash>","gen":G}` (`gen`: see "Per-connection generation" below).
4. Device -> Worker -> Server: **M1** = Noise `IK` message 1, 96 bytes (`e` 32 + encrypted `s` 48 + encrypted empty payload 16), prologue `aiagent-relay-v1\0<serverId>`; server side gets `[connId(4)] ++ M1`.
5. Server -> Worker -> Device: `[connId(4)] ++ M2`, M2 = 48 bytes (`e` 32 + 16 tag). Both sides now hold two ChaChaPoly CipherStates (implicit counters).
6. Device -> server: frame = `AEAD(JSON request) ` = len(JSON)+16 bytes, e.g. request JSON ~90 bytes -> ~106 bytes.
7. Server -> device: frame = `AEAD(JSON response)`, response JSON `{"status":200,"body":{"test":true,"relay":"noise-t1"}}` (~55 bytes) -> ~71 bytes.
8. Close: either side; Worker sends `{"op":"closed","conn":N,"gen":G}` or the server sends `{"op":"close","conn":N,"gen":G}`.

### Per-connection generation (review R3-1; the relay Worker must be redeployed)

Closing by connection id alone is ambiguous when an id is reused (the Worker wraps its uint32 ids): a late
`close` for the old connection would close the replacement at the relay. R2-2 only fixed the local side.
Wire change, additive:

- The Worker gives every device connection a generation `gen` (uint32, `1..4294967295`, from the storage
  counter `nextGen`; it wraps past `0`, which is never issued because `0` means "absent"). It is stored in
  the socket attachment and sent in `open` (also when a reconnecting server is told about live devices) and
  in `closed`.
- The Go client keeps it per connection and echoes it in `close`. The Worker closes only the socket whose
  `gen` equals the one in the `close`; a close for generation g never closes g+1. The client likewise
  ignores a `closed` whose `gen` differs from the live connection's.
- Backward compatible: unknown fields are ignored by both sides. A `close` without `gen` still closes every
  socket on that id (the old behaviour), and a connection opened without `gen` (an old Worker) is closed
  without one. A `gen` that is present but not a uint32 >= 1 makes the Worker ignore the whole message
  (never widens into an id-only close).
- Only the echo handler may run without a generation. A handler implementing
  `relayclient.GenerationRequirer` (`NoiseHandler` returns true) is never given a connection whose `open`
  had none: the client refuses it (id-only `close`, one log line), and ignores a `closed` without `gen`.
  So against a relay that has not been redeployed the Noise path does not serve at all (fail closed);
  the owner must redeploy the Worker (`wrangler deploy`, not done here) for the Noise path to work.
- A socket accepted before the deploy and still hibernating has no `gen`: a `close` with a `gen` does not
  match it, so such a device is only closed by its own disconnect.

### Bounded teardown (review R3-2)

`Closed` callbacks run in their own goroutine; the client waits at most `Client.TeardownTimeout` (default
5 s) and never past the session's cancellation, then logs one line, counts it (`Client.HungCallbacks()`) and
carries on, so a `Closed` that never returns cannot stop the read loop or a reconnect. A goroutine cannot be
killed: a hung callback leaks exactly that goroutine (plus a small waiter), and at most 16 callbacks run at
once; further ones are skipped with a log line until some return. Consequence to know: after a timeout the
replacement connection may be installed while the old `Closed(id)` is still running, so a handler's
`Closed` must be quick and must not assume it runs before the next `Serve` for a reused id (NoiseHandler's
does not block). Session end runs all remaining callbacks concurrently under one shared timeout.

### Closed pairs and strict control messages (review R5)

**R5-1, a `ServeGen` that runs after `ClosedGen` of the same pair.** The worker can already be inside
`ServeGen(id, g)` when `closed` arrives; `ClosedGen(id, g)` then finds nothing, and the handshake that ran
afterwards installed a session nobody would ever close (permanent leak, and a live session for a closed
connection). `NoiseHandler` now remembers recently closed `(id, gen)` pairs and `ServeGen` refuses them
(an error, no session, message 1 not marked as replayed).

- The set holds at most `maxClosedGens` = 1024 pairs, FIFO eviction (a fixed ring plus a map), so memory is
  bounded whatever the relay sends. Only `gen >= 1` is stored.
- Why a closed pair may stay refused: the relay issues `gen` from a counter, never reuses one within the
  lifetime of a relay connection and never issues 0. A pair that is closed therefore never legitimately
  comes back, so refusing it costs nothing. Eviction is the only way a pair is forgotten: it needs 1024 more
  closes of other pairs first, and an evicted pair replayed by a late message is just a handshake again,
  still subject to the allowlist and the replay memory. A relay whose counter wrapped past 2^32 connections
  could reuse a gen; that is not a case worth more than this note.
- `Closed(id)` (id only) also marks every generation it ends, live or handshaking.
- Decision, differently from the brief: the plain `Serve`/`Closed` (generation 0) path is NOT made
  symmetric. There an id is legitimately reused (the old guarantee, tested by round 2 and review tests), so
  `Closed(id)` before `Serve(id)` is indistinguishable from a new connection on the same id and must serve.
  The client never uses that path with `NoiseHandler` (`RequiresGeneration`).
- Consequence (R5-4): after a server reconnect the Worker re-announces the same `(id, gen)` of live devices.
  The old session ended with `ClosedGen` for them, and their Noise keys are gone, so a handshake on the
  re-announced pair is refused and the device must reconnect (new gen). Before, a stray handshake there
  would have been served. `NoiseHandler.ClosedGen` never blocks, so a stalled teardown cannot remove state
  of the new session; a custom handler whose `ClosedGen` can exceed `TeardownTimeout` must handle that
  itself (documented, tested only through `NoiseHandler`).

**R5-2, parser differential on control messages.** Go's `encoding/json` is case-insensitive and
last-key-wins; the Worker's `JSON.parse` is case-sensitive and last-key-wins, so `{"gen":null,"gen":2}` or
`{"GEN":2}` could read differently on each side. Both now drop the whole message when a known key repeats
(also through an escape such as `"\u0067en"`) or appears in another case. Go checks `op`, `conn`, `gen`;
the Worker checks `op`, `devices`, `until`, `conn`, `gen`. Unknown keys and nested objects are ignored as
before. The Worker change needs a redeploy by the owner (not done here).

The relay sees: serverId, deviceHash, sizes, timing, the allow list, M1/M2 (public keys and ciphertext) and
opaque frames. It must not see the token, the path, the method or the body (the test greps for them).

## Test table (all real, against the Worker unless noted)

| Test | What it proves |
|---|---|
| right token / wrong token / POST / other path (subtest 1) | 200 + fixed body; 401 with no body; 405; 404 |
| same subtest, capture | token, `noise-t1`, `"test":true`, `/snapshot`, `GET`, header name appear in NO byte either WebSocket carried; positive control: capture is non-empty and contains the plaintext `"op":"allow"` |
| device not on the Noise allowlist (relay lets it in) | no M2, no binary frame ever written by the server |
| device not on the relay allowlist | upgrade refused (403) |
| wrong server key (device pinned to another server) | handshake fails, server writes nothing |
| tampered ciphertext (one byte flipped) | connection closed, no reply; a later valid frame also gets nothing |
| replayed M1 (new connection and live connection) | new connection closed, no M2, server wrote 0 more frames |
| frame of 64 KiB + 1 (Worker limit) and exactly 64 KiB (over Noise limit) | connection closed, no reply |
| two serverIds | device allowlisted at A works at A, is refused at B by the relay list, and with B's relay list naming it, fails B's handshake |
| `NoiseHandler*` unit tests (no relay) | same cases at handler level incl. case-insensitive header, empty/prefix token, empty configured token, closed connection forgets session |
| `TestConnCloserHearsClosedAndSessionEnd` | hook fires on `closed` and at relay session end |

Mutation checks done by hand (each went red, then the code was restored): replay memory disabled (replay
tests); Worker `MAX_FRAME` guard in `relay/src/room.ts` removed (oversize e2e); `Session.Open` size guard
removed (`TestNoiseHandlerOversizeFrameCloses`, now checks `ErrFrameTooLarge`); `maxRequestJSON` removed
(`TestNoiseHandlerRequestJSONIsCapped`). The recorder now also keeps the dial URL, headers, read/close
errors and every text message, and the test fails on an unknown control op.
Review regression tests (from Codex): `noisehandler_review_test.go`.
Not covered by a mutation-proof test: the serverId in the Noise prologue (a device pinned to another
server also fails because the keys differ); it is covered at unit level by Codex's wrong-prologue test.

## Known gaps vs the plan (nothing here is production)

*Superseded in part (checked against the code and the merges): pairing came with A3 (`internal/relayclient/pairing.go`),
the mux with A2 and A6 (`internal/relaymux`), revocation wiring with A4 (`internal/relayclient/revoke.go`), and the bridge
with a token store and the routes `GET /me`, `/snapshot`, `/events` with A5 (`internal/relayclient/bridge.go`). The list
below is what T1 had when it was written. Still true: nothing is production, the replay memory is in process, the
preview Worker run and the Node/Dart interop (X1) are not done.*

- No pairing (IKpsk2 + SAS): keys are provisioned by the test via `AllowDevice`.
- No mux: one request per round trip; no streams, no flow control, no SSE.
- No revocation wiring: `Server.Revoke` exists in relaycrypto but nothing calls it from the handler, and
  the relay-level allowlist is only what the client sent at connect time.
- GET only, one path, fixed document; no real `X-Aiagent-Token` store, no `devicegate` routes (A5).
- Replay memory is in-process and bounded (4096); a restart forgets it (a replayed M1 still cannot yield
  a response: the replayer lacks the device ephemeral key, it can only cost one handshake).
- Server identity in the test is generated in memory; `LoadOrCreateServerIdentity` is not exercised here.
- Preview Worker run (owner), interop with Node/Dart clients (X1), rate-limit/DoS review (review pack 7).

## Owner decisions needed (not decided here)

| id | question | options | recommendation |
|---|---|---|---|
| A7 | `NoiseHandler.conns` has no cap of its own; it grows only if the relay never sends `closed`. The client already allows 16 open connections per relay session and now clears state on session end. | (a) leave as is; (b) add a handler cap equal to `maxOpenConns`; (c) idle timeout per connection | (a) for T1, (b) when the handler is wired in (A2), because it is one line and keeps the bound local |
| A8 | Worker trust on first use: `serverKeyHash` is stored by whoever connects first for a serverId (`relay/src/room.ts:115`). Someone who knows a serverId can claim it first and lock the real server out (availability only; they cannot read traffic). serverId is derived from the server key, but is public once shared. | (a) accept for the preview Worker; (b) bind the first claim to a signature by the server's Ed25519 key (the relay challenge in relaycrypto already exists); (c) owner-issued claim token at deploy | (a) while G1 holds, (b) before any non-test use |
| A9 | Metadata the relay sees: deviceHash in the URL, frame sizes (a 200 snapshot reply and a 401 differ in length), timing, connect times. No padding. | (a) accept and document in the privacy text; (b) pad frames to fixed buckets (e.g. 256 B / 1 KiB / 4 KiB); (c) pad only responses | (a) for T1 (test payload), decide (b) before real data (post-G1); either way the privacy text must say sizes are visible |
| L1 | The per-IP connection limit (20/min) is real in the Worker but the local test raises it to 100000. | (a) keep; (b) add a vitest case for the limit with the real value (exists in `relay/test`) | (a) |

G1 items still open: P1 review pack zero open High; owner signature; `--relay-noise` flag (default off)
does not exist yet; no real customer data over the relay.

## Round 6 notes (X-Relay-Device strip)

`inner.headers.delete(DEVICE_HEADER)` in `relay/src/index.ts` is an equivalent mutant: on the device route the
Worker then calls `set` with the validated hash, which overwrites any client value, and on the server route
the Durable Object never reads the header (`acceptServer`). Removing the `delete` cannot change an answer. It
is kept on purpose as a one-line statement of the invariant (the header is never taken from the client) and
costs nothing; `r1.test.ts` pins the device-route behaviour.
