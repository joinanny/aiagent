# V6 relay slice G2: mutations over the relay

Status: built on branch `feat/relay-g2`, second review done, fixes in progress (AI-assisted review, not an independent audit). The owner
approved building G2 on 2026-12-16 (G1 signed the same day). Code: `internal/relayclient/bridge_mutate.go`,
`bridge.go`; tests: `bridge_g2_test.go`, `bridge_g2_wire_test.go`. Nothing here was run against a real Worker or a
real phone.

## 1. Which routes may mutate

Rule: a route is on the relay list only if it is in `deviceRoutes` (`internal/world/devicegate.go`), is part of
everyday work in the app, and is not machine-level. The list is method plus an anchored regex, no wildcard, no query
string, ids bounded (`[A-Za-z0-9-]{1,64}` for sessions, no leading dot for reviews). The app path is the validated
client path, so no unvalidated byte reaches the router.

| Route (POST) | Kind | Cap |
|---|---|---|
| `/messages`, `/sessions` | JSON | 1 MiB |
| `/sessions/{id}/(message\|answer\|stop\|model\|mode\|keys\|resume\|pending/cancel)` | JSON | 1 MiB |
| `/reviews/{id}/(compose\|decision)` | JSON | 1 MiB |
| `/push/devices`, `/push/devices/remove` | JSON | 1 MiB |
| `/uploads` | raw bytes | 4 MiB (relay cap) |

Excluded on purpose: `/relay/bind-proof` (keeps its own `X-Aiagent-Via-Relay` check, so it is refused twice),
`/tokens*`, `/connect/*` (pair, devices, revoke), `/login-qr/*`, `/sessions/{id}/admin`, `/sessions/{id}/sent/*`,
`/pm/*`, `/tasks*`, `/missions`, `/runs/*`, `/rules/*`, `/accounts*`, vault, update, policy, rooms, `PUT`/`DELETE`
(faces) and `/reviews/{id}/view`. They stay on direct HTTP. The bridge adds no privilege: the request goes through
the same fiber handler chain, so `deviceMay`, the role gate (a user's phone stays held to `userRoutes`), audit and
every handler limit apply exactly as for direct HTTP. The bridge sets `X-Aiagent-Via-Relay: 1` on every request
and drops every client header except the token, `Accept`, `Idempotency-Key` and `X-Upload-Hint`; `Content-Type` is
set by the bridge per route, never taken from the client.

Headers: a mutation that carries any `X-Aiagent-*` header other than the token is refused `400
AIAGENT_RELAY_HEADER_UNSUPPORTED` (for example `X-Aiagent-As`, `-Creator`, `-Max-Sessions`, `-Remote-*`, `-Forwarded`,
`-Client`), because dropping it silently would run the request against the default room. GET routes keep dropping
unknown headers silently (slice A5 behaviour, pinned by a test).

Not in this slice (stays direct): reads other than `/me /snapshot /events` (for example
`GET /sessions/{id}/messages`, `GET /uploads/{name}`, `GET /reviews`), a room named with `X-Aiagent-As`, and query strings. A phone that needs them still needs a direct connection until a read slice.

## 2. Idempotency

Every mutation over the relay carries `Idempotency-Key: <8..64 of A-Za-z0-9_->` exactly once. A missing or malformed key is
`400 AIAGENT_RELAY_IDEMPOTENCY_KEY`; a doubled key header is `400 AIAGENT_RELAY_BAD_REQUEST` for every mutating route, before the body is read and before
the app runs. For messages the app reuses its `sendId` as the key (`sendIDRE` in `internal/world/sendonce.go` is a
subset of the key charset); the world's own sendId table stays on as a second layer.

The host keeps, per device (the Noise session's `deviceHash`, never a client value), an entry
`(route path, key) -> (sha256(hint, body), status, headers, answer)` for 15 minutes from the answer.

| Arrives | Result |
|---|---|
| new key | claim it, run the app once, store the answer |
| same key, same body hash, finished | replay the stored answer (header `idempotent-replay: true`), app not called |
| same key, same body hash, still running | wait for the first (up to 25 s, under the mux's 30 s cut), then replay; if it is still running, `429 AIAGENT_RELAY_BUSY` and the retry comes later |
| same key, different body (or upload hint) | `409 AIAGENT_RELAY_IDEMPOTENCY_CONFLICT` |
| same key, same body, but the answer was over 64 KiB | `409 ..._NO_REPLAY` (it ran; the host does not run it again) |
| first try refused before it claimed the key (413, 408, bad body) | nothing was claimed, a retry runs |
| first try claimed the key but was revoked or canceled before the app was called | the claim is dropped; a retry runs |
| the app was called (whatever happens to the stream after) | the claim is kept and the answer stored (502 stored as a no-answer marker if the app failed); a retry never runs it again |
| the same request more than 15 minutes later | the key is gone and the request runs again (a retry window of 15 min is all the host promises) |

Answers 401, 403 and 429 mean the app did not act, so they are not stored and a retry runs. Every other answer,
a 5xx and a bridge 502 included, is stored, because the action may have happened: a retry must not run it twice.
The cost is that a transient 5xx is replayed for 15 minutes; the app then sends a new key.

Bounds: 1024 entries and 2 MiB of stored answers per device (answers over 64 KiB are not stored). An unexpired key
is never forgotten: when the stored answers pass 2 MiB the oldest are cut down to a tombstone (hashes only), and a
retry of such a key is `409 NO_REPLAY`, never a second run; at 1024 live keys a new key is `429 AIAGENT_RELAY_BUSY`
until the oldest expires. Expired entries of every device are swept on every call. One device cannot squeeze
another out. Entries of a device are dropped when it is revoked (`NoiseHandler.RevokeDevice`, called again after the
sessions are closed), and an answer that lands after the drop is not kept.

Noise and reconnects. The Noise counter and the mux already stop a replayed or reordered frame inside a session
(`TestReplayedFrameRejected`, `TestReplayedAndReorderedWireClosesTheSession`): such a frame closes the session and
never becomes a second request. That does not cover the case that matters: the answer is lost, the phone reconnects
(a fresh Noise session, new stream ids) and sends the request again as a new, valid frame. The key is therefore
stored per device, not per session, so the retry on the new session finds the entry. The app must reuse the same
key and the same body for a retry; a changed body under the same key is a 409.

## 3. Bodies and uploads

- The mux request-body default grew from 64 KiB to 4 MiB + 64 KiB (`relaymux.DefaultLimits`; limits can still only
  be lowered). The bridge applies the real cap per route and answers 413 (`AIAGENT_RELAY_BODY_TOO_LARGE`) at cap + 1
  byte, without running the app. Flow control is unchanged: the bridge reads the stream, each read returns window
  credit (64 KiB per stream, 256 KiB per session).
- Bodies are staged in memory and handed to the app in one piece; there is no temp file, so a failed, aborted or
  revoked upload leaves nothing on disk (the app saves only after it has the whole body and passed its own type,
  zip and size checks, exactly as for direct HTTP, including its 30 uploads a minute and folder quotas). An upload
  buffer is allocated once at the cap (no growth copies). One upload at a time per device and 4 in all
  (`429 AIAGENT_RELAY_BUSY` otherwise); a slot comes back only when the reading goroutine has really ended (a read
  that timed out keeps its slot until its stream ends), so a captured phone cannot hold more than its own slot.
  Memory: the staged body (4 MiB) plus the app's copies (the HTTP request, `c.Body()`, the checks) is about 3 to 4
  times the cap, so up to 16 MiB per upload and about 64 MiB for the 4 slots in the worst case.
- Relay cap for uploads: 4 MiB. The app's own limits still apply (picture 3.5 MB, text 1 MiB, zip 50 MiB), so over
  the relay a zip above 4 MiB is refused with 413; send it over direct HTTP. Why 4 MiB: one 64 KiB stream window per
  round trip moves about 64 KiB / 0.3 s = 218 KB/s at 300 ms RTT, so 4 MiB takes about 19 s (8 MiB would take 38 s).
  At 500 ms RTT (131 KB/s) 4 MiB takes 32 s and still gets a 408; the window of an upload stream was not raised
  (the mux limits can only be lowered).
- Time: JSON body 15 s, upload body 25 s (`408 AIAGENT_RELAY_BODY_TIMEOUT`). The mux ends a stream whose response
  HEADERS are not out 30 s after the request, so the whole upload has to fit in that; a slow link that cannot move
  4 MiB in 25 s gets a 408 and retries (nothing was stored, the key is free). This is a real limit of the design.
- Abort: if the device cancels or the session ends, the stream context ends, the read fails and the app is never
  called; the claim is dropped.

## 4. Revoked device

The token binding is checked first and again after the body is read and any duplicate wait, right before the app
runs. `RevokeDevice` closes the session (the stream contexts end, so a body in progress is abandoned) and drops the
device's keys. A request the app was already running when the revoke landed cannot be taken back (same as direct
HTTP when the token is revoked mid-request); its answer is never delivered because the session is closed.
The world's own device gate also refuses a revoked token.

## 5. Threat model

| Threat | What stops it |
|---|---|
| Replay of a frame (same session) | Noise nonce and mux counter: session closed, no second request |
| Replay of the whole request on a new session (lost answer, or an attacker who cannot forge a frame: none can) | per-device key store: same key and body replays the stored answer, app runs once |
| Duplicate after reconnect | same as above; the key is not tied to the session |
| Same key, different body | 409, first answer untouched |
| Oversized body | per-route cap, 413 at cap + 1, mux per-stream cap 4 MiB + 64 KiB, window credit only on read |
| Slowloris (open a stream, trickle) | body timeout 15 s / 25 s, 408, mux response timeout 30 s, idle 5 min, 8 streams per session |
| Many uploads to exhaust memory | 1 staged upload per device, 4 in all, 4 MiB each, slot held until the read ends |
| Revoked device mid-request | binding checked again before the app; session closed; keys dropped; stream contexts end |
| Cross-device key reuse | key scoped by the session's `deviceHash`: another device with the same key is independent, never a replay of the other's answer |
| Forged marker or headers | the bridge keeps only 4 headers and overwrites the marker; a direct request with the marker to the bind proof is 403 |
| User's phone on an admin route | the app's gate (`deviceMay` + `userRoutes`) answers 403 as on direct HTTP |
| Key store as memory attack | 1024 entries and 2 MiB per device, 15 min TTL, answers over 64 KiB not kept, never evicted before expiry |
| Token of another device or the root token | refused 403 before the body is read (A5 binding) |

## 6. Not verified

No real Worker run (no `wrangler` on this machine), no phone, no soak. The web client and the app do not send
mutations yet; they must add the `Idempotency-Key` header (app change, behind the iOS freeze).

## 7. Second review (AI-assisted, independent reviewer), findings and fixes

Tests are in `internal/relayclient/bridge_g2r2_test.go`. "Red" means the test was run before the fix and failed.

| # | Sev | Finding | Fix | Test (red before fix) |
|---|---|---|---|---|
| 1 | High | A canceled stream while the app ran dropped the claim; the retry ran the action twice | after the app is called the claim is never dropped; the app runs on `context.WithoutCancel` plus its own 30 s deadline; its answer (or a 502 no-answer marker) is always stored | `CancelWhileTheAppRunsNeverRunsTwice` (red: ran 2 times) |
| 2 | Med | at the cap, unexpired keys were evicted and ran again | no eviction of unexpired keys: answers are cut to tombstones (NO_REPLAY), a new key at 1024 entries is 429 | `StoreNeverEvictsAnUnexpiredKey` (red: 50 keys ran again) |
| 3 | Med | one upload semaphore per bridge; slot freed before the reader ended; `io.ReadAll` growth | 1 slot per device + 4 global, released when the reading goroutine ends, buffer allocated at the cap; memory figure corrected (section 3) | `UploadSlotsPerDeviceAndHeldUntilTheReaderEnds` (red) |
| 4 | Med | `X-Aiagent-As` silently dropped | 400 `AIAGENT_RELAY_HEADER_UNSUPPORTED` for any other `X-Aiagent-*` header on a mutation | `HeadersThatChangeMeaningAreRefused` (red) |
| 5 | Low | header map shared between the stored entry and the first caller | copied in `finish`, in the snapshot and in each `Result` | `ReplayDoesNotShareTheHeaderMap` (red: DATA RACE under `-race`, concurrent map writes without it) |
| 6 | Low | a partly read answer was stored as complete | a read error stores a no-answer marker and returns 502; a retry is 409 NO_REPLAY | `PartlyReadAnswerIsNeverStoredAsComplete` (not seen red: the first run ended at the item 5 crash before reaching it; passes now) |
| 7 | Low | expired entries swept only by the same device; revoked device kept memory | every `begin` sweeps all devices; `dropDevice` marks the device so a late answer is not kept, and is called again after the sessions close | `ExpiredEntriesOfIdleDevicesAreSweptAndRevokeWins` (not seen red, same reason) |
| 8 | Low | does the app's wrong-token lockout see one address for every relay request? | Yes: every request through `FiberApp` has the same in-memory peer, so the app's wrong-token counter (`clientAddr`) is one bucket for all relay devices. It counts only requests with a token the world does not know (the bridge already refuses a token that is not the device's own before the app). A valid token is never gated by it, so no device is locked out of its own valid requests; a device whose token the world just revoked can lock out only other wrong-token requests. Not changed. | `WrongTokenLockoutIsNotSharedBetweenDevices` (passes: shows the bucket is reached and another device is still served) |
| 9 | Low | doc and code disagreed (repeated key code, 2 min wait, claims on 413/408, `Do(hasBody)`, 15 min) | doc rewritten (sections 2 and 3); wait is 25 s then 429; `Do` now refuses a mutation (nothing in production calls `Do`, only `DoBody` via the mux handler) | `DuplicateWaitIsBoundedBelowTheMuxTimeout`, `DoNeverRunsAMutation` (not seen red, same reason) |
| 10 | Low | 8 MiB over a 64 KiB window needs about 38 s at 300 ms | relay upload cap lowered to 4 MiB (about 19 s); mux default 4 MiB + 64 KiB | `UploadCapFitsTheStreamWindow` (not seen red, same reason) |

Note: the first run of the new tests stopped at the item 5 test (a `fatal error: concurrent map writes` ends the process), so the tests after it (items 6, 7, 9, 10) were not seen failing before the fix; items 1 to 5 were.
