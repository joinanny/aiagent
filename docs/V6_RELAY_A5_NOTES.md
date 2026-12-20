# V6 relay slice A5: the HTTP bridge and `--relay-noise`

Status: branch `feat/relay-a5-bridge` (from main d69fbc3). Gate G1 is NOT passed: test payloads only,
nothing here is wired for real customer data. AI-assisted work, not an independent cryptographic audit.

## Flag

`aiagent serve --relay-url wss://... --relay-noise` (or `AIAGENT_RELAY_NOISE=1`). **Default OFF.** With the flag
off, `startRelay` calls `relayclient.Start` exactly as before A5: no Noise identity, no `relay-devices.json`, no
bridge, no hook on `world.Store`, no extra network. `--relay-noise` needs `--relay-url`, refuses `--relay-echo`,
and refuses a `--relay-server-id` that is not the identity's own id (leave it empty).

## What the bridge does (`internal/relayclient/bridge.go`)

- Allowlist, matched byte for byte: `GET /me`, `GET /snapshot`, `GET /events`. The client's bytes never reach the
  app's router; the app is called with a fixed path from the table. Anything else (other method, other path,
  query, trailing slash, encoded or case variants) is 404 `AIAGENT_RELAY_ROUTE`.
- `/events` was 501 `AIAGENT_RELAY_NOT_IMPLEMENTED` until slice A6; it is now a live stream (`V6_RELAY_A6_A7_NOTES.md`).
- Token binding first (`CheckTokenBinding`): the `X-Aiagent-Token` must be the token the Noise session's device
  was paired with, else 403 `AIAGENT_RELAY_DEVICE_MISMATCH`. The root admin token, another device's token, no
  token and a revoked device all end here, before any handler runs. Over plain HTTP nothing changes.
- Only the token (exactly once) and Accept (at most once) are forwarded; Host and `X-Forwarded-*` are dropped.
  A GET with a body is 400. Only Content-Type, Cache-Control and X-Content-Type-Options come back.
- Revoking a world device (`world.Store.OnDevicesRevoked` -> `DeviceRevoker`) ends the device's live relay
  sessions (mux closed, relay socket closed) and a request in flight delivers nothing.
- Logs carry a 8 character hash prefix and error classes only; never a token, header or payload.

## Tests

`bridge_test.go` (allowlist, binding, header rules, log hygiene), `bridge_parity_test.go` (status and body equal
over HTTP and bridge on the real world; root, other-device and revoked-device refusals), `bridge_mux_test.go`,
`bridge_wire_test.go` (revoke closes the session; revoke in flight), `startnoise_test.go`,
`e2e_bridge_test.go` (real Worker, `wrangler dev --local`; `AIAGENT_REQUIRE_WRANGLER=1` makes a skip a failure),
`cmd/aiagent/relay_noise_test.go` (flag off opens no connection and adds no hook).

## Round 7 (AI-assisted review, not an independent cryptographic audit; reviewer not recorded in this file or in the commits)

Report: no High, 2 Medium, 2 Low. Each finding below was checked against the code, then given a failing test
before the fix. The relay is still not wired for real data (gate G1; `--relay-noise` default off).

- **M1, handlers outlive their stream slot (fixed).** `endLocked` removed a canceled stream from `c.streams` at
  once, but its app handler (fiber `app.Test`, up to 30 s, ignores the context) kept running, so OPEN+CANCEL
  loops ran far more than 8 requests at once. `relaymux.Conn` now counts handlers that have not returned
  (`running`) and refuses a new stream with `E_LIMIT` while `running` or the open streams reach `MaxStreams`; the
  slot comes back when `serve` returns. Tombstones and ERROR codes are unchanged. `FiberApp` also returns the
  context error before calling the app when the context is already canceled. Tests:
  `TestR7CanceledStreamHandlerStillCountsAgainstLimit`, `TestR7SlotFreedWhenHandlerReturns`
  (`internal/relaymux/runslot_test.go`), `TestR7FiberAppSkipsCanceledContext`.
  Semantics (follow-up): a canceled stream's slot comes back when its handler returns, not at CANCEL. A client
  that cancels and re-opens faster than the handlers wind down gets `E_LIMIT` once 8 handlers are still running,
  even with one stream open; it retries after the refusal. No grace period (it would reopen the hole). The
  existing `TestOpenAndCancelManyTimesDoesNotLeak` assumed an instant slot and failed 100 of 100 runs under CPU
  load (`-cpu 1`, 10 busy processes) with `E_LIMIT`; it now waits for the handler to return, and
  `TestR7QuickCancelReopenIsRefusedWhileHandlersLinger` pins the behavior.
  Not fixed: a handler that is already inside `app.Test` still runs to its own end (a goroutine cannot be killed);
  the bound is now 8 per session, not unbounded.
- **M2, no handshake or idle deadline (fixed on the Go side).** `relayclient.Client` has `HandshakeTimeout`
  (default 10 s, plan 4.2) and `ConnIdleTimeout` (default 5 min, the plan's idle-stream bound 4.3). They apply to
  a handler that implements `HandshakeReporter` (`NoiseHandler.Established`): a relayed connection with no
  completed handshake after 10 s, or an established one with no payload in either direction for 5 min, is closed
  through the normal `dropConn(..., notify=true)` path (handler `Closed`, relay told `close`). Traffic in either
  direction resets the idle timer. The echo handler has neither. Both values are `relayclient.Options` fields.
  Tests: `TestR7HandshakeDeadlineClosesSilentConnection`, `TestR7IdleTimeoutAfterHandshake`,
  `TestR7TrafficResetsIdleTimer`, `TestR7NoDeadlineForHandlerWithoutHandshake`,
  `TestR7NoiseHandlerReportsEstablished` (`internal/relayclient/deadline_r7_test.go`).
  **Worker side: no change made.** The Worker cannot tell a handshake from garbage (it never sees a key), so the
  deadline belongs to the server that holds the key; the Go server tells the Worker to close the socket. Residual:
  while no server is connected to the room, device sockets are not closed by anything (the Worker has no alarm or
  idle timer), but then they are also not served. A Worker alarm that closes a device socket with no server
  attached would be a small relay change (test-first under `relay/test`, deployed by the owner with
  `npx wrangler deploy`); it is recorded here, not done.
- **L1, CLI revoke does not reach the running service (fixed).** `aiagent rotate-token|enable|disable` builds its
  own `world.Store` without `OnDevicesRevoked`. `world.Store` now remembers the device list it last saw or wrote;
  a reload (`Load`) that finds devices gone which this process did not itself remove calls `OnDevicesRevoked`
  once (outside the lock). With the relay on, `serve` re-reads the switch file every 2 s (`watchState`, a stat
  unless the file changed), so the relay device is revoked and its Noise session closed without waiting for an
  HTTP request. Tests: `TestExternalWriteTellsTheDevicesHookOnNextLoad` (rotate-token, disable),
  `TestOwnWriteIsNotAnnouncedTwice`, `TestExternalAddIsNotARevoke` (`internal/world`),
  `TestWatchStateTellsHookAboutCLIRotate` (`cmd/aiagent`). Residual: up to 2 s between the CLI and the
  revoke; a device already removed from the state file before `serve` started is not seen (no baseline).
- **Left for later:** L2 (session lifetime, the existing slice A7) and A8 (Worker key binding), see
  `V6_RELAY_PHASE1_BACKLOG.md` section 6.
