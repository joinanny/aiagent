# V6 slice R3: relay cost harness (HTTP over Noise on the preview Worker)

Status: **harness ready, short run done (2026-12-15), long run pending.** Test payloads only, ephemeral keys, public
WebSocket endpoints only. Nothing was deployed or changed on Cloudflare and no credential was used. AI-assisted work,
not an audit.

## Method

`internal/relayclient/cost_live_test.go`, `TestCostLive`. It starts an in-process Go server (ephemeral identity,
serverId from the key, one bound test device) connected outbound to the Worker, and a Go device client. The server runs
the **real** `Bridge`, `NoiseHandler`, Noise IK and `relaymux`; the service behind the bridge is a **fixed fake**
(`costApp`: a deterministic 2 KB JSON snapshot; `costStream`: a hello frame then `: keepalive` every 20 s). It is not
the world app: real event traffic (a busy session) would add data frames on top of these numbers.

Three phases of N minutes each, one device connection per phase (re-dialled and counted if it ends early):

| Phase | Traffic |
|---|---|
| poll | `GET /snapshot` over the mux every 4 s (the web app's polling) |
| sse | one `GET /events` stream, keepalive every 20 s |
| idle | a Noise session with nothing but a device text `ping` every 20 s (Worker auto-responds `pong`) plus the server's own 30 s heartbeat |

Counted on both sockets (server socket and device socket), per phase: connections (HTTP upgrades), binary and text
messages in and out, bytes, device reconnects, failures, wall clock, p50 round trip for polls. The harness keeps itself
under the relay's limit of 20 upgrades per IP per 60 s (it waits when 18 are in the last 61 s) and waits 61 s on a 429.
The server's `ConnIdleTimeout` is the product default (5 min: no payload either way closes a device connection), so in
the idle phase a long run shows reconnects every 5 min; `AIAGENT_RELAY_COST_CONN_IDLE=24h` lifts that to see pure
keepalive cost.

## Run

Dry run, no network (needs `cd relay && npm ci`; shrunk intervals; also runs as `TestCostHarnessLocal`):

```
AIAGENT_RELAY_COST_URL=local AIAGENT_RELAY_COST_MINUTES=0.1 go test -count=1 -run TestCostLive -v ./internal/relayclient
```

Short live run (what was run here, 6 min):

```
AIAGENT_RELAY_COST_URL=wss://aiagent-relay-v0.hotkhwan.workers.dev AIAGENT_RELAY_COST_MINUTES=2 go test -count=1 -timeout 30m -run TestCostLive -v ./internal/relayclient
```

**The 1-hour version (3 h 10 min in total, owner runs it):**

```
AIAGENT_RELAY_COST_URL=wss://aiagent-relay-v0.hotkhwan.workers.dev AIAGENT_RELAY_COST_MINUTES=60 go test -count=1 -timeout 4h -run TestCostLive -v ./internal/relayclient 2>&1 | tee r3-run.log
```

Keep the Mac awake (`caffeinate -i` in front). Note the start and end time (UTC) and the serverId printed on the first
`COST|` line, then read the dashboard (below). Only `COST|` lines are results; the `client:` lines are the server
client's log.

## Short run result (2026-12-15, Mac, Thailand, preview Worker version 05522aa1, 2 min per phase)

serverId `hs5i7nt6lxjxcir3x5k2vg3hlx`, PASS in 367 s, 0 failures, 0 reconnects, 0 retries.

| Phase | Wall | Server socket binary out/in | Server socket text out/in | Device socket binary out/in | Device socket text out/in | Bytes server out/in | Bytes device out/in | Work done |
|---|---|---|---|---|---|---|---|---|
| poll | 2 m | 92/32 | 4/5 | 32/92 | 0/0 | 68204/4038 | 3788/67820 | 30 polls, p50 80 ms |
| sse | 2 m | 14/8 | 4/5 | 9/14 | 0/0 | 667/562 | 432/595 | 1 stream, 6 frames seen |
| idle | 2 m | 1/1 | 4/5 | 1/1 | 5/5 | 68/222 | 116/68 | 5 pings, 5 pongs |

"out" is written by the Go side (what the Durable Object receives, billable as incoming); "in" is what it sends.
Each phase made 1 device upgrade; the server's single upgrade was before phase 1. The text messages on the server
socket are the allowlist control message and the 30 s `ping` heartbeat. One poll costs about 3 messages into the DO
(request frame plus mux/window frames) and about 1 in each direction on the other socket.

Derived per active server, **as if that phase's traffic ran 24 h a day** (list price, 30 days, no allowance subtracted,
duration excluded):

| Phase | Upgrades/day | WS msgs into DO/day (low-high) | DO requests/day (low-high) | USD/month (low-high) |
|---|---|---|---|---|
| poll | 2 | 89,278 - 92,158 | 4,466 - 4,610 | 0.020 - 0.021 |
| sse | 2 | 16,559 - 19,439 | 830 - 974 | 0.004 |
| idle | 2 | 1,440 - 7,919 | 74 - 398 | 0.000 - 0.002 |

Arithmetic: DO requests = upgrades + incoming WS messages / 20; Worker requests = upgrades. "Low" leaves out text
`ping` messages (the Worker answers them with an automatic response; whether Cloudflare bills them is not verified),
"high" counts them. Two upgrades per day are assumed (one server socket, one device session); only re-dials that
happened in the run are scaled with time. These are projections from 2-minute samples: treat the order of magnitude as
indicative, not the third digit.

Duration is not measured. Upper bound if the object never hibernates: 128 MB x 86,400 s = 10,800 GB-s/day = 324,000
GB-s/month, which at list price is $4.05 per server-month and would use 81% of the 400,000 GB-s included per account.
That bound dominates every request cost above, so **duration is the number that decides**, and only the dashboard has it.

## Prices used (read 2026-12-15)

- Workers: https://developers.cloudflare.com/workers/platform/pricing/ (Standard: 10 M requests/month included, then
  $0.30 per million; $5/month minimum).
- Durable Objects: https://developers.cloudflare.com/durable-objects/platform/pricing/ (paid: 1 M requests/month
  included then $0.15/M; duration 400,000 GB-s/month included then $12.50 per million GB-s; incoming WebSocket messages
  billed 20:1, creating a connection is a request, outgoing messages and incoming protocol pings are free; duration is
  billed for the full 128 MB; idle objects eligible for hibernation are not billed for duration; SQLite storage: rows
  read 25 B/month included, then $0.001/M; rows written 50 M included, then $1.00/M; stored 5 GB-month included, then
  $0.20/GB-month).
Read through a page-to-text fetch on that date; re-check the pages before quoting a price to anyone.

## How to read the dashboard for the long run

In the Cloudflare dashboard, Workers & Pages, `aiagent-relay-v0`, Metrics (requests, WebSocket), and the Durable
Objects page of the account (requests, duration GB-s, rows read/written, storage), narrowed to the run's time window.
Record: requests, DO requests, DO duration in GB-s for the window, rows written. Divide the duration by the window
length to get GB-s per hour per active server, then compare with the 10,800 GB-s/day upper bound above. Other tests
on the same Worker add to the same account totals; run it when nothing else uses the preview Worker.

## What is NOT measured

- Cloudflare dashboard numbers: DO duration (GB-s), billed requests, rows read/written, stored data. The counts here
  are the client's view, and Cloudflare's billing of WebSocket auto-responses and Hibernation wake-ups is unverified.
- Hibernation behaviour on the live Worker (whether the object sleeps between 4 s polls, 20 s keepalives or the 30 s
  heartbeat) and therefore the real duration.
- Storage cost (the allowlist and generation are stored; the writes per `allow` message were not counted).
- Real phones, mobile networks, a second location, busy sessions (the stream carries only a hello and keepalives),
  several devices per server, pairing traffic.
- A full hour: the short run has only 2 minutes per phase; the 5 min idle close and any Cloudflare-side eviction or
  close code appear only in the long run.

## Result of the 3-hour run (2026-12-15, preview Worker, client-side counts)

Command: `TestCostLive` with `AIAGENT_RELAY_COST_MINUTES=60` (poll, SSE, idle; 60 minutes each). PASS, 10807 s. These are the harness's own counts, **not** Cloudflare dashboard numbers.

| phase | harness requests | reconnects | projected billed DO requests/day | projected USD/month (excl. duration) |
|---|---|---|---|---|
| poll every 4 s | 900 | 0 | 4408 to 4552 | 0.020 |
| SSE, 20 s keepalive | 1 (one stream) | 0 | 794 to 938 | 0.004 |
| idle (server closes an idle connection after 5 min, harness re-dials) | 176 | 11 | 308 to 663 | 0.004 to 0.005 |

- Request cost is negligible in every phase. The "1 request" of the SSE phase is one HTTP stream over the mux; the billed unit is the WebSocket message (20:1), about 800 to 940 DO requests a day.
- The idle phase measured the product's own 5-minute idle close plus re-dials, not a connection left open; do not read it as the cost of an open idle connection.
- **Still not measured:** Durable Object duration (GB-s) and whether the object hibernates between keepalives on the live Worker. That needs the Cloudflare dashboard (owner account), and a phone for the app side. The duration upper bound stays $4.05 per server per month at list before the 400,000 GB-s included pool.

## Measured on Cloudflare (GraphQL Analytics, same run, 2026-12-15)

Read from `durableObjectsPeriodicGroups` and `durableObjectsInvocationsAdaptiveGroups` for the account that owns `aiagent-relay-v0` (one Durable Object namespace, one server, one device, the harness above). One sample, no real phone.

| phase (UTC) | DO duration GB-s (whole hour) | active time | billed-metric requests (WS messages, billed 20:1) |
|---|---|---|---|
| poll 06:25 to 07:25 | 0.157 | 1.2 s | 3661 |
| SSE 07:25 to 08:25 | 0.058 | 0.46 s | 659 |
| idle 08:25 to 09:25 | 0.058 | 0.45 s | 57 |

- The room hibernates: even the 4-second poll phase shows 1.2 s of active time in an hour, against 460.8 GB-s if it never slept. Duration at list price is below $0.002 per server per month in every phase (poll: 0.157 GB-s x 24 x 30 = 113 GB-s).
- The request count matches the harness projection: 3661 messages an hour is 87.9k a day, 4.4k billed after 20:1.
- Not covered: the invoice (the Billing page is the authority; this is the analytics API), heavier real traffic (an agent streaming output, file frames), several devices, real phones.
