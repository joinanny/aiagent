# 0003: Where the relay deviceHash travels

Status: accepted for review (V6 relay slice R1, 2026-12-11). The owner may overrule.

## Context

A device identifies itself to the relay Worker with its `deviceHash` (SHA-256 of its
static public key, 64 hex). Until now it rode in the URL query
(`/v0/device/<serverId>?device=<hash>`). URLs are written to Cloudflare request logs,
Logpush, proxies and browser history, so the identifier leaked into places the relay
never meant to keep. The hash is not a secret (a public-key hash) but it is a stable
per-device tracking handle; the plan (`docs/V6_RELAY_PHASE1.md` 4.6) promised a decision.

Browsers cannot set arbitrary headers on a WebSocket, so the choices are the three below.

## Options

| | Where the hash is | Pre-accept refusal (403, no socket) | Extra round trip | Worker state before auth | Seen by CF default request logs | Browser and Dart support |
|---|---|---|---|---|---|---|
| (a) query string (today) | URL | yes | none | none | yes (URI is logged) | yes |
| (b) `Sec-WebSocket-Protocol` offer | request header | yes | none | none | no (headers are not in the default fields) | yes (`new WebSocket(url, protocols)`, `web_socket_channel` `protocols`) |
| (c) first frame after accept | message body | no: the socket must be accepted first | one | an unauthenticated socket holds a slot and needs a timer or alarm to be reaped | no | yes |

## Decision

(b). The device offers two subprotocols: the fixed marker `aiagent.relay.v1` and
`aiagent.device.<64 hex>`. The Worker validates the offer (exactly one marker, exactly
one lowercase device entry, nothing else, at most 512 bytes), refuses a malformed one
with 404 before a Durable Object is touched, and answers `Sec-WebSocket-Protocol:
aiagent.relay.v1` only, so the hash is never echoed back. The URL is the bare route;
`?device=` is refused with 404, even when a valid offer is also present.

Why not (c), though nothing then touches URL or headers: it is the only option where
the relay cannot refuse before accepting, which is exactly the property R1 asks for
("a device not allowlisted and not in a pair window is refused before any frame is
forwarded"). It would add a pending-socket class that counts against `MAX_DEVICES` or
needs its own cap and an alarm to reap idle ones (the object has no timers by design),
and one more round trip on every reconnect. (b) keeps 403 before any socket exists and
costs nothing extra. If the owner prefers (c), the Worker change is local to
`acceptDevice`.

Residual exposure of (b): the header is visible to Cloudflare's edge and to anyone who
configures Logpush to include request headers. The hash is public-key derived, not a
credential, and the relay already sees it as metadata (plan 4.6). Nothing in the Worker
logs a URL, header or payload (test `no request URL, header or payload reaches console.*`).

## Consequences

- The legacy query form works only when the Worker var `LEGACY_DEVICE_QUERY` is exactly
  `"1"`. It is set in `relay/wrangler.test.toml` for the echo/preview tests and absent
  from `relay/wrangler.toml`, so a deployed Worker and the Noise path never accept it.
- The Worker passes the admitted hash to the Durable Object in the internal header
  `X-Relay-Device`, set (or deleted) on every request; a client-supplied one is ignored.
- Lookup of the hash in the allow list compares every entry without an early exit
  (`ctIncludes`, `ctEqualHex`). The hash is not a secret, so this is hygiene against a
  timing oracle on list membership, not a boundary the design depends on.
- A pair window belongs to one server connection: it ends when the server socket
  closes or is replaced, and a new socket must send `pair` again. Closing it early is
  `{"op":"pair","until":0}`; expiry is the `until` the server set (at most 10 minutes).
- The owner must redeploy the Worker for this to take effect; the iOS app does not use
  the relay and is unaffected.
- Go: `relayclient.DialDevice` dials the device route this way.
