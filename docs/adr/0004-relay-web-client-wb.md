# 0004: The relay web client uses W-B (noble + a small JavaScript Noise state machine)

Status: accepted by the owner (2026-12-13), with conditions. V6 relay slice W1.
AI-assisted work, not an independent cryptographic audit.

## Context

The browser needs the device side of the V6 relay protocol: Noise IK (reconnect) and IKpsk2 (pairing) with
`25519_ChaChaPoly_SHA256`, the DATA wire with the outer header as AD, and the mux framing
(`docs/V6_RELAY_PHASE1.md` 4 and 5.2). Plan section 5 forbids a hand-written Noise state machine in production
without an owner decision. Two candidates were built and measured in the W1 spike (`docs/V6_RELAY_W1_SPIKE.md`,
code in `web/relay-spike/`):

- **W-A**: the server's own Go code (`internal/relaycrypto` with flynn/noise, the `relaymux` codec) compiled
  with `GOOS=js GOARCH=wasm`.
- **W-B**: `@noble/curves`, `@noble/ciphers`, `@noble/hashes` for the primitives and a small hand-written Noise
  IK/IKpsk2 state machine (`w-b/noise.mjs`, 217 non-comment lines, this one pattern only).

Measured (one Apple Silicon Mac, Node 24.14.0, headless Chrome 159; W-B on noble 2.4.0, W-A on Go 1.27.4):

| | W-A (Go WASM) | W-B (noble + JS Noise) |
|---|---|---|
| V2 vectors, Node / Chrome | 68/68 / 68/68 | 68/68 / 68/68 |
| Live IK + `GET /me` through `wrangler dev --local` to the Go server | pass | pass (raw key and WebCrypto key) |
| Device bundle raw / gzip / brotli | 4 313 274 / 1 267 730 / 963 187 B | 52 295 / 20 195 / 17 566 B |
| Cold start, Node / Chrome | 25.8 ms / 25 ms | 3.8 ms / 1.8 to 3.9 ms |
| Device side of one IK handshake, Node / Chrome | 2.2 ms / 1.9 ms | 3.3 ms (WebCrypto key 2.0 ms) / 0.84 to 0.90 ms |
| DATA seal / open, 65 006-byte frames, Node | 241 / 280 MB/s | 253 / 278 MB/s |
| Seal of a 200-byte frame, Node | 13.2 µs | 5.2 µs |
| Memory | 5 to 7 MB WASM memory per instance | no separate heap |
| Hand-written code | 492 lines of glue | 431 lines, of which 217 are the Noise state machine |
| CSP | needs `'wasm-unsafe-eval'` (Chrome blocks it under `script-src 'self'`, measured) | runs under `script-src 'self'` |
| Device static key | raw bytes in WASM memory and at rest | non-extractable X25519 `CryptoKey`, stored in IndexedDB (measured in Chrome 159) |

(noble 2.5.0, measured first, was faster: 463 / 406 MB/s and 1.8 µs. 2.4.0 is pinned for the reason in
condition 3. W-A's numbers did not change between the two runs.)

## Decision

W-B. The web client implements the device side in JavaScript on the noble libraries, with the hand-written
Noise IK/IKpsk2 state machine, as an **exception to plan rule 5 granted by the owner** on the conditions below.
W-A is not used in the client and is **not** kept as a CI oracle: the vectors come from the Go reference
(`internal/relaycrypto/testdata/vectors.json`) and the Go server is tested against the real Worker.

Browsers without X25519 in WebCrypto are **refused** with a clear message; there is no raw-key fallback. The
device static key is always a non-extractable `CryptoKey`.

Why: 63 times smaller over gzip, a strict CSP without `'wasm-unsafe-eval'`, and the only option that keeps the
device key non-extractable, with the same evidence of correctness as W-A (all vectors, the live handshake, and
the Go code on the other end in both directions).

## Conditions (from the owner)

1. The V2 vector harness runs in CI on every change to the JavaScript relay code, and a failing vector fails CI.
2. More than one positive IKpsk2 vector is added to `vectors.json` (slice V1 generator in
   `internal/relaycrypto`; not done in W1, which did not touch that package). Today one vector carries the whole
   pairing path (W1 mutation check: dropping a `MixKey(e)` failed only that one).
3. `@noble/*` is pinned to a release that has been out for some weeks. Pinned: **2.4.0** for all three packages
   (published 2026-08-27, about 15 weeks before this decision), the newest release older than about 4 weeks;
   2.5.0 (2026-12-06 to 2026-12-08) was a week old. Exact versions, `package-lock.json` with integrity hashes,
   install with `--ignore-scripts`. Moving to a newer release follows the same rule.
4. The hand-written JavaScript Noise state machine is in the review pack before gate G1.

## Consequences

- There are two Noise implementations (Go on the server, JavaScript in the browser). Interop bugs are possible
  and are what the V2 harness detects; that is why condition 1 exists.
- Timing: noble aims at algorithmic constant time; a JavaScript JIT and GC give no guarantee. With the static
  key in WebCrypto, the static-key DH runs in the browser's native code. Ephemeral keys and transport keys are
  JavaScript bytes; wiping them is best effort.
- Web-served JavaScript stays trusted code (plan 5.2): a script running on the page can use the key, but cannot
  copy it out. Strict CSP and SRI on a dedicated origin stay the mitigation.
- Supported browsers are those with X25519 in WebCrypto. Checked only in headless Chrome 159 and Node 24; Safari,
  Firefox, Android and real devices are not checked yet.
- `web/relay-spike/w-a/` stays in the spike folder as a record of the measurement and is not developed further.

## Status of the conditions (after W2 and its review round)

1. V2 in CI: **done** (`web/relay/vectors.test.mjs`, run by `go test ./web` and by the CI step in `relay-e2e`; a failing vector fails CI).
2. More than one IKpsk2 vector: **done**: `vectors.json` v2 now holds 3 further IKpsk2 + IK key/psk/ephemeral sets and 64
   refusals with their reasons (flips at several positions, low-order ephemeral and static keys, wrong prologue,
   truncated, extended, payload in message 1 or 2); the harness also runs the shipped non-extractable WebCrypto key path
   (`docs/V6_VECTORS.md`). Left: a Dart port must replay them (slice V3), and the vectors are generated by the Go
   implementation they test.
3. noble pinned to 2.4.0: **done**; the install is `npm ci --ignore-scripts` (`web/relay/.npmrc` also sets it).
4. JS Noise in the review pack before G1: **open**. agy neon reviewed W2 once (`docs/V6_RELAY_W2_NOTES.md`, review
   round); an independent human or cryptographer review is not done.

## What W2 and W3 must do

- Move W-B's device code (`noise.mjs`, `relay.mjs`, `webcrypto.mjs`) to `web/relay/` as a module beside
  `web/app.js`, behind the "Relay (test)" switch, and the V2 harness with it (CI, condition 1).
- **Remove `testEphemeral` from the shipped device API before anything ships.** It exists only to replay fixed
  vectors (a repeated ephemeral breaks the handshake); keep it reachable only from a test-only entry point,
  together with the test server role (`testserver.mjs`).
- Call `requireX25519()` before any relay UI and show its message to a refused browser (done in the spike:
  `w-b/webcrypto.mjs`, tests in `test/x25519-support.test.mjs`); store the device key in IndexedDB as the
  non-extractable `CryptoKey`.
- Pairing: IKpsk2 from the `pair#...` fragment (phase 0 format), SAS display, key-confirmation frame.
- A JavaScript mux state machine (streams, windows, WINDOW_UPDATE, PING/PONG, CANCEL, limits of plan 4.3); the
  spike has only the stateless frame codec. W3 adds SSE over it, with reconnect, cancel and 1013 backoff.
- Test X25519 WebCrypto, the vectors and the live handshake in Safari, Firefox and on real phones.
- CSP (`script-src 'self'`, no `'wasm-unsafe-eval'`) and SRI for the client origin; the review pack (condition 4).
- Gate G1 still applies: test payloads only, no real data over the web client.
