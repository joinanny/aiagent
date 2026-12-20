// X1 interop matrix, Node row: the shipped web relay client (web/relay/src) against a LIVE local stack that
// scripts/relay-interop.sh started (`aiagent serve --relay-noise` + `wrangler dev --local`). Pair from the
// link the server issues, the owner's six digits through the admin API, IK reconnect from the stored keys,
// /me, /snapshot, /events, revoke. Prints `RESULT|node|<scenario>|PASS|FAIL|<detail>` lines for the script.
// Test payloads only; ephemeral keys; no network beyond 127.0.0.1.
//
// Env: AIAGENT_INTEROP_SERVER (http://127.0.0.1:<port>), AIAGENT_INTEROP_TOKEN (admin token),
//      AIAGENT_INTEROP_CLIENT_SRC (optional: another copy of web/relay/src; the script's mutation check uses it).
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = path.resolve(process.env.AIAGENT_INTEROP_CLIENT_SRC || path.join(here, '..', 'web', 'relay', 'src'));
const { createRelayClient } = await import(pathToFileURL(path.join(src, 'client.mjs')).href);
const { createStore, memoryBackend } = await import(pathToFileURL(path.join(src, 'store.mjs')).href);

const server = process.env.AIAGENT_INTEROP_SERVER;
const admin = process.env.AIAGENT_INTEROP_TOKEN || '';
if (!server) {
  console.error('AIAGENT_INTEROP_SERVER is not set: run scripts/relay-interop.sh');
  process.exit(2);
}
const SCENARIOS = ['pair', 'sas', 'ik', 'me', 'snapshot', 'events', 'revoke'];
const done = new Set();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const oneLine = (s) => String(s).replace(/[\r\n|]+/g, ' ').slice(0, 300);
const report = (name, err) => {
  console.log(`RESULT|node|${name}|${err ? 'FAIL' : 'PASS'}|${err ? oneLine(err.message || err) : ''}`);
  done.add(name);
};
let failed = false;
const step = async (name, f) => {
  if (failed) return; // later steps are reported "not reached" below
  try {
    await f();
    report(name);
  } catch (e) {
    failed = true;
    report(name, e);
  }
};
const until = async (what, cond, ms = 15000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(50)) if (await cond()) return;
  throw new Error('timed out waiting for ' + what);
};
// the server allows one write a second per token (429 AIAGENT_SLOW_DOWN): wait it out, as the owner's page does
const post = async (p, body, tries = 6) => {
  for (let i = 0; ; i++) {
    const r = await post1(p, body);
    if (r.status !== 429 || i >= tries) return r;
    await sleep(1100);
  }
};
const post1 = async (p, body) => {
  const r = await fetch(server + p, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Aiagent-Token': admin }, body: JSON.stringify(body) });
  const text = await r.text();
  let json = null;
  try { json = JSON.parse(text); } catch {}
  return { status: r.status, json };
};

const store = createStore(memoryBackend());
const mk = (extra = {}) => createRelayClient({
  store, WebSocketImpl: globalThis.WebSocket, sasWaitMs: 60000, pairTries: 60, dialTimeoutMs: 8000,
  eventDelays: { baseMs: 100, maxMs: 500 }, ...extra,
});
let client = mk();
let sas = '';
let deviceId = '';
let pairing;
let evs;
const eventNames = [];

try {
  await step('pair', async () => {
    const issued = await post('/aiagent/api/connect/pair', { origin: server });
    const link = (issued.json?.details ?? issued.json)?.relayLink;
    if (issued.status !== 200 || !link) throw new Error(`the server gave no relayLink (status ${issued.status}; is --relay-noise on?)`);
    pairing = client.pair(link, { onSas: (s) => (sas = s) });
    pairing.catch(() => {}); // surfaced by the sas step
    await until('the six digits', () => sas || client.state === 'failed', 40000);
    if (!/^\d{6}$/.test(sas)) throw new Error('no six-digit SAS (state ' + client.state + ' ' + client.detail.class + ')');
  });

  await step('sas', async () => {
    let last;
    for (let i = 0; i < 80; i++) { // the server parks the pairing a moment after the confirm frame
      last = await post('/aiagent/api/connect/pair/confirm', { sas });
      if (last.status === 200) break;
      await sleep(250);
    }
    if (last.status !== 200) throw new Error('confirm never answered 200 (last ' + last.status + ')');
    const st = await pairing;
    if (st !== 'connected') throw new Error('pairing ended in ' + st);
    deviceId = (await store.load())?.deviceId || '';
    if (!deviceId) throw new Error('no device id was stored');
  });

  await step('ik', async () => {
    // a new page load: a fresh client over the stored keys, no ticket
    client.close();
    client = mk();
    if ((await client.init()) !== 'connecting') throw new Error('stored pairing not found');
    const st = await client.connect({ tries: 20 });
    if (st !== 'connected') throw new Error('state ' + st);
  });

  for (const route of ['me', 'snapshot']) {
    await step(route, async () => {
      const r = await client.get('/' + route);
      if (r.status !== 200 || !r.json || typeof r.json !== 'object') throw new Error(`GET /${route}: status ${r.status}`);
    });
  }

  await step('events', async () => {
    evs = client.events({ onEvent: (e) => eventNames.push(e.name) });
    evs.start();
    await until('the hello event', () => eventNames.length > 0, 20000);
    if (eventNames[0] !== 'hello') throw new Error('first event is ' + eventNames[0]);
  });

  await step('revoke', async () => {
    const r = await post(`/aiagent/api/connect/devices/${deviceId}/revoke`, {});
    if (r.status !== 200) throw new Error('revoke answered ' + r.status);
    // the server says so: the client's state becomes `revoked` (what the screen shows), by the stream's
    // E_REVOKED or a 401 inside the session; and no later call works
    await until('the client state to become revoked', () => client.state === 'revoked', 20000);
    let ok = false;
    try { await client.get('/me'); } catch { ok = true; }
    if (!ok) throw new Error('GET /me still worked after the revoke');
  });
} finally {
  for (const s of SCENARIOS) if (!done.has(s)) console.log(`RESULT|node|${s}|FAIL|not reached`);
  try { client.close(); } catch {}
}
process.exit(failed ? 1 : 0);
