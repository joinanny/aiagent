# V6 relay slice A2: the mux layer (`internal/relaymux`)

Status: built on branch `feat/relay-mux-a2` (from main 3ccc39c), after slice V1 (vectors v2).
Server-side Go only. **Not wired** into `relayclient`, `NoiseHandler` or `cmd/aiagent` (slice A5 does
that). No pairing, no app, no Worker, no login or paywall contract change. Gate G1 applies: test
payloads only. AI-assisted work, not an independent cryptographic audit.

## What it is

A multiplexing layer inside one Noise session (plan 4.3 to 4.5): many request/response streams over
one ordered, authenticated message pipe, with flow control and fail-closed error handling. It uses
no cryptography of its own: sealing goes through `relaycrypto.Session` (`SealAD` / `OpenAD`, added in
V1), reached through the small `Sealer` interface, so the package imports neither `relaycrypto` nor
`noise` outside its tests.

Files: `frame.go` (codec, the fuzz target), `limits.go`, `conn.go` (session, reader, writer, frame
dispatch), `stream.go` (stream API and lifecycle). Tests: `frame_test.go` (+ fuzz), `conn_test.go`,
`e2e_test.go` (real Noise session, V1 transcripts), `harness_test.go` (in-memory transport, raw peer,
goroutine-leak guard).

## Wire (what a message looks like)

```
WebSocket binary payload = 01 10 || AEAD(mux frame)      AD of the AEAD = the two bytes 01 10
mux frame                = kind(1) streamId(4, BE) flags(1) body
```

| Kind | Name | streamId | flags | body |
|---|---|---|---|---|
| 1 | HEADERS (the first one on a stream is the OPEN) | odd, client-chosen | bit0 END_STREAM | 1..8192 bytes (JSON, opaque here) |
| 2 | DATA | odd | bit0 END_STREAM | 1..65000 bytes; empty only with END_STREAM |
| 3 | WINDOW_UPDATE | 0 = connection, odd = stream | 0 | u32 credit, 1..2^31-1 |
| 4 | CANCEL | odd | 0 | empty |
| 5 | ERROR | 0 = fatal for the session, odd = that stream | 0 | u32 code 1..7 |
| 6 | PING | 0 | 0 | 8 opaque bytes |
| 7 | PONG | 0 | 0 | the same 8 bytes |

The brief named the frame types OPEN, DATA, WINDOW_UPDATE, CANCEL, END, ERROR. The plan has no OPEN or
END kind: **OPEN is the first HEADERS frame of a stream and END is the END_STREAM flag** (as in plan 4.3).
Any frame that breaks a rule in the table (`docs/V6_VECTORS.md` lists the classes) is refused by
`DecodeFrame`/`Frame.Append`; the same vectors V1 wrote pass through the decoder (`TestDecodeFrameVectors`).

## Limits (plan numbers; a caller may only lower them, a higher value is `ErrLimitRaised`)

| Limit | Default | Where enforced | Test |
|---|---|---|---|
| frame body | 65000 | decoder (hard) and `MaxFrameBody`; Write splits | `TestFrameBodyCapSplitsWritesAndRefusesOversize`, vector `oversize_body` |
| open streams per session | 8 | server: E_LIMIT on that stream; client: `ErrTooManyStreams`, no id spent | `TestMaxConcurrentStreams`, `TestClientOpenRefusesBeyondMaxStreams` |
| stream window | 64 KiB | exact accounting both ways; overrun is E_FLOW, fatal | `TestStreamWindowStallsTheSenderExactly`, `TestWindowOverrunIsFatal` |
| connection window | 256 KiB | same | `TestConnWindowIsSharedByStreams`, `TestWindowOverrunIsFatal` |
| header bytes | 8 KiB | E_LIMIT on that stream (session survives) | `TestHeaderBytesLimit` |
| request body | 64 KiB | server: E_LIMIT on that stream | `TestRequestBodyLimit` |
| queued frames | 1024 | frames a peer can provoke (PONG, refusals, credits) over the cap fail the session (E_LIMIT) | `TestPingFloodFailsClosedInsteadOfGrowingMemory` |
| remembered reset ids | 256 | FIFO; an evicted id's late DATA is E_PROTO | `TestTombstonesAreBounded` |
| first response | 30 s | server: E_TIMEOUT | `TestEveryErrorCodeIsReachable/E_TIMEOUT` |
| idle stream | 5 min | any frame on the stream resets it | `TestIdleTimeoutAndActivity` |

`TestLimitsCanOnlyBeLowered` also pins the defaults to plan 4.3.

## Error codes (plan 4.5) and how each is reached

| Code | Scope | Reached by (test) |
|---|---|---|
| E_PROTO 1 | session | undecodable frame, bad id order, id reuse, DATA/WU/CANCEL for a never-opened id, DATA after END or CANCEL, second HEADERS, bad outer header or size, failed AEAD (`TestServerRefusesIdViolations`, `TestWrongHeaderOrSizeClosesTheSession`, `TestTamperedWireClosesTheSession`, `TestReplayedAndReorderedWireClosesTheSession`) |
| E_FLOW 2 | session | DATA past a window, WINDOW_UPDATE past 2^31-1 (`TestWindowOverrunIsFatal`, `TestWindowUpdateOverflowIsFatal`) |
| E_LIMIT 3 | stream (session when the outbound queue overflows) | 9th stream, big header, big body |
| E_ROUTE 4 | stream | `Stream.Reset(CodeRoute)`: the bridge (A5) uses it for a non-allowlisted path |
| E_REVOKED 5 | session | `Conn.Revoke()` |
| E_TIMEOUT 6 | stream | response and idle timers |
| E_INTERNAL 7 | stream | handler panic, or a handler that returned without sending HEADERS |

Fail closed: every session-scope error clears the outbound queue, sends one connection-level ERROR,
closes the transport and the Noise session (`Sealer.Close`), cancels every stream context, and makes
every blocked `Read`/`Write`/`Header`/`Open` return an error that carries the code (`CodeOf`).
A received connection-level ERROR closes the session without an echo.

## Stream ids and closed streams (T1 lessons)

- The client allocates 1, 3, 5, ... ; `Open` never reuses and never wraps (`ErrStreamIDsExhausted` after
  4294967295; a new session is needed). The server accepts an OPEN only if its id is odd and above
  every id seen. A finished or reset id never comes back (`HEADERS`/`DATA` for it is E_PROTO).
- Late frames that legitimately cross a local reset (DATA, response HEADERS) are dropped, but only for ids
  in a bounded tombstone set and with the connection window still credited, so the window cannot leak.
  Late WINDOW_UPDATE, CANCEL and ERROR for an id that is already closed are ignored (cannot change state);
  for an id never used they are E_PROTO.
- One mutex guards all state; a `closed` flag is checked on every path; handlers get a context that is
  canceled when the stream ends in any way (reset, cancel, timeout, session end).

## Round 2 review fixes (R2_FINDINGS.md)

- A2-01: every enqueue path is held to `MaxQueue` (handler ERROR/END/CANCEL included); past it the session
  fails closed (E_LIMIT). DATA and new streams stop earlier (`roomLocked`, a reserve of min(MaxQueue/4,
  2 x MaxStreams) frames) so a healthy session keeps room for control frames.
- A2-02: on a client, CANCEL after a complete response (END received) only stops the upload (Write returns
  `ErrCanceledByPeer`); the buffered response is kept and readable. A CANCEL before the response ended, and
  any CANCEL on a server, still aborts the stream.
- A2-03: reading a finished or ended stream no longer re-arms its idle timer.
- A2-04: HEADERS larger than `min(MaxHeaderBytes, MaxFrameBody)` are refused locally (`ErrHeaderTooLarge`).
- A2-05: a server remembers the ids a new stream jumped over (the V1 vectors skip one, so skipping is
  legal); CANCEL/ERROR/WINDOW_UPDATE/DATA naming one is E_PROTO. At most `MaxTombstones` (256) skipped ids
  are kept; a jump that would exceed that is E_PROTO (a client allocates ids sequentially).

## [proposal] items (my smallest safe choice where the plan is open or inconsistent; veto any)

1. **Header is 6 bytes**, not the plan's former "7-byte mux header" sentence (the layout table in 4.3 has 6; the plan prose was corrected in round 2, A2-06).
   Max body stays 65000 (fits in a 65535-byte Noise message with room).
2. **AD of DATA = the outer header bytes `01 10`** (plan 4.1 proposal), implemented and in the vectors.
   Version 1 frames (empty AD) are refused by a v2 receiver.
3. **ERROR body is exactly a u32 code**, no text, so no peer-controlled string is stored or logged.
   Stream id 0 is fatal, odd id aborts one stream. E_PROTO, E_FLOW, E_REVOKED (and a queue overflow,
   E_LIMIT) are fatal; the others abort a stream.
4. **Connection window is credited on receipt, the stream window on consumption.** Plan 4.3 says both
   after consumption. With 8 streams of 64 KiB and a 256 KiB connection window, four stalled readers would
   use up the connection window and stop everyone; the brief asks that a slow reader stalls only its own
   stream. Unread request payload is bounded by `MaxStreams x StreamWindow` = 8 x 64 KiB = 512 KiB (twice
   the connection window, which is why credit on receipt matters), NOT by 64 KiB. That is payload only:
   every chunk also costs a slice header and an allocation, and a peer can send one-byte DATA frames, so the
   chunk count is bounded by the same 512 K bytes (`TestReceiveMemoryBoundDerivedFromLimits`); queues and
   retired streams add to it (bounded by `MaxQueue` and the 5 min idle timer). The connection window remains
   an exact in-flight cap, and overrunning it is E_FLOW.
5. **Credits are sent in batches of at least half a window** (32 KiB stream, 128 KiB connection), because
   the relay budget is 256 frames per 10 s. The sender can always use at least half a window.
6. **Windows are protocol constants, not negotiated** (no SETTINGS frame): both ends must run the same
   numbers; tests lower both ends together. A mismatch shows up as E_FLOW.
7. **Handler contract:** returning ends the response (END_STREAM), cancels an unfinished request body, and
   is E_INTERNAL if no HEADERS was sent. WriteHeaders is once only.
8. An empty DATA without END_STREAM is refused (a free no-op flood); WINDOW_UPDATE of 0 is refused.
9. PING is answered with PONG; PONG is accepted and ignored.

## Not done in A2 (on purpose)

- Not wired into `NoiseHandler`/`relayclient`/`cmd/aiagent` (A5). No JSON parsing of HEADERS bodies, no
  GET-only or route allowlist, no token or device check (A5).
- No sending of PING and no 30 s keepalive timer; no lifetime limits of 24 h / 2^20 frames / 512 MiB (A7).
- No policy for "slow SSE reader: bounded queue, then CANCEL": `Write` blocks on the window; the caller
  (A6) must wrap it. The idle timer is the backstop.
- No pairing (IKpsk2, SAS); no idempotency; mutation methods are not the mux's business (G2).
- The decoder is fuzzed alone (`FuzzDecodeFrame`); the Conn state machine is covered by tests and
  `-race`, not by a stateful fuzzer.
- A handler that ignores its context keeps `Conn.Done()` from closing; documented on `Handler`.

## How to run

```
go test -race ./internal/relaymux ./internal/relaycrypto
go test -fuzz=FuzzDecodeFrame -fuzztime=60s -run '^$' ./internal/relaymux     # seeds in testdata/fuzz
```

Mutation checks done by hand (each went red, then the code was restored): stream window check off,
connection window check off, id reuse allowed, send ignores the stream window, send ignores the connection
window, no AD on write, WINDOW_UPDATE overflow unchecked, tombstones never evicted, idle timer never reset,
request body limit off.
