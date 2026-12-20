# V6 relay slices A6 (SSE over the mux) and A7 (session lifetime)

Status: branch `feat/relay-a6-a7` (from main 975a83e, v1.32.19). Server side Go only: no Flutter app, no pairing
(`pair.go`), no login or paywall change. Gate G1 is NOT passed: `--relay-noise` stays default off, test payloads
only. AI-assisted work, not an independent cryptographic audit.

## A6: `GET /events` as a live stream

Before A6 the bridge answered `/events` with 501 `AIAGENT_RELAY_NOT_IMPLEMENTED`. Now:

| Piece | Where | What |
|---|---|---|
| Stream route | `internal/relayclient/bridge.go` | `/events` goes to `Bridge.Stream` after the same checks as every route: allowlist (byte for byte), GET only, token binding (`AIAGENT_RELAY_DEVICE_MISMATCH` 403), no body (400). A bridge without `Stream` still answers 501, after the binding. |
| Real streaming into the app | `bridge_fiber_stream.go` (`FiberStream`) | the request runs through the app's own fasthttp server and fiber handler chain over an in-process `net.Pipe` connection (not `app.Test`, which waits for the whole body). It returns once the response headers are written; the body yields events as the service writes them. Only the token and Accept reach the app (unchanged from A5); a header value that is not printable ASCII is refused before anything is written (`TestFiberStreamRefusesHeaderInjection`). |
| Pump with back-pressure | `bridge_stream.go` (`pumpStream`) | reads the service's stream into a bounded queue and writes it to the mux stream inside the flow-control window. |
| Prompt end of the subscription | `internal/world/events.go` | the event writer also ends when its connection says the client has gone (`CloseNotify() <-chan struct{}`, implemented only by the bridge's in-process connection). A TCP connection has no such method, so plain HTTP is unchanged (the next failed write, at most the 20 s keepalive, as before). |
| Wiring | `cmd/aiagent/relay_noise.go`, `startnoise.go` | `--relay-noise` passes `FiberStream(app, "localhost")` as `Options.Stream`; `startRelay` returns the runtime so a test can check it. |
| Mux PING | `internal/relaymux` (`Limits.PingInterval`, 30 s) | plan 4.3, "mux PING every 30 s while any stream is open": either side sends a PING (8-byte counter) at the interval while it has an open stream, none when idle. A missing PONG does nothing by itself (the plan says nothing more); the idle timers below decide. |

### Back-pressure and the memory bound (per event stream)

A device that does not read stops crediting its stream window, so the server's `Stream.Write` blocks once 64 KiB
(the stream window) are in flight. The pump keeps reading the service's stream into a queue of at most
`streamQueueBytes` = 64 KiB (plus one 4 KiB read buffer). Bytes count against the queue until the mux has accepted
them, slice by slice (4 KiB): a chunk that is half inside the stream window does not shrink the queue by that half
(before this fix it did, so the cancel point moved between 91 and 128 KiB with scheduling). When the next read would pass that, the bridge sends
CANCEL for that stream only (plan 4.3, "a bounded queue per stream, over it: CANCEL that stream"), closes the
body, and the service's subscription ends. Bound per stream on the server: 64 KiB window + 64 KiB queue + 4 KiB
buffer = 132 KiB of payload. Per session: 8 streams, and the mux part is also capped by the 256 KiB connection
window, so at most 256 KiB + 8 x 68 KiB = 800 KiB of payload (goroutine stacks and frame headers not counted).
The world itself keeps at most one pending event per name and session (it coalesces), so it never grows either.
Tests: `TestSlowSSEReaderStallsOnlyItsStream` (bound checked byte for byte, the other stream and a 600 KB
request keep working, the stalled stream ends with CANCEL), mutation check: no queue bound -> red.

### END, ERROR, CANCEL, revoke, close

| Event | Device sees | Service subscription | Test |
|---|---|---|---|
| service ends the stream (30 min max age, token gone, a newer stream of the token took the slot) | END_STREAM, clean EOF | already ended | `TestSSEStreamDeliversEventsAsTheyArriveThenEnd` |
| service's stream fails | stream ERROR `E_INTERNAL` (no text from the service) | closed | `TestSSEUpstreamFailureIsInternalError` |
| device sends CANCEL | - | closed at once (under 1 s, not at the next keepalive); the slot returns when the handler returns | `TestSSEStreamCancel` (40 rounds, five times the slot count), `TestSSEParityWithHTTPOverRealWorld` (counts the world's writers) |
| device revoked | the device first gets `ERROR(0, E_REVOKED)`, then the session ends (W3 review round 1: before it the frame was never sent, only a relay close), never a clean END | closed | `TestSSEDeviceRevokeEndsTheStream` (asserts E_REVOKED), `TestW3RevokeDeliversEREVOKEDToTheDevice`, `TestSSEOverRealWorker` |
| session closed by either side | read error, not EOF | closed | `TestSSESessionCloseEndsTheStreams` |
| device reads too slowly | CANCEL from the server | closed | `TestSlowSSEReaderStallsOnlyItsStream` |
| no event and no keepalive for the idle timeout (5 min) | stream ERROR `E_TIMEOUT` | closed | `TestSSEKeepaliveHoldsTheStreamOpenPastTheIdleTimeout` |

Goroutine and subscription leaks: `leakGuard` (all goroutines back to the start count) on the fake-app tests,
`streamLeakGuard` (no goroutine left in the mux, pump, in-process connection, world writer or watcher) on the
real-world tests (the world service's own background workers, started by `Mount`, never stop and are not counted).

### The stream slot (round 7 rule) and a client that also polls

An event stream is a request whose handler runs for the stream's whole life, so it holds one of the 8 slots of the
session for that long (R7-M1: a slot is held until the handler returns). With one `/events` open, a device has
**7 slots** for `/me` and `/snapshot`; an eighth concurrent request gets `E_LIMIT` (`TestSSEStreamHoldsOneOfEightSlots`).
The world caps a token at 4 event streams (the oldest gives way), so a device that opens more just loses its
oldest stream with a clean END; each still holds a slot until then. A client should open one stream per session.

### Keepalive and idle (plan 4.3 and the round 7 timeouts)

Plan 4.3: "idle stream <= 5 min unless SSE keepalive arrives". The service writes `: ping` every 20 s; that is
DATA on the stream, so it resets the mux idle timer, and the open-but-quiet stream lives
(`TestSSEKeepaliveHoldsTheStreamOpenPastTheIdleTimeout`, idle lowered to 300 ms, four idle periods with only
keepalives). If keepalives stop, the stream ends with `E_TIMEOUT` and its subscription with it. The round 7
connection idle timeout (`relayclient.Client.ConnIdleTimeout`, 5 min of no payload in either direction) is reset
by server-to-device payload alone, so keepalives also keep the relay connection open
(`TestA6OutboundKeepalivesHoldTheConnectionOpen`). The service ends a stream after 30 min anyway (its own max age);
the device reopens it.

### Parity with plain HTTP

`TestSSEParityWithHTTPOverRealWorld` (real `world.Service`, its event hub and a live test session): the HTTP
`/events` and the relay `/events` of the same token get byte-identical `hello` frames and the same `session` event
(same rev) after the session's transcript changes; status, content type and cache-control are equal. Only
Content-Type, Cache-Control and X-Content-Type-Options come back over the relay (the A5 rule), so `Connection`
and `X-Accel-Buffering` are dropped on purpose. End to end over the local Worker: `TestSSEOverRealWorker`
(`wrangler dev --local`): same parity, ten open/cancel rounds (more than the slots), revoke ends a live stream.

## A7: session lifetime (plan 4.5)

A Noise session ends after **24 h, 2^20 frames per direction or 512 MiB**, whichever first, then the client
reconnects with a fresh IK handshake.

| Layer | Rule | Test |
|---|---|---|
| mux `Conn` (`Limits.MaxSessionAge`, `MaxSessionFrames`, `MaxSessionBytes`) | counts frames per direction and wire bytes (outer header + mux frame + tag) of both directions together. A side sends at most `MaxSessionFrames - 1` ordinary frames; the last slot is the closing ERROR. Past any limit: fatal `ERROR(stream 0, E_LIMIT)`, every stream ends, transport and Noise session close (cause `ErrSessionLifetime`). A received frame over the frame or byte limit is refused **before it is decrypted**. The age timer starts at `NewConn`. | `TestLifetimeFramesSentEndsTheSession`, `TestLifetimeFramesReceivedEndsTheSession`, `TestLifetimeBytesEndTheSession`, `TestLifetimeBytesReceivedEndTheSession`, `TestLifetimeAgeEndsTheSession` |
| `relaycrypto.Session` backstop | fixed, not settable outside the package: 2^20 + 16 frames per direction, 512 MiB + 1 MiB of ciphertext in both directions, 24 h + 1 min. Seal and Open refuse past it with `ErrSessionExpired` and close the session; Open refuses before decrypting. It sits a little above the mux so the mux's closing ERROR can still be sealed, and it holds for any other user of a Session. | `TestSessionBackstop*` |
| reconnect | the ended session is uninstalled and the relay connection closed; a fresh IK on a new connection is served from a fresh budget | `TestLifetimeEndThenFreshHandshake` (`NoiseHandler.MuxLimits` lowered) |

Not weakenable from the network: the limits are `relaymux.Limits` (a value above the plan's number is
`ErrLimitRaised`, `TestLifetimeDefaultsArePlanNumbersAndCannotBeRaised`), set only in code; there is no SETTINGS
frame and no frame resets a counter. Counters are `uint64` bounded by the limits (at most 2^20 + 1 frames,
512 MiB plus one frame), so they cannot overflow. Mutation checks done by hand (each went red, then restored):
receive frame check off, send frame check off, send byte check off, receive byte check off, age timer x1000.

## Error codes (what the code speaks)

Mux ERROR codes are pinned to the plan's line in 4.5 by `TestPlanErrorCodeTableMatchesTheCode`
(`internal/relaymux/errcodes_doc_test.go`: every name and number in the doc is a `Code` with that `String`, and
every `Code` is in the doc).

| Code | Scope | New use in A6/A7 |
|---|---|---|
| `E_PROTO` 1 | session | - |
| `E_FLOW` 2 | session | - |
| `E_LIMIT` 3 | stream (9th stream); session (queue overflow, **lifetime reached**) | lifetime end is `ERROR(0, E_LIMIT)` |
| `E_ROUTE` 4 | stream | - |
| `E_REVOKED` 5 | session | ends a live event stream |
| `E_TIMEOUT` 6 | stream | an event stream with no keepalive for 5 min |
| `E_INTERNAL` 7 | stream | the service's event stream failed |

Bridge codes (HTTP envelope in the response body): `AIAGENT_RELAY_ROUTE` 404, `AIAGENT_RELAY_DEVICE_MISMATCH` 403,
`AIAGENT_RELAY_BAD_REQUEST` 400, `AIAGENT_RELAY_NOT_IMPLEMENTED` 501 (only a bridge built without a stream app),
`AIAGENT_RELAY_INTERNAL` 502. CANCEL (kind 4) is not an error code: the server sends it for a slow reader.

## Fail-closed paths of the plan and their tests

| Plan | Path | Test |
|---|---|---|
| 4.1 | bad outer `ver`/`type` or size | `TestWrongHeaderOrSizeClosesTheSession` (mux); the Worker's 1008 is covered in `relay/test` |
| 4.1 | data before a verified handshake (non-empty IK message 1) | `TestReplayedFirstIKMessage` (`ErrEarlyData` case) |
| 4.2 | IK from a device not on the allowlist or revoked | `TestRevokedDeviceCannotIK`, `TestRevokeOverRealWorker` |
| 4.2 | handshake not finished in 10 s | `TestR7HandshakeDeadlineClosesSilentConnection` |
| 4.3 | stream id not odd/increasing, reused, never opened | `TestServerRefusesIdViolations`, `TestSkippedIDsAreRememberedAndBounded` |
| 4.3 | window overrun, credit overflow (`E_FLOW`) | `TestWindowOverrunIsFatal`, `TestWindowUpdateOverflowIsFatal` |
| 4.3 | more than 8 streams (`E_LIMIT`) | `TestMaxConcurrentStreams`, `TestR7CanceledStreamHandlerStillCountsAgainstLimit` |
| 4.3 | slow SSE reader: bounded queue, then CANCEL | `TestSlowSSEReaderStallsOnlyItsStream` |
| 4.3 | first response 30 s, idle stream 5 min (`E_TIMEOUT`) | `TestEveryErrorCodeIsReachable/E_TIMEOUT`, `TestIdleTimeoutAndActivity` |
| 4.3 | peer-provoked frames past the queue | `TestPingFloodFailsClosedInsteadOfGrowingMemory` |
| 4.4 | token not the session device's, root token, route not listed | `TestBridgeRefusalsOverRealWorld`, `TestBridgeRouteAllowlist`, `TestSSERefusalsNeverOpenTheStream` |
| 4.5 | revoke ends live sessions | `TestNoiseHandlerWithBridgeServesMuxAndRevokeEndsIt`, `TestSSEDeviceRevokeEndsTheStream` |
| 4.5 | replayed, reordered, reflected, tampered frame | `TestReplayedFrameRejected`, `TestReorderedFrameRejected`, `TestReflectedFrameRejected`, `TestTamperedFrameRejected`, `TestReplayedAndReorderedWireClosesTheSession`, `TestTamperedWireClosesTheSession` |
| 4.5 | session lifetime | the A7 table above |
| 4.2 | handshake caps (5 messages per connId, one pairing in flight, 8 unfinished) | **not covered**: these belong to pairing over the relay (slice A3), which is not wired in `relayclient` yet |

## What a client (web, app) must do

- Open at most one `/events` per session. It holds one slot; `/me` and `/snapshot` share the other 7.
- On `E_LIMIT` for a stream (or `ErrTooManyStreams` from its own mux), retry later with backoff (1 s, doubling,
  at most 30 s). A canceled stream's slot comes back only when the server's handler returns.
- Read the event stream continuously. A stream the client does not drain is canceled by the server (CANCEL); reopen
  it when ready. A clean END (the service's 30 min max age, a token change) or `E_TIMEOUT`: reopen.
- On a session `ERROR(0, E_LIMIT)` (lifetime reached; Go: `relaymux.ErrSessionLifetime` on the server side, the
  code `E_LIMIT` on the device), open a new WebSocket, run a **fresh IK handshake**, replay idempotent GETs and reopen
  `/events`. A client may also reconnect on its own before 24 h. `E_REVOKED`: stop and pair again.
- WebSocket close 1013 (relay budget): back off, then reconnect with IK.
- Answer PING with PONG (any mux implementation does).

## Vectors

`internal/relaycrypto/testdata/vectors.json` is **not changed**. The plan's SSE transcript (`GET /events`, three
events, ping/pong, CANCEL) already exists from V1 (`transcripts.sse_three_events_then_cancel`), and A6 adds no new
frame layout. Lifetime limits, PING timing and back-pressure are behaviour, not byte-level vectors
(`docs/V6_VECTORS.md`, "Not covered"); `TestVectors` still reproduces the file byte for byte.

## [proposal] choices where the plan is open (stricter reading; veto any)

1. **512 MiB counts both directions together**, wire bytes. The plan says "2^20 frames per direction or 512 MiB";
   per direction would allow up to 1 GiB per session.
2. **Lifetime end is `E_LIMIT` at stream 0.** The plan names no code; a new code would change the table and the
   decoders (codes outside 1..7 are refused). Clients tell it from a queue overflow only by context.
3. **Bridge queue 64 KiB per event stream**, then CANCEL. Events are small (under 200 bytes); 64 KiB is hundreds
   of events behind.
4. **PING from both sides** while a stream is open; nothing happens on a missing PONG.
5. **A stream's idle timer counts keepalives** (they are DATA), so "unless SSE keepalive arrives" holds.

## Questions for the owner

1. Is 512 MiB per session (both directions) the intended reading, or per direction?
2. Should a lifetime end get its own code (`E_EXPIRED`=8) so a client can reconnect silently? That changes the
   plan's table, the vectors and every decoder.
3. Should a missing PONG end the session (for example after 2 intervals), or is the relay's close plus the idle
   timers enough?
4. Should the handshake caps of 4.2 be done with A3 (pairing over the relay), as assumed here?

## Not verified

- The world's event stream through `FiberStream` was tested with `fiber.Config{Immutable: true}`, not with the
  service's full config (`ReadTimeout` 30 s, `WriteTimeout` 60 s); the event writer sets its own write deadline on
  every write, which the in-process connection honours, but a run of more than 60 s through `serve` was not done.
- No long run: a real 24 h session, 2^20 real frames and 512 MiB were only reached with lowered limits.
- No run against the preview Worker or a phone; only `wrangler dev --local` and in-memory transports.
- One unexplained failure of `go test -race ./internal/relayclient` during development, under parallel package
  load (output lost); it did not come back in 4 single runs, 3 parallel runs and a stress run (5 x `-cpu 1,4`
  under load).

## Revoke delivery (W3 review round 1)

`NoiseHandler.RevokeDevice` now revokes first (`Server.RevokeDeviceDeferred`: allowlist, pending pairing and store change at
once, so a new IK of the device is refused from that moment), then calls `relaymux.Conn.Revoke()` on every mux of the device,
which seals `ERROR(0, E_REVOKED)` and ends the session, waits for the mux to finish (at most 2 s, `revokeNotifyGrace`), and only
then closes the Noise sessions and the relay connection (`CloseConn`). A device that does not read, or a failed delivery, delays
only the teardown of its own session by that bound; it never delays or skips the revoke. The Worker relays server frames in
order, so the frame reaches the device before the relay's close or deny 1008 (`relay/test/w3-fifo.test.ts`). A web client
treats E_REVOKED, close 1008 and HTTP 401/403 as revoked.
