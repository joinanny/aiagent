# aiagent relay v0 (transport prototype)

> **NOT FOR REAL DATA.** v0 is not end-to-end encrypted, not reviewed for security, and must stay off by default and
> undeployed to any production account. Send dummy/test payloads only. E2EE (Noise IKpsk2) is a separate task (C04).

Contract: `joinanny-marketing/42-relay-v0-transport.md` (controlling). Background: documents 41 and brief section 7.

## What v0 is

A Cloudflare Worker plus one Durable Object per `serverId` (`RelayRoom`, SQLite-backed) that routes opaque binary
frames between one aiagent server socket and up to 8 device sockets, using the WebSocket Hibernation API.
It exists to measure routing, hibernation, reconnect behaviour and cost on a real network.

- `GET /v0/server/{serverId}` (header `X-Relay-Server-Key`: 64 hex). Trust on first use: only the SHA-256 is stored.
  One server socket; a new valid one replaces the old (old closes with 4000). Each server socket gets a
  generation (`serverGen` in storage, `gen` in its attachment); anything a replaced socket still sends is ignored,
  and device frames go only to the socket of the current generation.
- `GET /v0/device/{serverId}` with `Sec-WebSocket-Protocol: aiagent.relay.v1, aiagent.device.{64 hex}` (ADR 0003; the URL carries nothing, `?device=` is 404 unless the Worker var `LEGACY_DEVICE_QUERY="1"`, used by the echo tests only). Admitted if on the allow list or a pairing window is open; else 403 before any socket exists. A pair window ends when the server says (`until` 0 or expiry), when its socket closes, or when a new server socket replaces it.
  Max 8 devices (429). Without a server the device gets text `{"op":"noserver"}` and its frames are dropped.
  `connId` is uint32 and wraps after 4294967295, but an id still held by a connected device is skipped.
- Anything else is 404, validated by regex before a Durable Object is touched. Per-IP connection limit on the
  Worker through a Rate Limiting binding (`CONNECT_LIMIT`, 20 per 60 s). It fails closed: a missing binding or a
  limiter error is 503 with `Retry-After`, and the request never reaches a Durable Object. Tests use a local
  binding with a high limit (`wrangler.test.toml`).
- Frames: device side is payload only; server side is a 4-byte big-endian `connId` plus payload. At most 64 KiB
  (more closes with 1009). Control JSON from the server: `allow` (replace list, at most 100), `pair`
  (`until` at most now+600 s; `0` closes the window), `deny` (`device`: drop one hash from the allow list, close its live
  sockets with 1008, answer `{"op":"denied","device":...}`; idempotent), `close`; control text over 8 KiB closes the server socket with 1009 before it is
  parsed. To the server: `open`, `closed`. Text `ping` is answered `pong` by the runtime auto response without
  waking the object.
- No timers, no polling, no logging of payloads, nothing about payloads is stored. Storage holds only
  `serverKeyHash`, `serverGen`, `allow`, `pairUntil`, `nextConnId`; per-socket metadata is in socket attachments.

One small addition beyond the contract text: when a server socket (re)connects, the DO sends `open` for every device
socket that is still connected, so the server can rebuild its connId table after a reconnect.

## Entitlement and quota (optional, off by default)

With the variable `ENTITLEMENT_PUBKEY` set, a server must present a signed entitlement token (`register` control
message), devices are capped by it, and daily live minutes and monthly upload bytes are counted against the Worker
variables `QUOTA_MINUTES_PER_DAY`, `QUOTA_UPLOAD_MB_PER_MONTH` and `QUOTA_TIERS`. Unset, none of this exists.
Format, behaviour and what is not enforced: `docs/V6_RELAY_QUOTA.md`.

## What v0 is not

Not encrypted (the relay can read frames), no accounts, no push, no production routes or custom domain
(`workers_dev` only), no access to any aiagent API, session, shell or file. Do not point real clients at it.

## Run the tests locally

```
cd relay
npm install
npm test          # vitest inside workerd (@cloudflare/vitest-plugin), no account, no network
npm run typecheck
```

Pinned versions: wrangler 4.135.0, @cloudflare/vitest-plugin 1.10.2 (the renamed
`@cloudflare/vitest-pool-workers`), vitest 4.1.11, typescript 5.9.3,
@cloudflare/workers-types 5.20261201.1 (wrangler 4.135.0 requires workers-types 5.x as optional peer).
`compatibility_date` is `2026-08-01` because the bundled workerd supports dates only up to 2026-08-22.

Deploying is the owner's step: `npx wrangler deploy` from `relay/` to a preview account. Automation never deploys.

## Measurement plan (C05)

Run the Go client echo test (C03) against the deployed preview Worker and record, with the date of the Cloudflare
pricing page used:

| Field | Where to read it |
| --- | --- |
| Durable Object duration (GB-s, wall time) | Cloudflare dashboard, Durable Objects metrics for `RelayRoom` |
| WebSocket messages (in/out, billed ratio) | dashboard request/WS metrics; count client side as a cross-check |
| Reconnects | Go client counter (backoff 1 s to 60 s); server side count of `open` ops |
| p50 / p95 round trip (echo) | Go client timestamps per echoed frame, at least a few hundred samples |
| Idle duration | time between last frame and hibernation; compare DO duration against wall time idle |
| Payload sizes | sizes the client sends (for example 16 B, 1 KiB, 16 KiB, 64 KiB) and the totals |

Never state the "12 s/day" figure unless these measurements support it.
