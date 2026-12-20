# V6 relay slices V2 and W2: the browser Noise client behind "Relay (test)"

Status: branch `feat/relay-w2` (from main 17022ca, v1.32.26). Test path only. AI-assisted work, **AI-assisted review,
not an independent cryptographic audit**. Gates G1 to G3 are unchanged: the relay is off by default
(`--relay-noise`), the switch is off by default, test data only, no mutation route over the relay (the client can
only ask for `GET /me` and `GET /snapshot`), no production Worker, no token or credential file used, only
`wrangler dev --local`. No iOS or app change. No version bump.

## What exists

| Piece | Where |
|---|---|
| Noise IK / IKpsk2 state machine, relay ids, SAS, DATA wire, mux codec, non-extractable X25519 key (moved from the W1 spike, ADR 0004 decision W-B) | `web/relay/src/noise.mjs`, `relay.mjs`, `webcrypto.mjs` |
| Pairing link parser (fragment only), IndexedDB store, WebSocket channel, mux client (one GET at a time, window credit, PING/PONG), the client itself | `web/relay/src/link.mjs`, `store.mjs`, `channel.mjs`, `muxclient.mjs`, `client.mjs` |
| Shipped bundle (one classic IIFE, 62.7 KB min, about 23.6 KB gzip, noble 2.4.0), built by `web/relay/build.mjs` | `web/relay/relay-client.js` (committed) |
| The panel (plain DOM) and the switch | `web/relay/relay-ui.js`, `web/app.js` (Help menu, section "Relay (test)"), `web/styles.css` |
| V2: vector harness on the client, 68/68 | `web/relay/vectors.test.mjs`, `web/relay/test/harness.mjs` |
| Test-only code (server role, fixed ephemeral keys, fake relay) | `web/relay/test/` (never in the bundle; a test greps the bundle for it) |
| Routes and CSP | `GET /aiagent/relay/relay-client.js`, `/relay-ui.js` (no token, like `app.js`); `Service.RelayTestOrigin` |

### The switch

Help menu, row "Relay (test)" (a `role=switch`). Off by default; stored per user in this browser as
`localStorage['aiagentRelayTest:<name>']`. While it is off nothing of the client is fetched or defined (browser
test checks it). Turning it on loads the two scripts and opens the panel. A pairing link opened as the page's own
fragment is read once at page load and removed from the address bar (switch on or off); with the switch on it opens
the panel with the server id and relay host and waits for a click (see the review round below).

### CSP

The page CSP is `connect-src 'self'`. A WebSocket to the relay is another origin, so the CSP gains exactly one
origin, `Service.RelayTestOrigin`, which `cmd/aiagent` sets from `--relay-url` only when `--relay-noise` is on
(`ws://`/`wss://`, from the URL's host). With the relay off the header is byte for byte what it was (test
`TestRelayTestOriginExtendsOnlyConnectSrc`). No `'unsafe-inline'`, no `'wasm-unsafe-eval'`, no scheme-wide `wss:`.
Consequence to know: the web client can only reach the relay the serving aiagent itself is configured with.
SRI is not added (scripts are same-origin, served by the same binary; a dedicated client origin with SRI is the
plan 5.2 hardening and is not done).

### Pairing link layout (a W2 assumption)

Phase 0 owns the final layout and has not delivered it. W2 reads this fragment (all of it after `#`, never sent
to a server, removed from the address bar by `history.replaceState` as soon as it is read):

```
https://www.joinanny.com/pair#v=1&s=<serverId>&k=<base64url, 64 bytes: X25519 public || Ed25519 public>&t=<pair_ ticket>&r=<relay URL>
```

The device recomputes `serverId` from both public keys and refuses a mismatch (vector
`identity/serverId_mismatch_refused`). `r` must be `wss://`, or `ws://` only to a loopback host; no path, query or
credentials. **No server code emits this link yet**: today `POST /connect/pair` returns the ticket for the phone
QR. The browser test builds the link itself from the server identity. A server-side "web link" is a follow-up.

### Flow

1. `parsePairLink`; `requireX25519()` (a browser without X25519 in WebCrypto is refused, no fallback).
2. A non-extractable X25519 key is generated; the WebSocket dials `/v0/device/<serverId>` offering
   `aiagent.relay.v1` and `aiagent.device.<hash>`; the device sends `01 01 || IKpsk2 message 1` (the ticket is the psk).
3. `01 02 || message 2` comes back; the device finishes, shows the 6-digit SAS, sends the key-confirmation frame.
4. The owner types the digits at `POST /aiagent/api/connect/pair/confirm`; the token comes back as the first
   Noise frame `{"ok":true,"token":...}`.
5. The device key (a `CryptoKey`, stored as such) and one record encrypted with a non-extractable AES-GCM key
   (token, device id, server pins, relay URL; AAD fixed) go to IndexedDB `aiagent-relay-test`. One record, one write.
6. Reconnect: IK from the stored key. `GET /me` and `/snapshot` carry `X-Aiagent-Token` inside the Noise frame.
   Every call reloads the record from storage first, so a wiped store stops the client.
7. A 401/403 answer inside the Noise session sets `revoked` (the server said so). A refused or dropped connection
   sets `lost` ("Connection failed or revoked"): a browser cannot tell a revoked device from a down relay (a refused
   upgrade is an opaque error event). A timeout, a 404 or a protocol error sets `failed`.

States in the panel: not paired, pairing, waiting for the owner (the 6 digits), connected, revoked or cannot connect,
failed, unsupported browser. Strings are in en, th, ja, ru, zh; **ja, ru and zh are machine translation** (like the
rest of those tables).

## Decisions taken

- **Vendored as a committed bundle, not as modules.** The page is plain embedded JS with a strict CSP; noble's files
  import each other by bare name. One esbuild IIFE (`relay-client.js`) is committed; a test fails when it differs
  from what `build.mjs` makes from `src/` (CI runs `npm ci --ignore-scripts` then `npm test`). esbuild is 0.28.1,
  the version the Worker already uses; noble stays 2.4.0 (ADR 0004 condition 3).
- **The spike stays as the record**; `web/relay/src` is a copy with the changes below, not a move.
- **`testEphemeral` removed from the shipped API** (ADR 0004). Fixed ephemeral keys exist only through
  `makeInitiator(randomSecretKey)` (called by `test/candidate.mjs`); the responder role moved to
  `test/noise-responder.mjs`. The bundle's only global is a frozen `AiagentRelay` with six functions; a test checks
  that the bundle contains none of `testEphemeral`, `responderIK`, `createTestServer`.
- **The device key is only a non-extractable `CryptoKey`.** It cannot be wrapped by AES-GCM (wrapping needs an
  extractable key), so the AES-GCM key wraps the token and pins. Honest limit: the AES-GCM key is in the same
  origin storage; this protects a copied record or a raw database dump, not script running in the page.
- **One request at a time** in the mux client (a queue); streams, windows (credit returned as data is consumed),
  PING/PONG are handled; 4 MiB response cap; 30 s response timeout then CANCEL. No SSE (that is W3).
- **No auto-retry of a failed pairing**; dial retries (20 x 500 ms) only cover the Worker learning the pair window or allow list.
- The 6-digit code and status are shown; the ticket, token and keys are never put in the DOM, logs or URL.

## Tests

| Test | What |
|---|---|
| `node --test web/relay/vectors.test.mjs` (V2) | 68/68 results of `internal/relaycrypto/testdata/vectors.json` on the shipped client code, plus harness self-tests (a one-byte difference, a wrong handshake byte, a lax decoder must fail by name) |
| `web/relay/test/client.test.mjs` | client against a fake relay on the real wire: pair + SAS + store + `/snapshot` + `/me`; no clear token in the store or on the wire; reconnect after reload; revoke; wrong ticket; wrong digits; used link; wiped store; forget; route allowlist; no-X25519 refusal; tampered server frame |
| `web/relay/test/link-bundle.test.mjs` | link parsing and refusal (no echo of the link), fragment removal, committed bundle is current, no test hooks in the bundle, no storage/console use in sources |
| `go test ./web` -> `TestRelayClientNodeTests`, `TestRelayClientIsEmbeddedAndOnlyLoadedBySwitch`, `TestRelayUIIsCSPSafeAndTranslated` | runs the node tests (fails when node or `web/relay/node_modules` is missing and `AIAGENT_REQUIRE_WRANGLER=1`), embed list, index.html never names the client, CSP-safe UI, strings in all tables |
| `internal/world` `TestRelayTestOriginExtendsOnlyConnectSrc`, `cmd/aiagent` `TestRelayTestOrigin`; allowlist tests extended with the two new static files | CSP and routes |
| `go test -tags browser -run InBrowser ./internal/relayclient` -> `TestRelayTestClientInBrowser` | headless Chrome, the real page and world app, real `wrangler dev --local`, Go server as `--relay-noise`: off by default; switch loads the client; wrong ticket fails and stores nothing; wrong digits refused; good pairing (pasted link) then `/snapshot` (has `version`) and `/me`; no secret in URL, cookie, localStorage, sessionStorage, DOM, console; device key non-extractable; reload reconnects with IK; forget then the used link is refused; link as page fragment is removed from the address bar and pairs; revoke at the server then the next call fails with an alert; IndexedDB deleted then the next call says not paired |

Screenshots (360, 768, 1280 px; local, not committed) were taken by the browser test with `RELAY_W2_SHOTS=<dir>`.

## NOT verified, and limits

- **Never on a real Worker**, never over the internet, never on a phone, **never in Safari or Firefox**. Only headless
  Chrome 159-class and Node 24 (WebCrypto X25519). Whether other browsers have non-extractable X25519 in WebCrypto
  is unchecked; they are refused if they do not.
- **The JavaScript Noise implementation has not been independently audited** and is a second implementation next to Go's.
  Only the vectors, the fake relay and the live Go server say it interoperates. The condition "more than one
  positive IKpsk2 vector in `vectors.json`" (ADR 0004 condition 2) **was not done in the slice as first written** (one
  vector carried the whole pairing path) and **is done now**: the review round below added 3 further key sets and 64
  faults (see agy M6 in that table, `docs/V6_VECTORS.md`, ADR 0004). Condition 4 (JS Noise in the review pack before
  G1) is still open: an agy neon round on W2 exists, but no review page was filed and no independent read.
- **Replay and tamper**: replay of a DATA frame, a flipped byte and wrong-direction frames are vector cases and a
  node test (tampered frame closes the session). A replayed IKpsk2 message 1 is covered by the Go side (A3); in the
  browser the replay case is "the same link a second time", which the server refuses.
- **No server-emitted pairing link and no phase 0 layout** (see above). The panel takes a pasted link or a page fragment.
- The server's idle limit gives the owner about 5 minutes after the device's confirm frame; the client waits 6 minutes then fails.
- The web client reaches only the relay the serving aiagent is configured with (CSP). Browser WebSocket errors are
  opaque, so "revoked" and "relay down" look the same.
- Timing and key wiping in JavaScript are best effort (ADR 0004). Web-served JavaScript is trusted code.
- `npm audit` was not run on `web/relay` in this slice (the lock is the spike's, plus esbuild 0.28.1).
- The CI step runs `npm test` in `web/relay`; the browser test is run by hand (`-tags browser`, needs Chrome), not in CI.

## Review findings and fixes (round 1)

AI-assisted review, not an independent cryptographic audit. agy neon (Gemini 4 Neon High) reviewed W2; a verifier
confirmed each finding with a failing test and ran an independent JS to Go Noise cross-check (359 negative rows, IK
and IKpsk2 positives in both directions, the WebCrypto key path) that found no incompatibility. Severities are the
verifier's, after downgrade. The proof tests were copied into the repo, seen RED, then the fixes were made.

| Finding (severity) | Fix | Test |
|---|---|---|
| agy H1 (Medium): the key store and the client are shared by every account in a browser profile; sign-out left the client and its connection alive | IndexedDB database per signed-in user (`dbNameFor`, `aiagent-relay-test:<role:name:osUser>`); `AiagentRelayUI.reset()` closes the connection, drops the client, the last answer and the panel; app.js calls it on sign-out, on a change of identity and when the switch goes off; `start()` resets when the identity differs | `M1 the pairing lives in a database per signed-in user` (node); browser test step 12: sign-out removes the panel and `AiagentRelayUI.state()` is `off`, the second account sees "Not paired", two databases exist, the first account's own pairing is back after signing in again |
| agy H2 (Medium): a fragment link paired at once and silently replaced a live pairing, leaving the old socket open | a fragment is only shown (server id, relay host, a warning that the page address supplied it) and pairs on a click; with an existing pairing a second warning says it will be replaced; `client.pair()` refuses with `already_paired` unless `replace: true`, and closes the old connection when it goes ahead | `M2 a second link does not replace a live pairing...` (node); browser steps 9 and 9b: no pairing for 1.5 s without a click, Cancel sends nothing (the same ticket pairs afterwards), the replace warning appears while paired |
| agy M6 / ADR condition 2 (Medium): one IKpsk2 vector, negatives flipped only the last bit, no reasons, no WebCrypto path in the harness | Go generator: 3 further key/psk/ephemeral sets, 64 faults with reasons (auth, dh, length, payload), harness checks the reason and runs the non-extractable WebCrypto path; the first 68 results are unchanged | `TestVectorsV2HandshakeFaults`, `TestVectorsV2HandshakeSets` (Go); `vectors.test.mjs` 149/149 and two harness self-tests (a wrong reason, an extractable key); `TestVectors` (the file regenerates byte for byte) |
| agy M1 (Low): `--relay-url` could put `*`, `;`, `,` into the CSP | `relayTestOrigin` accepts only a plain host (DNS name, IPv4, bracketed IPv6) with a valid port, no credentials, `wss` (`ws` only for localhost, 127.0.0.1, ::1); `pageCSP` falls back to the default header for any CSP-significant character | `TestRelayTestOriginRefusesCSPInjection`, `TestRelayTestOrigin` (cmd/aiagent), `TestRelayTestOriginWithCSPCharactersFallsBack` (world) |
| agy M2 (Low): `store.save` was three writes; two tabs could leave a device key with another tab's token; the comment "both or neither" was false; hex read leniently | one record, one put (wrap key, device key pair, encrypted secrets, bound to the device key hash by AAD); strict `fromHex`; a record that does not decrypt or bind is "wiped" | `M2 (store) a failing save leaves the old pairing whole; two tabs...` (40 racing double saves, none lost, each device key matches its token), `...invalid hex...`, `the stored record holds no clear token` (one key in the store) |
| agy M3 (Low): the fragment stayed in the address bar with the switch off or before boot | app.js reads the fragment once at script start and removes it with `history.replaceState` whatever the switch or user; it only reaches the panel when the switch is on | browser step 9c: switch off, link opened, no `#`, nothing of the client fetched or defined, no panel |
| agy M4.1 (Low/Info): no session lifetime in JS | `Session` ends at the same bounds as `internal/relaycrypto` (2^20+16 frames per direction, 512 MiB+1, 24 h+1 min), class `session_expired` | `TestXcheck_JSSessionStopsAtTheFrameLimit` (Go, drives the JS) |
| agy M4.2 (rejected as Medium, Info): no WINDOW_UPDATE for DATA+END_STREAM | not changed: the Go mux never sends data with END_STREAM in the same frame (relaymux/stream.go); noted | n/a |
| agy M5 (Low): no dial timeout, unbounded receive queue | `dialTimeoutMs` (15 s, class `timeout`, the socket is closed); the receive queue is capped at 256 messages and the connection cut | `L7 a socket that never opens ends the dial with class timeout and is closed` |
| O1 (Low): `get()` left the socket open on a timeout, called everything "revoked", two concurrent calls opened two connections | failed request closes its connection; one shared connect; calls serialised; states: `revoked` only for 401/403, `lost` for a refused or dropped connection ("Connection failed or revoked"), `failed` for timeout, 404 and the rest | `O1 a request timeout closes the socket and says failed`, `O1 concurrent get() calls share one connection`, `O1 revoked is only shown when the server says so...`; browser step 10 expects `lost` with an alert naming both |
| agy L2 (Low/Info): lenient link parser | canonical base64url only (trailing bits must be zero, exact length), duplicate parameters refused, a prefix before `#` must be an https URL without credentials, decoding errors have class `bad_link` | `L2 link parser...` |
| agy L5 (Low): build comment said `npm ci` | `npm ci --ignore-scripts` in `build.mjs`, the bundle test message, the docs; `web/relay/.npmrc` has `ignore-scripts=true` | `link-bundle.test.mjs` (bundle is what the build makes) |
| agy L3 (Info): a WebCrypto DOMException from the static DH was not a handshake error | `sdh()` turns any engine error into a `NoiseError` with reason `dh` | `webcrypto-low.test.mjs`, the low-order fault vectors through the WebCrypto path |
| agy I (Info): redundant zero check; nonce-limit error relabelled | the zero check stays and says why (defence in depth, an equivalent mutant today); the nonce limit is refused as such; `CipherState` takes a lowered limit for tests | `I nonce limit: with a lowered limit...` |
| mutation run: m2 length check, payload checks survived | the exact-length check became "shorter than the minimum" (a length fault) and the payload check now stands alone, for message 1 and message 2 | `web/relay/xcheck/mutate.sh`: dropping each now fails the vectors (2 failures each) |

Also added: the secret scan of the browser test covers DOM attributes and the raw IndexedDB record; the review's
proof tests are kept (`web/relay/test/review-w2.test.mjs`, `internal/relaycrypto/xcheck_node_test.go` with
`web/relay/xcheck/jsrpc.mjs`, `cmd/aiagent/review_w2_test.go`).

Still unverified after this round: a real Worker; Safari, Firefox and a phone; two accounts in a real browser (the
browser test uses one headless Chrome profile and the admin and a user token); a revoked device against a real
Worker (a refused upgrade looks the same as an outage); the JS Noise code has had one AI-assisted review and no
independent audit; the cross-check and the vectors are produced by the Go side they test. ADR 0004 condition 4 is open.
