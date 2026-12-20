// W1 live check: each web candidate (W-A, W-B with a raw key, W-B with a WebCrypto non-extractable key)
// pairs nothing and provisions nothing itself; the Go helper (live/server) allows the device keys, then
// each candidate opens the device WebSocket through a local Worker (`wrangler dev --local`), runs Noise IK
// with the Go server and does GET /me over the mux. TEST KEYS AND A TEST TOKEN ONLY. Never deploys.
//
//   WRANGLER=/path/to/relay/node_modules/.bin/wrangler node live/live.mjs
// Without WRANGLER it uses <repo>/relay/node_modules/.bin/wrangler; it exits 2 (not 0) when no Worker can start.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync, existsSync, mkdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createServer } from 'node:net';
import { fileURLToPath } from 'node:url';
import { webcrypto } from 'node:crypto';
import * as wb from '../w-b/relay.mjs';
import { generateStaticKey } from '../w-b/webcrypto.mjs';
import { x25519 } from '@noble/curves/ed25519.js';
import * as wa from '../w-a/relay.mjs';

const spike = fileURLToPath(new URL('..', import.meta.url));
const repo = join(spike, '..', '..');
const relayDir = join(repo, 'relay');
const TOKEN = 'TEST-ONLY-SPIKE-TOKEN';
const EXPECT = '{"test":true,"relay":"w1-spike"}';
const hex = (b) => Buffer.from(b).toString('hex');
const unhex = (s) => new Uint8Array(Buffer.from(s, 'hex'));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const freePort = () => new Promise((res) => { const s = createServer(); s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => res(p)); }); });

async function startWorker() {
  const wrangler = process.env.WRANGLER || join(relayDir, 'node_modules', '.bin', 'wrangler');
  if (!existsSync(wrangler)) {
    console.error(`no wrangler at ${wrangler}: set WRANGLER or run npm ci in relay/`);
    process.exit(2);
  }
  const tmp = mkdtempSync(join(tmpdir(), 'relay-spike-wrangler-'));
  // the Worker's real config with the two local edits the Go e2e test (startWorker) makes
  const cfg = readFileSync(join(relayDir, 'wrangler.toml'), 'utf8');
  let local = cfg.replace('main = "src/index.ts"', `main = ${JSON.stringify(join(relayDir, 'src', 'index.ts'))}`).replace('limit = 20,', 'limit = 100000,');
  if (local === cfg || !local.includes('limit = 100000,')) throw new Error('relay/wrangler.toml changed shape');
  writeFileSync(join(tmp, 'wrangler.toml'), local);
  const port = await freePort();
  const p = spawn(wrangler, ['dev', '--local', '-c', join(tmp, 'wrangler.toml'), '--ip', '127.0.0.1', '--port', String(port), '--persist-to', join(tmp, 'state')], {
    cwd: relayDir, detached: true, stdio: ['ignore', 'pipe', 'pipe'],
    env: { ...process.env, CI: '1', WRANGLER_SEND_METRICS: 'false', WRANGLER_LOG_PATH: join(tmp, 'logs'), CLOUDFLARE_API_TOKEN: '', CLOUDFLARE_ACCOUNT_ID: '' },
  });
  let log = '';
  p.stdout.on('data', (d) => (log += d));
  p.stderr.on('data', (d) => (log += d));
  const stop = () => { try { process.kill(-p.pid, 'SIGTERM'); } catch {} };
  const base = `127.0.0.1:${port}`;
  for (const end = Date.now() + 90_000; Date.now() < end;) {
    if (p.exitCode !== null) throw new Error(`wrangler exited: ${log.slice(-800)}`);
    try { await fetch(`http://${base}/v0/server/aaaaaaaaaaaaaaaaaaaaaaaaaa`); return { url: `ws://${base}`, stop }; } catch {}
    await sleep(300);
  }
  stop();
  throw new Error('the Worker did not start in 90 s');
}

function startGoServer(url, devicePubs) {
  const bin = join(spike, 'live', 'bin', 'server');
  mkdirSync(join(spike, 'live', 'bin'), { recursive: true });
  execFileSync('go', ['build', '-tags', 'relayspike_live', '-o', bin, './web/relay-spike/live/server'], { cwd: repo, stdio: 'inherit' });
  const args = ['-url', url, '-token', TOKEN, ...devicePubs.flatMap((p) => ['-device', hex(p)])];
  const p = spawn(bin, args, { stdio: ['pipe', 'pipe', 'pipe'] });
  let errLog = '';
  p.stderr.on('data', (d) => (errLog += d));
  return new Promise((res, rej) => {
    let out = '';
    p.stdout.on('data', (d) => {
      out += d;
      const nl = out.indexOf('\n');
      if (nl >= 0) res({ info: JSON.parse(out.slice(0, nl)), stop: () => p.stdin.end(), log: () => errLog });
    });
    p.on('exit', (c) => rej(new Error(`go server exited ${c}: ${errLog}`)));
  });
}

// a WebSocket that hands binary messages out one at a time
function openWS(url, protocols) {
  return new Promise((res, rej) => {
    const ws = new WebSocket(url, protocols);
    ws.binaryType = 'arraybuffer';
    const queue = [];
    const waiters = [];
    let closed = null;
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') return; // relay control text, not for us
      const b = new Uint8Array(ev.data);
      waiters.length ? waiters.shift().res(b) : queue.push(b);
    };
    ws.onclose = (ev) => { closed = ev; while (waiters.length) waiters.shift().rej(new Error(`closed ${ev.code}`)); };
    ws.onerror = () => rej(new Error('websocket error'));
    ws.onopen = () => res({
      ws,
      send: (b) => ws.send(b),
      recv: (ms = 10_000) => queue.length ? Promise.resolve(queue.shift()) : closed ? Promise.reject(new Error(`closed ${closed.code}`)) :
        new Promise((r, j) => { const w = { res: r, rej: j }; waiters.push(w); setTimeout(() => j(new Error('timeout')), ms); }),
      close: () => ws.close(),
    });
  });
}

// one live run: IK handshake, then GET /me on stream 1. Returns timings.
async function runOne(name, device, relayUrl, serverId, mux) {
  const t0 = performance.now();
  let conn;
  for (let i = 0; ; i++) { // the Worker learns the allow list a moment after the server connects
    try { conn = await openWS(`${relayUrl}/v0/device/${serverId}`, ['aiagent.relay.v1', `aiagent.device.${device.hash}`]); break; } catch (e) { if (i > 60) throw e; await sleep(500); }
  }
  if (conn.ws.protocol !== 'aiagent.relay.v1') throw new Error(`relay chose ${conn.ws.protocol}`);
  const t1 = performance.now();
  const st = await device.startReconnect();
  conn.send(st.message1);
  const session = await st.finish(await conn.recv());
  const t2 = performance.now();
  const body = new TextEncoder().encode(JSON.stringify({ method: 'GET', path: '/me', headers: { 'X-Aiagent-Token': TOKEN } }));
  conn.send(await session.sealData(await mux.encode({ kind: 1, streamId: 1, flags: 1, body })));
  let status;
  const chunks = [];
  for (;;) {
    const f = await mux.decode(await session.openData(await conn.recv()));
    if (f.streamId !== 1) continue; // connection-level frames (WINDOW_UPDATE, PING) are not needed here
    if (f.kind === 1) status = JSON.parse(new TextDecoder().decode(f.body)).status;
    else if (f.kind === 2) chunks.push(...f.body);
    else if (f.kind === 4 || f.kind === 5) throw new Error(`stream ended with kind ${f.kind}`);
    if (f.flags & 1) break;
  }
  const t3 = performance.now();
  conn.close();
  const got = new TextDecoder().decode(Uint8Array.from(chunks));
  const ok = status === 200 && got === EXPECT;
  return { name, ok, status, body: got, connectMs: +(t1 - t0).toFixed(1), handshakeMs: +(t2 - t1).toFixed(1), requestMs: +(t3 - t2).toFixed(1) };
}

const worker = await startWorker();
let go;
try {
  const A = await wa.load();
  const keyA = A.generateKey();
  const privB = x25519.utils.randomSecretKey();
  const keyC = await generateStaticKey(webcrypto.subtle); // non-extractable CryptoKey
  go = await startGoServer(worker.url, [keyA.public, x25519.getPublicKey(privB), keyC.publicKey]);
  const { serverId, serverPublic, serverSigningPublic } = go.info;
  const pin = { serverId, serverPublic: unhex(serverPublic), serverSigningPublic: unhex(serverSigningPublic) };
  const results = [];
  results.push(await runOne('W-A (Go WASM)', A.device({ staticPrivate: keyA.private, ...pin }), worker.url, serverId, A.mux));
  results.push(await runOne('W-B (noble, raw key)', wb.createDevice({ staticPrivate: privB, ...pin }), worker.url, serverId, wb.mux));
  results.push(await runOne('W-B (noble, WebCrypto non-extractable static key)', wb.createDevice({ staticKey: keyC, ...pin }), worker.url, serverId, wb.mux));
  console.log(JSON.stringify(results, null, 1));
  process.exitCode = results.every((r) => r.ok) ? 0 : 1;
} catch (e) {
  console.error('live check failed:', e, go?.log?.());
  process.exitCode = 1;
} finally {
  go?.stop();
  worker.stop();
  setTimeout(() => process.exit(), 500);
}
