# V6 relay slices V2 and W1: web candidate spike

Status: SPIKE on branch `feat/relay-web-spike` (from v1.32.19). Date: 2026-12-13. Test keys and a test token
only. Nothing here is served by the app, wired into `web/app.js`, or compiled into the `aiagent` binary.
AI-assisted work, **not an independent cryptographic audit**.

**Decision recorded (2026-12-13): the owner chose W-B, with conditions; see `docs/adr/0004-relay-web-client-wb.md`.**
Browsers without X25519 in WebCrypto are refused (`requireX25519()` in `w-b/webcrypto.mjs`, no raw-key
fallback); W-A is not kept as a CI oracle; noble is repinned to 2.4.0 (an aged release). The measurements below
were first taken on noble 2.5.0; the W-B rows marked 2.4.0 were re-measured after the repin.

Inputs: `docs/V6_RELAY_PHASE1.md` 5.2 (W-A, W-B, W-C), `docs/V6_RELAY_PHASE1_BACKLOG.md` rows V2 and W1,
`docs/V6_VECTORS.md`, `internal/relaycrypto/testdata/vectors.json`, `docs/V6_RELAY_T1_NOTES.md`, `docs/adr/0003`.
The relay Go packages and `cmd/` were only read, not changed.

## What was built (`web/relay-spike/`)

| Folder | What |
|---|---|
| `harness/` | **V2**: `vectors.mjs` replays the whole `vectors.json` against a candidate (68 results: identity, constants, IKpsk2 pairing with SAS and confirmation frame, IK reconnect, version 1 transport, 17 mux layouts, 20 mux negatives, 14 DATA wire cases with the header as AD, 5 handshake negatives, 2 transcripts). It never stops at the first difference; each failing vector is printed by name with the first differing byte (`FAIL <candidate> transcripts/get_snapshot: step 0 sealed wire: differs at byte 17 ...`). `node harness/cli.mjs` exits 1 on any failure. The vectors file is read from its Go location, never copied. |
| `w-a/` | **W-A**: `main.go` exposes `internal/relaycrypto` (flynn/noise) and `relaymux.DecodeFrame/Append` to JavaScript through `syscall/js`; `relay.mjs` loads it. `build.sh` builds `dist/relay.wasm` (device) and `dist/relay-test.wasm` (adds the server role, build tag `relayspike_testrole`, for the vectors only). Standard Go 1.27.4; TinyGo is not installed, so it was not tried. |
| `w-b/` | **W-B**: `noise.mjs` is a hand-written Noise IK / IKpsk2 state machine (only this pattern, no parser, no negotiation; 217 non-comment lines) over `@noble/curves` (X25519), `@noble/ciphers` (ChaCha20-Poly1305), `@noble/hashes` (SHA-256, HKDF). `relay.mjs` holds ids, SAS, sessions, DATA wire and the stateless mux codec. `webcrypto.mjs` keeps the device static key as a non-extractable WebCrypto X25519 `CryptoKey` (the handshake needs only two DH results from it). `testserver.mjs` is the server role, test only. |
| `test/` | `node --test`: vectors for both candidates, harness self-tests (a one-byte difference, a wrong handshake byte, a decoder that accepts bad frames or refuses with the wrong class must all fail), W-A against W-B both ways with random keys, W-B with a WebCrypto key against the Go code, fail-closed session, serverId pin, fresh ephemerals. |
| `live/` | `live.mjs` starts `wrangler dev --local` (the Worker's real `relay/wrangler.toml`, with the same two local edits as the Go e2e test `startWorker`) and `live/server` (a Go helper using `relayclient.StartNoise` + the mux bridge as they are, with a fixed test app), then each candidate dials `/v0/device/<serverId>` with the ADR 0003 subprotocols, runs IK and does `GET /me` over the mux. |
| `bench/` | `size.mjs` (esbuild bundles, raw/gzip/brotli, code lines), `bench.mjs` (Node, 3 fresh processes per candidate, median), `chrome.mjs` (headless Chrome through DevTools, a local static server, two CSP policies). |

How the spike stays out of the main build: every Go file there has a build constraint (`js && wasm` for W-A,
`relayspike_live` for the live helper), so `go build ./...`, `go vet ./...` and `go test ./...` see no package
there (`go list ./... | grep spike` prints nothing). `web/embed.go` embeds named files only; `relay-spike/` is not
among them. `node_modules/`, `w-a/dist/`, `bench/out/` and `live/bin/` are git-ignored.

Dependencies (installed only inside `web/relay-spike/`, exact versions, `package-lock.json` with integrity
hashes, `npm install --ignore-scripts`, `npm audit`: 0 vulnerabilities):

| Package | Version | Licence | Dependencies | Published | Audit statement (from its README) |
|---|---|---|---|---|---|
| `@noble/curves` | 2.4.0 | MIT | `@noble/hashes` | 2026-08-27 | Cure53 2024 (noble libs), an earlier 2023 audit; "changes since audit" not reviewed here |
| `@noble/ciphers` | 2.4.0 | MIT | none | 2026-08-27 | Cure53 2024 |
| `@noble/hashes` | 2.4.0 | MIT | none | 2026-08-27 | Cure53 2024 |

Pinned to 2.4.0 by the owner's condition: the newest release older than about 4 weeks (2.5.0, published
2026-12-06 to 2026-12-08, was a week old). The spike was first measured on 2.5.0.

Test runner: `node:test` (Node 24.14.0), no package. Tools used but not installed: esbuild and wrangler 4.135.0
from the main checkout's `relay/node_modules` (passed with `ESBUILD=` / `WRANGLER=`), Chrome 159 already on the
machine. No existing JS Noise package was evaluated: installing one was out of scope, and the one named in the
plan (5.2) depends on native/libsodium bindings, which would bring back the WASM-size problem.

## Results

Machine: one Apple Silicon Mac, Node 24.14.0, headless Chrome 159.0.8154.58. Timings are an order of size, not
a benchmark suite.

| | **W-A** (Go to WASM) | **W-B** (noble + JS Noise) |
|---|---|---|
| V2 vectors, Node | **68/68** | **68/68** |
| V2 vectors, headless Chrome | **68/68** (CSP with `'wasm-unsafe-eval'`) | **68/68** (strict CSP) |
| Live through `wrangler dev --local` + Go server (IK, `GET /me` 200, body byte-equal) | **pass** | **pass** (raw key) and **pass** (WebCrypto non-extractable key) |
| Live times (handshake / request over the mux), local | 18.2 ms / 3.2 ms | 9.3 ms / 1.3 ms (WebCrypto key: 3.9 ms / 1.0 ms) |
| Cross-check | W-A device with W-B server: pass | W-B device with W-A (Go) server: pass |
| Device bundle raw | 4 313 274 B (`relay.wasm` 4 296 282 + `wasm_exec.js` 16 992) | 53 489 B (minified ESM, device only); 2.4.0 + `requireX25519`: 52 295 B |
| gzip -9 | **1 267 730 B (1.27 MB)** | **20 788 B (20.8 KB)**; 2.4.0: 20 195 B |
| brotli 11 | 963 187 B | 18 277 B; 2.4.0: 17 566 B |
| Cold start, Node (bytes already in memory: compile + instantiate + `main`) | 23.8 ms | 3.9 ms (module import) |
| Cold start, Chrome (fetch from localhost + compile + start) | 25 ms | 1.8 to 4.6 ms |
| Device side of one IK handshake, Node (avg of 200 / first) | 2.05 ms / 5.2 ms | 2.71 ms / 4.6 ms; WebCrypto key 1.54 ms |
| Same, Chrome (avg of 100) | 1.94 ms | 0.79 to 0.85 ms |
| DATA seal / open, 65 006-byte frames, Node | 247 / 321 MB/s (rerun: 241 / 280) | 463 / 406 MB/s; 2.4.0: 253 / 278 MB/s |
| Same, Chrome | 289 / 325 MB/s | 382 to 439 / 392 to 399 MB/s; 2.4.0: 259 to 288 / 289 to 297 MB/s |
| Seal of a 200-byte frame, Node | 13.2 µs | 1.8 µs; 2.4.0: 5.2 µs |
| Memory | WASM linear memory 7.3 MB (Node) / 5.2 MB (Chrome) per instance; Node RSS +138 MB for the run (two instances: device and test role) | Node RSS +83 MB for the same run (mostly the benchmark's own buffers); no separate heap |
| Hand-written code to maintain (non-comment lines) | 492 (`main.go` glue + `relay.mjs` loader); the Noise code is the server's own | 431, of which **217 are a Noise state machine** (the plan's rule 5 exception) |
| CSP | needs `script-src 'wasm-unsafe-eval'`; Chrome blocked `WebAssembly.instantiate` under `script-src 'self'` (measured) | runs under `script-src 'self'` (measured) |
| Static device key | raw 32 bytes inside WASM memory (flynn/noise's DH takes raw bytes, and a Go WASM call cannot wait for async WebCrypto); at rest: raw bytes in IndexedDB, at best wrapped by a non-extractable AES-GCM key | **non-extractable X25519 `CryptoKey`** where the browser has X25519 in WebCrypto: generated with `extractable: false`, `exportKey` refused, stored in IndexedDB as the `CryptoKey` and usable after reading it back (all measured in Chrome 159); other browsers are refused (ADR 0004) |
| Supply chain | Go toolchain + `golang.org/x/crypto` + flynn/noise (already in the server build) + Go's `wasm_exec.js` (must match the toolchain version) | 3 npm packages, one author, no transitive dependencies beyond each other, pinned with integrity hashes; now 2.4.0 (15 weeks old) |

### WebCrypto X25519 (W-C facts)

- Checked with a real headless Chrome 159: `generateKey({name:'X25519'}, false, ['deriveBits'])`, `deriveBits`
  agreement, `exportKey('pkcs8')` refused, IndexedDB round trip of the `CryptoKey`: all true. Node 24 has it too.
- **Not checked**: Safari (desktop and iOS), Firefox, Android Chrome, older Chrome, any real device. From memory
  (not verified today): Firefox and Safari added X25519 to WebCrypto in 2024/2025 releases. W2 must test it. Owner
  decision: a browser without it is refused (`requireX25519()`), no raw-key fallback.
- ChaCha20-Poly1305 is still not in WebCrypto, so W-C alone stays insufficient (plan 5.2).

### Constant time and side channels

- W-A: Go's `crypto/ecdh` X25519 and `x/crypto` ChaCha20-Poly1305 are constant-time in Go, but in WASM there is
  no assembly; the pure-Go fallbacks are designed constant-time, the WASM JIT gives no guarantee.
- W-B: noble targets "algorithmic constant time" and says itself that a JIT and a garbage collector make real
  constant time very hard in JavaScript. Poly1305 tag comparison is noble's. With a WebCrypto static key, the
  static-key DH runs in the browser's native code.
- Both: key wiping in JavaScript or Go WASM is best effort (the GC may have copies). The relay threat model
  (relay sees timing only of whole frames, no local attacker) makes timing a low concern compared with XSS.

### Mutation checks (W-B, each made by hand, then restored)

| Mutant | Vectors failing |
|---|---|
| IKpsk2: initiator does not `MixKey(e)` | 1 (the pairing vector) |
| nonce written big endian | 5 |
| decrypt does not advance the counter (replay accepted) | 6 |
| DATA opened with empty AD | 5 |
| no outer header check | 3 |
| ERROR code range not checked | 2 |

The first row shows a coverage limit: one positive IKpsk2 vector carries the whole pairing path.

## Recommendation (the owner accepted it: ADR 0004)

**W-B** (noble + a small Noise IK/IKpsk2 state machine in JavaScript). (The spike suggested keeping W-A as a test oracle; the owner decided not to.)

Reasons:

1. **Size**: 20.8 KB gzip against 1.27 MB (61 times smaller); on a phone browser over mobile data that is the
   difference between invisible and a noticeable first load.
2. **CSP**: W-B runs under `script-src 'self'`. W-A forces `'wasm-unsafe-eval'` on the page that holds the
   device key; the plan's main web mitigation (strict CSP, plan 5.2) gets weaker.
3. **Key custody**: only W-B can keep the static device key as a non-extractable `CryptoKey` (a script on the
   page can use it but not copy it out). In W-A the raw key lives in WASM memory and in IndexedDB.
4. **Correctness evidence is the same**: 68/68 vectors in Node and Chrome, the live handshake through the real
   Worker to the real Go server, and both cross-directions against the Go code.
5. Faster for the frames the relay actually carries (1.8 µs against 13.2 µs per small frame; no 25 ms start).

Risks of W-B, stated plainly:

- **It is a hand-written Noise state machine** (217 lines): the exception plan section 5 forbids without an
  owner decision. Its evidence is the shared vectors, the Go interop and the mutation checks above, plus an
  AI-assisted review; there is no independent audit. Two implementations (Go and JS) is also why V2 exists.
- A JS change can silently break interop: the V2 harness must run in CI on every change of `web/relay/`.
- noble 2.5.0 was one week old; done: repinned to 2.4.0 (ADR 0004 condition 3).
- X25519 in WebCrypto is unverified outside Chrome; a browser without it is refused (owner decision).

When W-A would be the better choice: if the owner does not grant the exception for a JS state machine, W-A is
the only option that keeps one Noise implementation; then accept 1.27 MB gzip, `'wasm-unsafe-eval'` on a
dedicated origin, and a raw key at rest wrapped by a non-extractable AES-GCM key.

## What W2/W3 would need next

- Owner decision on the exception; record the choice as an ADR in `docs/adr/` (the backlog row W1 asks for it).
- Move the chosen code to `web/relay/` as a module beside `web/app.js`; split the test-only parts out of the
  device API: **`testEphemeral` must not exist in a shipped build** (W-B `createDevice`; W-A `newDevice` also takes
  it today), nor the server role.
- A JS mux state machine (streams, windows, WINDOW_UPDATE, PING/PONG, CANCEL, limits of plan 4.3): only the
  stateless frame codec exists here. Then SSE over the mux for W3.
- Pairing (IKpsk2 + SAS + confirmation frame) from the `pair#...` fragment (phase 0 format), and the "Relay (test)"
  switch; key in IndexedDB as a non-extractable `CryptoKey`; `requireX25519()` refuses other browsers.
- Test X25519 WebCrypto and the vectors in Safari, Firefox and real phones (`bench/chrome.mjs` is Chrome only).
- CI: `cd web/relay-spike && npm ci && npm test` (W-A needs `npm run build:wa`, so Go) and the live check with
  `AIAGENT_REQUIRE_WRANGLER`-style strictness; more positive IKpsk2 vectors in V1.
- CSP/SRI for the client origin, the review pack round (agy), and the gate G1 rule: no real data on the web client.

## Open questions (answered by the owner, ADR 0004)

1. Does the owner grant the hand-written-JS-Noise exception (W-B), or keep one implementation (W-A)? **W-B, with conditions.**
2. Is a raw-key fallback acceptable on browsers without X25519 WebCrypto, or should the relay client refuse them? **Refuse them.**
3. Should W-A stay in the repo as a CI oracle (it needs Go in the web CI job), or is the Go server in the live
   test enough? **Not kept; the Go reference vectors and the Go server against the real Worker are enough.**

## How to run

```
cd web/relay-spike
npm ci --ignore-scripts
npm run build:wa                       # W-A into w-a/dist (needs Go)
npm test                               # node --test: 16 tests
node harness/cli.mjs                   # V2 only, prints every failing vector by name
ESBUILD=<repo>/relay/node_modules/.bin/esbuild node bench/size.mjs
node bench/bench.mjs
node bench/chrome.mjs                  # needs Chrome; CHROME=... to point at it
WRANGLER=<repo>/relay/node_modules/.bin/wrangler node live/live.mjs
```
