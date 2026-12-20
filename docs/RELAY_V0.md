# Relay v0 client (prototype)

Status: prototype. Off by default. **Not end-to-end encrypted. Test payloads
only.** Transport contract: `42-relay-v0-transport.md` (marketing folder).
Encryption (Noise) is a later step and must be reviewed before any real data.

## What it is

An outbound WebSocket from `aiagent serve` to a relay Worker, so a phone could
later reach a home server without an inbound port. v0 only proves routing,
reconnect and cost on a real network.

- Dials `wss://<relay>/v0/server/<serverId>` with header `X-Relay-Server-Key`
  (64 hex). The key is made with `crypto/rand` on first use and stored in
  `<state-dir>/relay-server.key` with mode 0600. A key file readable by others,
  or malformed, is refused. The key is never logged.
- Reconnects with exponential backoff and jitter, uniform in
  `[1 s, min(1 s * 2^n, 60 s)]`; the count resets after a connection lasted
  more than 60 s.
- Sends text `ping` every 30 s and drops the connection (then reconnects)
  after 90 s without any frame from the relay, `pong` or data. The contract
  says "no pong in 90 s"; any frame counts here on purpose: a frame that
  arrives proves the relay and the path are alive just as well as a `pong`,
  and a `pong` can queue behind data on a busy socket, so counting only
  `pong` would drop healthy, busy connections.
- On connect sends `{"op":"allow","devices":[...]}` (empty in v0).
- Binary frames are `connId` (4 bytes, big endian) + payload, payload at most
  64 KiB both ways. An oversize inbound frame drops the relay connection; an
  oversize reply closes that one relayed connection (`{"op":"close"}`).
- Each relayed connection (from `{"op":"open"}`) has its own bounded queue
  (16) and worker. A full queue closes that connection only; the read loop
  never blocks. At most 16 open connections.
- The only handler is `EchoHandler`, behind `--relay-echo`. Without it the
  client keeps the connection and serves nothing. It has no access to the API,
  sessions, shell or files.
- Runs in its own goroutine; a down relay never delays or stops local serving.
  Each failed attempt logs one line (no key, no payload).

Known limit: a handler stuck inside `Serve` cannot be interrupted, so stopping
waits for it. The echo handler never blocks.

## Flags (`aiagent serve`)

| Flag | Meaning |
| --- | --- |
| `--relay-url` | `wss://host` (or `ws://127.0.0.1` / `ws://localhost` for tests). Empty = relay off. See "URL rules" below. |
| `--relay-server-id` | 26 characters of `[a-z2-7]`; required with `--relay-url`. |
| `--relay-echo` | Echo every relayed payload back (test only). |
| `--relay-noise` | Relay v1, slice A5: serve `GET /me`, `/snapshot`, `/events` over Noise through the HTTP bridge (also `AIAGENT_RELAY_NOISE=1`). Default OFF; test payloads only until gate G1; see `docs/V6_RELAY_A5_NOTES.md`. |

Invalid values stop start-up with a clear message.

### URL rules

The contract says "outbound WSS 443 only". The client does not pin the port:
`wss://` on any port is accepted (443 when none is given), because TLS is what
protects the key header and a self-hosted relay may sit on another HTTPS port.
Plain `ws://` is accepted only for a loopback host (`127.0.0.1`, `localhost`,
`::1`) and exists for local tests such as `wrangler dev`; it is never a
production setting.

### Server key file

Created once, with a temp file (0600) that is hard-linked into place, so two
starts racing on a fresh state dir both read the same complete key.

## Relay limits (Worker side)

### Device cap under concurrent upgrades

At most 8 device sockets per server (`MAX_DEVICES`); the 9th upgrade is 429.
Admission holds when many upgrades arrive at once because the Durable Object
awaits only its own storage between the cap check and `acceptWebSocket`, and
the input gate keeps other events out during those awaits. Any other await
there (a timer, a `fetch`) would open the gate and let more than 8 in; the
test `concurrent device admission` (12 upgrades with `Promise.all`, exactly 8
accepted, every connId unique) fails if that happens. It was checked by
inserting a 5 ms timer there: 12 of 12 were accepted.

### Flood budget

Two bounds, because the runtime cannot be relied on to report a slow peer.
`WebSocket.bufferedAmount` is in `@cloudflare/workers-types`, but on a socket
accepted by the Durable Object it was `undefined` in the workerd under
`@cloudflare/vitest-pool-workers` 0.22.0 (miniflare 5.20260815.0-alpha) and is a climbing number
in workerd 1.20261129.1 (under `@cloudflare/vitest-plugin` 1.10.2), both at
compatibility date 2026-08-01. Cloudflare documents no per-socket send buffer
limit, and what production reports was not measured.

1. Always: the relay counts what it forwards, per socket and direction, in a
   fixed 10 s window kept in the socket attachment (it survives hibernation):

| Socket, direction | Budget per 10 s | Over budget |
| --- | --- | --- |
| Device to relay (`up`) | 256 frames or 4 MiB | that device closes with 1013 |
| Relay to device, from the server (`down`) | 256 frames or 4 MiB | that device closes with 1013 |
| Server to relay (`up`, binary and control text) | 2048 frames or 32 MiB (8 devices x the device budget) | the server closes with 1013 |

2. When `bufferedAmount` is a number: before forwarding, a device with more
   than 1 MiB (`MAX_QUEUED`, 16 full frames) waiting, or the server with more
   than 8 MiB, is closed with 1013 and the frame dropped. The window alone
   would let a peer that never reads collect 4 MiB every 10 s without end.

The frame that goes over, and every later frame in the same window, is
dropped, not forwarded. The server is told `{"op":"closed"}` for a device
closed this way, as for any other close. 1013 means "try again later": the
client reconnects with its normal backoff. A window starts with the first
frame after the previous one ended; a burst at a window edge can therefore
reach twice the budget in a short time, which is accepted for v0.

Why these numbers: v0 carries echo and test traffic only. 256 frames per 10 s
is about 25 frames per second per device, far above an interactive echo; 4 MiB
per 10 s is 64 full 64 KiB frames, about 400 KiB/s per device. The server
budget is the sum of 8 devices: it trips only if the server sends more than
all 8 devices could each take (control text and frames for unknown connIds
count too). The 1 MiB queue cap matches the Go client's own queue of 16
frames per connection, which stays the first limit on the home server side.
Raise the numbers only with a measurement from a real relay.

## Local echo test

1. In the relay branch: `cd relay && npx wrangler dev` (default `http://127.0.0.1:8787`).
2. `aiagent serve --relay-url ws://127.0.0.1:8787 --relay-server-id abcdefghijklmnopqrstuvwxyz --relay-echo`
3. Connect a test device socket to
   `ws://127.0.0.1:8787/v0/device/<serverId>` offering the subprotocols
   `aiagent.relay.v1, aiagent.device.<64 hex>` (ADR 0003; `internal/relayclient.DialDevice`) while a pairing
   window is open (or after the hash is in the allow list), send a binary
   frame, and expect the same bytes back.

## Measurements to record

DO duration, WebSocket messages, reconnects, p50/p95 round trip (echo), idle
duration, payload sizes; date the Cloudflare pricing used. Do not claim any
per-day duration figure without measurement.

## Not verified

No real relay and no real network were available when this was written; tests
use an in-process WebSocket server.
