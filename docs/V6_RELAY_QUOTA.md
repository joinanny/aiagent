# V6 relay: entitlement, quota and presence check (slice relay-quota)

Status: built on branch `feat/relay-quota`. AI-assisted, tested, **not reviewed** by anyone else and **not deployed**.
Gate G1 is still on: nothing here sells or enables the relay. Everything is off by default.

Owner decisions this follows (2026-12-15/16): the relay is paid per account; Starter (1 server, 3 devices per
server), Max (3 servers, 4 devices), Ultra (5 servers, 10 devices); a self-host that does not use our relay is free
and unlimited; each host chooses to use the relay (default **no**); a presence check keeps a forgotten phone from
burning quota; minutes per day and upload GB per month are guard rails, so they are Worker variables, not constants.

## 1. The host's switch (Go)

- `policy.json` field `useRelay` (default `false`). `POST /aiagent/api/relay/enable {"enabled":true|false}` sets it
  (admin token only, audited as `aiagent.relayEnable` with an intent and a result record, one write a second like
  every other switch). `GET /aiagent/api/relay/status` is admin only too.
- Both routes refuse a user token, a user's paired phone, and any request the relay bridge marked
  (`X-Aiagent-Via-Relay`): the switch is never changed from or read over the relay. They are not in the bridge's route
  table either.
- `--relay-noise` hands `Service.RelayEnabled` to the relay client as its gate. Off: the client never dials. It is
  looked at every 2 s, so turning the switch on dials within 2 s, and turning it off ends a live relay session.
  `--relay-url` without `--relay-noise` (the v0 echo test path) does not use the switch; it carries test payloads only.
- `GET /relay/status` answers `enabled`, `available` (the server runs with `--relay-noise`), `connected`, `bound`
  (the Worker accepted an entitlement for this server), `minutesToday`, `bytesThisMonth` (as the Worker reports them;
  numbers only) and `refused` (one fixed reason, only after a refusal). It carries **no tier, no token, no key and no
  server id**: the host does not know the tier; the Worker tells it only the presence schedule.
- API and `policy.json` only. There is no screen for it yet (the same state as `deleteMergedBranches`); the app's
  quota page can read `GET /relay/status` later.

## 2. Entitlement token (Worker)

The push Worker (aiagentMobile) will sign; this repo only verifies. The relay Worker holds the **public** key in the
variable `ENTITLEMENT_PUBKEY` (32 bytes, base64url, no padding).

```
token   = "v1." + base64url(payload) + "." + base64url(signature)         (no padding; at most 1024 characters)
payload = JSON {"sid":"<26 char serverId>","tier":"starter|max|ultra","exp":<unix s>,"iat":<unix s>,"maxDevices":<1..16>}
signature = Ed25519 over the UTF-8 bytes of  "aiagent.entitlement.v1\n" + base64url(payload)
```

The signature covers the payload text exactly as sent, so no JSON canonicalization is needed. The verifier
(`verifyEntitlement` in `relay/src/proto.ts`) checks the signature before it parses the payload, then `sid` equal to
the room's server id, `exp` in the future, `iat` not more than 5 minutes ahead, `maxDevices` 1 to 16. It never throws
and never logs the token.

Known answer: `relay/test/entitlement.test.ts` verifies a token signed by the Go test helper
(`internal/relayclient/entitlement_signer_test.go`, a test file, public test seed 0x00..0x1f); the Go test pins the same
string, so the two sides cannot drift. **There is no signer in production code.**

How the host presents it: the first message of every relay session is `{"op":"register","token":"..."}` (the
`token` key is left out when the host has none). The host reads the token from the file `relay-entitlement.token` in
its state directory (only a token-shaped string is accepted, at most 1024 characters), never logs it, never verifies
it. Whatever delivers the token to that file (the app through the push Worker) is not built yet.

### Worker behaviour

| `ENTITLEMENT_PUBKEY` | what happens |
|---|---|
| unset (default, and the free tier) | exactly as before. A `register` is parsed and ignored, with one exception: if `PRESENCE_ALWAYS` is set the Worker answers `{"op":"presence","mode":"starter"}`. Nothing is counted, nothing is refused. |
| set | A server must `register` with a valid, unexpired token for its own server id before anything else it sends is accepted. Otherwise the Worker sends `{"op":"refused","reason":...}` and closes the server socket with **4403** and the same reason: `entitlement required`, `entitlement invalid`, `entitlement expired`, `entitlement wrong server`. Devices are refused with 403 (`entitlement required`) while the server has no valid entitlement. |

With enforcement on and a valid token the Worker stores the entitlement in the Durable Object (so a reconnect does
not need it again until `exp`) and answers `{"op":"bound"}`, `{"op":"presence","mode":...}` and
`{"op":"quota","minutes":n,"bytes":n}`.

- **Devices**: at most `maxDevices` device sockets at once (429 `too many devices`), capped at 16. Without enforcement
  the old limit of 8 stays.
- **Live minutes per day**: counted while frames flow in either direction. A gap of more than 120 s between frames is
  idle (the room hibernates) and is not counted. UTC day. Over the limit: every device socket is closed with **4429**
  `quota exceeded: minutes`, new devices get 429 `quota exceeded` until the next UTC day.
- **Upload bytes per month**: bytes of the frames devices send to the host. UTC month. Over the limit: **4429**
  `quota exceeded: upload`, same refusal for new devices until the next month.
- An entitlement that expires while devices are connected closes them (4403 `entitlement expired`) at their next frame.
- The server is told `{"op":"quota",...}` at most every 5 s while frames flow, and at once when a limit is hit.
- Quota numbers are Worker variables. A number that is not set means no limit (these are guard rails; the measured
  Cloudflare cost is tiny):
  - `QUOTA_MINUTES_PER_DAY`, `QUOTA_UPLOAD_MB_PER_MONTH`: for every tier.
  - `QUOTA_TIERS`: JSON per tier on top, for example
    `{"starter":{"minutesPerDay":60,"uploadMbPerMonth":500},"ultra":{"minutesPerDay":600,"uploadMbPerMonth":20000}}`.
  - `PRESENCE_ALWAYS`: any non-empty value; a server without a valid token gets the Starter presence schedule.
  - None of these are set in `wrangler.toml`; set them at deploy time.

## 3. Presence check ("still here?")

Schedule, chosen by the Worker per server (`presence` message): `starter` every 10 minutes; `max` and `ultra` get
`long`, a random 90 to 120 minutes drawn per connection; without a token `off` unless `PRESENCE_ALWAYS` is set (then
`starter`). No answer in 60 s: only that device's relay connection is closed, and the device may reconnect at once.

The mux frame set is **unchanged** (the shared vectors in `docs/V6_VECTORS.md` still hold). It rides the existing
mux as two bridge-owned routes, served only on a connection that has presence switched on, never forwarded to the
app, carrying no body:

1. The device opens `GET /relay/presence` once per connection (a server-sent-events stream, like `/events`).
2. Every ask is one event: `event: presence`, `data: {"nonce":n}`.
3. The device's application answers (the user taps) with `GET /relay/presence/ack`; the host answers 204. An ack that
   arrives when nothing was asked is ignored.
4. No ack in 60 s: the host writes `event: presence-timeout`, `data: {"reason":"presence_timeout"}` and ends the
   stream, waits 2 s so it leaves the wire, then closes that relay connection. The app shows the reason.

A device that never opens the stream is never asked and never closed by this. It is a GET that changes only the
timer of its own connection; it is not an HTTP mutation and not a gate G2 route. Tests use a fake clock
(`internal/relayclient/presence_test.go`), including two connections where only the unanswered one closes.

## 4. What is not done or not enforced yet

- The push Worker does not issue tokens yet (`hostEntitled(env, serverId, now)` in `relay/src/hosts.ts` of aiagentMobile
  returns `{entitled, tier, exp}`; the issuer would sign that with the private key and hand the token to the app,
  which writes `relay-entitlement.token` on the host). Nothing delivers the token file today.
- **Servers per account** (1/3/5) and **paired devices per server**: the Worker cannot see accounts, and it counts only
  devices that are connected at the same time. The push Worker enforces servers per account when it binds a host.
- No revocation list: a token stays valid until `exp` (issue short ones, for example 24 h to 7 days, and re-issue).
- Quota counters are kept in memory and written to storage every 5 s and on a limit, so up to 5 s of usage can be lost
  when the room is evicted. The upload counter counts all device-to-host frames, not only file uploads (there is no
  upload route yet). Counters are per server id, not per account.
- Presence needs app work: open `GET /relay/presence` after the handshake, show a "still here?" prompt on the
  `presence` event, call `GET /relay/presence/ack` on the tap, show the reason on `presence-timeout`, show the
  close codes 4403 and 4429 from the Worker (a clear message, not a retry loop: a 4403 or 4429 must not reconnect at
  once). **The web client (`web/relay`) is not changed**: its mux client allows one stream and one request at a time,
  so a second stream (presence) would need a client change and a rebuilt bundle, and the owner decided the relay is
  for the mobile app only. The Go test device in `presence_test.go` is the reference for the app.
- An old app that does not open the presence stream gets no checks (it is not closed, and it is not protected from
  forgetting either).
- The Worker was tested in workerd only (vitest). Not tested: a real Cloudflare deploy, a real Ed25519 key from the
  push Worker, the real clock over a day or a month boundary (tests move the room's clock), a phone.
