# V6 relay slice R2: tenant isolation and abuse tests (notes)

AI-assisted review, not an independent cryptographic audit.

Scope: tests only (`relay/test/isolation.test.ts`, 31 tests). No change to `relay/src`, no Go change, no app change.
Everything ran in workerd through vitest-pool-workers (`cd relay && npm test`). Nothing was run on a real
Cloudflare account, no Worker was deployed, no token was used. The relay is still a test path (gates G1-G3).

Result: no real isolation bug was found. Four limits that are not isolation bugs are listed under "Findings".

## What each group proves

| Group | Tests prove | Enforced at (relay/src) |
|---|---|---|
| two serverIds never cross | a device frame, a server frame, a `close` (with and without gen), an allow list, a `deny`, a pair window and the stored server-key hash of A never act on or appear at B, even when both rooms hand out the same small connId (both have conn 1) | one Durable Object per serverId: `index.ts` `idFromName(route.serverId)`; all state in that object's storage and sockets (`room.ts`) |
| device allowlisted at A refused at B | 403 at B, B's server hears no `open`; the reverse too | `room.ts` `acceptDevice` (`ctIncludes(allow, device)`) |
| server key of A cannot replace B | 401, B's server socket stays; same key at two ids is two rooms, replacing A closes only A (4000) | `room.ts` `acceptServer` (`ctEqualHex(stored, hash)`) |
| garbage at the Worker | 200 requests with bad id, case-changed id, missing/duplicate/uppercase offers, query hash, extra path, wrong prefix all get 404 and never call a Durable Object (spy namespace) | `index.ts` `routeRequest`, `proto.ts` `parseDeviceOffer` |
| unlisted hash flood | 300 valid-looking unlisted hashes get 403, hold no socket, the server hears nothing, real devices still work at A and B | `room.ts` `acceptDevice` |
| replayed IK_M1 flood | the relay treats it as opaque bytes; one socket is cut with 1013 at BUDGET_FRAMES (256 per 10 s), exactly 256 reach the server; 8 sockets of one device together stay under 8 x 256, equal to the server budget, so the server socket survives; B unaffected | `room.ts` `withinBudget`, `proto.ts` `charge` |
| handshake garbage | random binary of 0..64 KiB is forwarded unchanged (sizes checked), text from a device is dropped, a device cannot send control, then the budget closes the socket | `room.ts` `fromDevice` |
| PAIR_M1 flood, window open | frames are relayed up to the per-socket budget then 1013; the relay does not consume or extend the window; B refuses the same hashes | `room.ts` `acceptDevice`, `withinBudget` |
| PAIR_M1 flood, window closed | 150 upgrades, 403 each, server hears nothing | `room.ts` `acceptDevice` |
| 8-device cap | per room: the 9th gets 429 at A, B still admits 8; closing one frees one slot | `room.ts` `MAX_DEVICES` check |
| per-connId message cap seen from the Worker | the Worker does not count handshake messages (a 6th message passes); the 5-message and 8-unfinished-handshake caps of plan 4.2 live in the Go server (A3 tests); the Worker only bounds frames per socket and sockets per room | not in `relay/src` by design |
| slow reader / backpressure | a stalled device at A is cut with 1013 while B round-trips ten times with no close; a device flooding 6.4 MiB at A is cut alone, A's other device and B keep working | `room.ts` `withinBudget`, `relayTo` |
| large and malformed frames | MAX_FRAME passes, MAX_FRAME+1 closes that device with 1009; a server frame over MAX_FRAME+4 closes that server with 1009 and ends only its pair window; control text over MAX_CONTROL closes the sender and applies nothing; 18 malformed control texts, a short binary frame, an unknown connId are ignored with no close and no storage change | `room.ts` `fromDevice`, `fromServer`; `proto.ts` `parseControl` |
| connId wrap, two tenants | both rooms wrap 4294967295 -> 0 -> 1 on their own counters, hold identical ids side by side; a close of conn 0 at A leaves conn 0 at B; frames stay in their room | `room.ts` `nextConnId` loop |
| limiter, two tenants | key is the client IP only (never serverId or device hash); an IP over its limit gets 429 at every tenant, another IP is untouched; a limiter that throws for one IP gives 503 plus Retry-After for that IP only (fail closed), other IPs and rooms untouched; non-boolean answers are never treated as success; a refused server upgrade does not touch A's server socket | `index.ts` limiter block |

## Findings

No real isolation bug. Not fixed, because not isolation bugs; owner decisions:

1. **Slot squatting while a pair window is open** (test `KNOWN LIMITATION ...`). With the window open, the Worker admits any
   well-formed hash, so 8 squatters fill the 8 slots and a real device gets 429 (that tenant only). The window is at most 10 minutes
   and only exists while the owner has a ticket open. Same family as the A3 "squatter can burn a ticket" note.
2. **Budget is per socket, not per device or IP, and a reconnect starts a fresh window** (reasoned from `withinBudget`; the test
   shows 8 parallel sockets stay under 8 x 256 frames per window, not the reconnect rate). A flooder is bounded by 8 sockets and the
   per-IP connect limiter (production limit set in wrangler.toml, not the 100000 of the test config). Worst case per attacker IP per
   minute is therefore set by the limiter, not by the DO. Measure this in R3.
3. **Requests without `CF-Connecting-IP` share one limiter bucket `unknown`** (test: key list is `['198.51.100.7','unknown']`).
   Cloudflare always sets the header in production; a local or proxied path would make all clients share one bucket.
4. **First connection fixes the server key** (trust on first use): anyone who knows an unused serverId can claim it first. The Go side
   makes the serverId self-certifying (T1/A2 notes); the Worker does not check that. Not changed.

## What these tests do not prove

- Real Cloudflare behaviour: `bufferedAmount`, hibernation, eviction, cold starts, the real rate-limit binding, billing. The
  vitest runtime is workerd, not the edge.
- Any cryptographic property. The relay sees opaque bytes; replay, nonce and pairing safety are Go tests (A2, A3).
- Timing side channels, DO memory limits, or load beyond a few thousand frames.
- The Go-side 5-message, one-pairing and 8-unfinished caps against a real Worker. That would need a Go harness over `wrangler dev
  --local` and was not added; those caps keep their Go unit tests (A3).
- Review pack section 4 row 6 items (a)-(d) are covered by the first group, by name:
  (a) "a device allowlisted at A is refused at B", (b) "a server key set for A cannot take over B", (c) "an allow list, a deny and a pair
  window of A change nothing at B", (d) "connIds and open events issued at A never appear in B".
