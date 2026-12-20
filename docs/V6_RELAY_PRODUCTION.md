# V6 relay: production Worker (gate G3, owner approved 2026-12-16)

- Worker `aiagent-relay`, route `https://relay.joinanny.com` (Workers custom domain on the joinanny.com zone), version `f1b75aa6-2700-4ad3-be27-113492e497fc` first deploy 2026-12-16.
- Config: `relay/wrangler.production.toml` (same code as the preview Worker `aiagent-relay-v0`, new Durable Object namespace, own rate-limit namespace 4302, observability off, `workers_dev` off).
- Check done after deploy: `TestCostLive` for one minute per phase against `wss://relay.joinanny.com` passed (a Go server and device pair, Noise IK, snapshot, SSE, idle). Not a load test; no real phone.
- Rollback: `cd relay && npx wrangler rollback -c wrangler.production.toml`.
- Use: `aiagent serve --relay-noise --relay-url wss://relay.joinanny.com` (off by default). The pairing link names this origin in `r=`.
- Rules that stay: no `joinanny.com/<customerId>` routing; every public sentence says "AI-assisted review, not an independent audit"; mutation over the relay stays closed until G2 is built (`V6_RELAY_PHASE1_BACKLOG.md`).
- Cost: measured duration per server is negligible (`V6_RELAY_R3_NOTES.md`); set a Cloudflare billing alert in the dashboard (not possible from wrangler).
