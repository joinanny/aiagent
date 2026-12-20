# V6 relay slice X1: interop matrix (partial)

Status: **partial.** Go and Node rows run locally and in the CI job `relay-interop`; the Dart row is
manual. Test payloads only (gate G1 unchanged). No product code changed.

## Run it

```
cd relay && npm ci
cd ../web/relay && npm ci --ignore-scripts
cd ../.. && scripts/relay-interop.sh
```

Needs go, node 22+, curl and python3 (free ports). It uses a throw-away state dir and `HOME`, builds `aiagent`
with `go build`, starts `wrangler dev --local` with the Worker's real `relay/wrangler.toml` (absolute `main`,
per-IP limit raised so several clients can share 127.0.0.1) and `aiagent serve --relay-noise`, runs the rows in
turn against that one stack, prints the matrix and exits non-zero if any cell is not PASS.

```
client pair     sas      ik       me       snapshot events   revoke
go     PASS     PASS     PASS     PASS     PASS     PASS     PASS
node   PASS     PASS     PASS     PASS     PASS     PASS     PASS
dart   SKIPPED  SKIPPED  SKIPPED  SKIPPED  SKIPPED  SKIPPED  SKIPPED
```

Env: `AIAGENT_MOBILE_DIR` (aiagentMobile checkout, enables the Dart row), `AIAGENT_FLUTTER` (flutter binary),
`AIAGENT_INTEROP_ONLY=go,node,dart`, `AIAGENT_INTEROP_REQUIRE_DART=1` (a skipped Dart row fails the run),
`AIAGENT_INTEROP_MUTATE=node-revoke`, `AIAGENT_INTEROP_KEEP=1` (keep logs; kept anyway on a red run).

## What each row does

Every row uses only public routes: `POST /aiagent/api/connect/pair` for the link (`relayLink`), the relay's
device WebSocket, Noise, the mux, `POST /connect/pair/confirm` for the owner's six digits, and
`POST /connect/devices/<id>/revoke`. The server's admin token stays in the script and the runners.

| Scenario | Pass means |
|---|---|
| pair | the link parses, the Worker admits the device, the handshake ends with a six-digit SAS |
| sas | the owner's digits are accepted (200) and a token (not the root token) and a device id come back inside the Noise session |
| ik | a new connection from the stored keys, without a ticket, completes IK |
| me, snapshot | `GET` over the relay with the minted token answers 200 with a JSON object |
| events | `GET /events` opens (200) and the first event is `hello` |
| revoke | after the revoke the relay session ends, the event stream is gone, and a new IK is refused (Go); the client state becomes `revoked` and `GET /me` fails (Node) |

- **go**: `internal/relayclient/interop_live_test.go`, `TestInteropLiveGoClient`. Skipped unless
  `AIAGENT_INTEROP_SERVER` is set, so `go test ./...` never needs the stack. It reuses the package's test device.
- **node**: `scripts/relay-interop-node.mjs`, the shipped client modules `web/relay/src` (Node's `WebSocket`,
  in-memory store). Not the browser: IndexedDB, CSP and the UI are covered only by the `-tags browser` tests.
- **dart**: runs `flutter test --tags relay_live test/relay_live_test.dart` in the aiagentMobile checkout against the
  same stack. That test is one flow, so the row is all PASS or all FAIL; it cannot say which step failed (read
  `dart.log` in the kept work dir). Absent `AIAGENT_MOBILE_DIR`, the test file or `flutter`: **SKIPPED**, which is not
  green and does not count as a pass.

## Why Dart is not in CI

The Dart client lives in the separate aiagentMobile repository (GitLab, private), which this repo's CI cannot
check out, and its test needs the Flutter SDK. Putting a copy or a submodule here would bypass that repo's
review. The row is run by hand before a relay release: `AIAGENT_MOBILE_DIR=<checkout> scripts/relay-interop.sh`.

## Deliberate failure

`AIAGENT_INTEROP_MUTATE=node-revoke scripts/relay-interop.sh` runs the Node row with a copy of the client
(`scripts/relay-interop-mutate.py`) that no longer treats a 401/403 or the stream's `E_REVOKED` as revoked.
Result: `node/revoke` FAIL ("timed out waiting for the client state to become revoked"), the matrix says RED and
the exit status is 1. The copy sits in `web/relay/.interop-mutant.<pid>` (so noble resolves) and is removed on exit.

## What is not covered

- The Dart row in CI; a Dart run on a device or simulator (the Dart test runs on the host VM).
- The browser client (see `-tags browser` tests), Safari, Firefox, a phone, a real (deployed) Worker, TLS.
- Negative cases (wrong ticket, wrong digits, replay, stale allow list): they stay in the Go e2e tests and the JS suites.
- Cross-client matrices beyond one server version: the server is always the Go server built from this checkout.
- The job has not run on a GitHub runner; Node 22 and `ubuntu-latest` are assumed from `relay-e2e`.
- One write per second per token is enforced by the server (429): the runners wait it out and retry, as the owner's page would.
