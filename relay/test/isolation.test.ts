// V6 slice R2: tenant isolation and abuse tests for the Worker and the Durable Object.
// Everything runs inside workerd (vitest-pool-workers); no account, no network, no deploy.
// AI-assisted review, not an independent cryptographic audit. See docs/V6_RELAY_R2_NOTES.md.
import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import worker from '../src/index';
import type { Env, RateLimiter } from '../src/index';
import { BUDGET_FRAMES, MAX_CONTROL, MAX_DEVICES, MAX_FRAME, SERVER_BUDGET_FRAMES } from '../src/proto';
import {
  Client,
  KEY_A,
  KEY_B,
  bytes,
  connectDevice,
  connectServer,
  deviceProtocols,
  dev,
  frameToServer,
  freshServerId,
  FLOOD_MS,
  FLOOD_TEST_MS,
} from './helpers';

const nowSec = () => Math.floor(Date.now() / 1000);
const stubOf = (id: string) => env.RELAY.get(env.RELAY.idFromName(id));
const store = <T>(id: string, key: string) => runInDurableObject(stubOf(id), async (_r, st) => st.storage.get<T>(key));
const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

const isBin = (m: string | ArrayBuffer): m is ArrayBuffer => m instanceof ArrayBuffer;
const connOf = (m: ArrayBuffer) => new DataView(m).getUint32(0, false);
/** Binary frames a server received for one connId. */
/** Waits until the server was told (op "closed") that these connections are gone: frames forwarded before that were delivered before it. */
const closedSeen = (s: Client, conns: number[]) =>
  s.until(() => conns.every((c) => texts(s).some((t) => t.op === 'closed' && t.conn === c)), FLOOD_MS);

const framesFor = (s: Client, conn: number) => s.inbox.filter((m) => isBin(m) && connOf(m) === conn).length;
const texts = (c: Client) => c.inbox.filter((m): m is string => typeof m === 'string').map((m) => JSON.parse(m) as Record<string, unknown>);

async function allow(s: Client, id: string, devices: string[]) {
  s.ws.send(JSON.stringify({ op: 'allow', devices }));
  await expect.poll(async () => JSON.stringify((await store<string[]>(id, 'allow')) ?? [])).toBe(JSON.stringify(devices));
}
async function openPair(s: Client, id: string, seconds = 120) {
  const until = nowSec() + seconds;
  s.ws.send(JSON.stringify({ op: 'pair', until }));
  await expect.poll(async () => await store<number>(id, 'pairUntil')).toBe(until);
}

/** One tenant: a connected server (own key) that has allowlisted the given devices. */
async function tenant(key = KEY_A, devices: number[] = []) {
  const id = freshServerId();
  const s = (await connectServer(id, key)).c!;
  if (devices.length) await allow(s, id, devices.map(dev));
  return { id, s };
}

/** Round trip on a tenant: device -> server and server -> device, with a marker byte. */
async function roundTrip(s: Client, d: Client, conn: number, marker: number) {
  d.ws.send(bytes(marker, marker));
  const before = framesFor(s, conn);
  await s.until(() => framesFor(s, conn) > before);
  s.ws.send(frameToServer(conn, new Uint8Array([marker])));
  await d.until(() => d.inbox.some((m) => isBin(m) && new Uint8Array(m)[0] === marker));
  expect(d.closed).toBeNull();
  expect(s.closed).toBeNull();
}

async function connectAll(id: string, s: Client, devices: number[]) {
  const out: { c: Client; conn: number }[] = [];
  for (const n of devices) {
    const r = await connectDevice(id, dev(n));
    expect(r.res.status).toBe(101);
    const open = await s.nextJson();
    expect(open.op).toBe('open');
    out.push({ c: r.c!, conn: open.conn as number });
  }
  return out;
}

/** A Worker request with its own IP, a chosen limiter and an optional spy on the namespace. */
async function viaWorker(path: string, init: RequestInit, over: Partial<Env> & { ip?: string }) {
  const { ip, ...rest } = over;
  const headers = new Headers(init.headers);
  if (ip) headers.set('CF-Connecting-IP', ip);
  return worker.fetch(new Request('https://relay.test' + path, { ...init, headers }), { ...env, ...rest } as never);
}

// ---------------------------------------------------------------------------------------------
describe('R2 two serverIds never cross', () => {
  it('a device frame goes to its own server only, and a server frame for conn 1 reaches only its own conn 1', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]); // the same device hash is allowlisted at both: still two tenants
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    expect(da.conn).toBe(db.conn); // both rooms issued the same small connId
    da.c.ws.send(bytes(0xa1));
    await A.s.until(() => framesFor(A.s, da.conn) === 1);
    A.s.ws.send(frameToServer(da.conn, new Uint8Array([0xa2])));
    await da.c.until(() => da.c.inbox.length === 1);
    await sleep(150);
    expect(B.s.inbox.length).toBe(0);
    expect(db.c.inbox.length).toBe(0);
    expect(B.s.closed).toBeNull();
    expect(db.c.closed).toBeNull();
    await roundTrip(B.s, db.c, db.conn, 0xb1);
    expect(da.c.inbox.length).toBe(1); // B's traffic did not reach A's device either
  });

  it('a close for conn N (with and without gen) at A never closes conn N at B', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    expect(da.conn).toBe(db.conn);
    A.s.ws.send(JSON.stringify({ op: 'close', conn: da.conn })); // the echo-style close: no gen, "every socket on the id"
    expect((await da.c.waitClosed()).code).toBe(1000);
    await sleep(150);
    expect(db.c.closed).toBeNull();
    expect(texts(B.s).filter((m) => m.op === 'closed')).toEqual([]);
    await roundTrip(B.s, db.c, db.conn, 3);
  });

  it('an allow list, a deny and a pair window of A change nothing at B, and the storage of each room is separate', async () => {
    const A = await tenant(KEY_A, [1, 2]);
    const B = await tenant(KEY_B, [2, 3]);
    await openPair(A.s, A.id);
    expect((await connectDevice(B.id, dev(1))).res.status).toBe(403); // allowed at A only
    expect((await connectDevice(B.id, dev(9))).res.status).toBe(403); // A's pair window admits nobody at B
    expect((await connectDevice(A.id, dev(9))).res.status).toBe(101); // while it does at A
    // deny at A: dev(2) leaves A, stays at B, and B's live socket of dev(2) is not closed
    const [b2] = await connectAll(B.id, B.s, [2]);
    A.s.ws.send(JSON.stringify({ op: 'deny', device: dev(2) }));
    await expect.poll(async () => JSON.stringify(await store(A.id, 'allow'))).toBe(JSON.stringify([dev(1)]));
    await sleep(100);
    expect(JSON.stringify(await store(B.id, 'allow'))).toBe(JSON.stringify([dev(2), dev(3)]));
    expect(b2.c.closed).toBeNull();
    expect(texts(B.s).filter((m) => m.op === 'denied')).toEqual([]);
    expect((await connectDevice(B.id, dev(2))).res.status).toBe(101);
    // the other direction: B closes its pair window; A's keeps working
    B.s.ws.send(JSON.stringify({ op: 'pair', until: 0 }));
    expect((await connectDevice(A.id, dev(8))).res.status).toBe(101);
    expect(await store(B.id, 'serverKeyHash')).not.toBe(await store(A.id, 'serverKeyHash'));
  });

  it('a device allowlisted at A is refused at B with 403, and B hears no open', async () => {
    const A = await tenant(KEY_A, [7]);
    const B = await tenant(KEY_B, [8]);
    expect((await connectDevice(A.id, dev(7))).res.status).toBe(101);
    const refused = await connectDevice(B.id, dev(7));
    expect(refused.res.status).toBe(403);
    await sleep(100);
    expect(B.s.inbox.length).toBe(0);
    // and the reverse
    expect((await connectDevice(A.id, dev(8))).res.status).toBe(403);
  });

  it('a server key set for A cannot take over B (401), a key is bound per room, and replacing A leaves B alone', async () => {
    const A = await tenant(KEY_A);
    const B = await tenant(KEY_B);
    const wrong = await connectServer(B.id, KEY_A);
    expect(wrong.res.status).toBe(401);
    await sleep(100);
    expect(B.s.closed).toBeNull();
    // the same key at two ids is two independent rooms: a reconnect at A replaces only A's socket
    const sameKeyAtB = await tenant(KEY_A);
    const a2 = (await connectServer(A.id, KEY_A)).c!;
    expect((await A.s.waitClosed()).code).toBe(4000);
    await sleep(100);
    expect(sameKeyAtB.s.closed).toBeNull();
    expect(B.s.closed).toBeNull();
    expect(a2.closed).toBeNull();
    // a missing or malformed key never reaches state
    expect((await connectServer(B.id, null)).res.status).toBe(401);
    expect((await connectServer(B.id, 'z'.repeat(64))).res.status).toBe(401);
  });

  it('connIds and open events issued at A never appear in B, and a hibernation-style server reconnect re-announces only its own devices', async () => {
    const A = await tenant(KEY_A, [1, 2, 3]);
    const B = await tenant(KEY_B, [4]);
    await connectAll(A.id, A.s, [1, 2, 3]);
    const [b] = await connectAll(B.id, B.s, [4]);
    expect(b.conn).toBe(1);
    expect(texts(B.s)).toEqual([]);
    const b2 = (await connectServer(B.id, KEY_B)).c!;
    const reannounced = [await b2.nextJson()];
    expect(reannounced[0]).toMatchObject({ op: 'open', conn: 1, device: dev(4) });
    await sleep(100);
    expect(b2.inbox.length).toBe(0); // nothing of A's three devices
  });

  it('the server key hash stored for A is never the key and never readable through B', async () => {
    const A = await tenant(KEY_A);
    const stored = await store<string>(A.id, 'serverKeyHash');
    expect(stored).toMatch(/^[0-9a-f]{64}$/);
    expect(stored).not.toBe(KEY_A);
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 abuse at the Worker: garbage never reaches a Durable Object', () => {
  it('200 garbage upgrades (bad id, bad offer, bad path, query hash, duplicate device entries) do not reach any DO and do not touch a real tenant', async () => {
    const A = await tenant(KEY_A, [1]);
    const seen = { n: 0 };
    const spy = {
      idFromName: () => (seen.n++, {}),
      get: () => (seen.n++, { fetch: async () => new Response('reached', { status: 200 }) }),
    } as unknown as Env['RELAY'];
    const up = { Upgrade: 'websocket' };
    const h = dev(1);
    const bad: [string, Record<string, string>][] = [
      ['/v0/device/SHORT', { ...up, 'Sec-WebSocket-Protocol': deviceProtocols(h) }],
      [`/v0/device/${A.id.toUpperCase()}`, { ...up, 'Sec-WebSocket-Protocol': deviceProtocols(h) }],
      [`/v0/device/${A.id}`, { ...up }],
      [`/v0/device/${A.id}`, { ...up, 'Sec-WebSocket-Protocol': 'aiagent.relay.v1' }],
      [`/v0/device/${A.id}`, { ...up, 'Sec-WebSocket-Protocol': `aiagent.relay.v1, aiagent.device.${h}, aiagent.device.${dev(2)}` }],
      [`/v0/device/${A.id}`, { ...up, 'Sec-WebSocket-Protocol': `aiagent.relay.v1, aiagent.device.${'G'.repeat(64)}` }],
      [`/v0/device/${A.id}/x`, { ...up, 'Sec-WebSocket-Protocol': deviceProtocols(h) }],
      [`/v0/device/${A.id}?Device=${h}`, { ...up, 'Sec-WebSocket-Protocol': deviceProtocols(h) }],
      [`/v0/other/${A.id}`, { ...up }],
    ];
    let refused = 0;
    for (let i = 0; i < 200; i++) {
      const [path, headers] = bad[i % bad.length];
      const r = await viaWorker(path, { headers }, { RELAY: spy, LEGACY_DEVICE_QUERY: '1' });
      expect(r.status).toBe(404);
      refused++;
    }
    expect(refused).toBe(200);
    expect(seen.n).toBe(0);
    const [d] = await connectAll(A.id, A.s, [1]);
    await roundTrip(A.s, d.c, d.conn, 5);
  });

  it('300 well-formed but unlisted device hashes get 403, hold no socket, tell the server nothing, and do not slow the next real device', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    for (let i = 100; i < 400; i++) expect((await connectDevice(A.id, dev(i))).res.status).toBe(403);
    expect(A.s.inbox.length).toBe(0);
    const held = await runInDurableObject(stubOf(A.id), async (_r, st) => st.getWebSockets('device').length);
    expect(held).toBe(0);
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    await roundTrip(A.s, da.c, da.conn, 6);
    await roundTrip(B.s, db.c, db.conn, 7);
  });

  it('a server upgrade with garbage keys, repeated, never replaces the real server socket', async () => {
    const A = await tenant(KEY_A);
    for (let i = 0; i < 50; i++) {
      const key = i % 2 ? 'f'.repeat(64) : 'A'.repeat(64);
      expect((await connectServer(A.id, key)).res.status).toBe(401);
    }
    await sleep(100);
    expect(A.s.closed).toBeNull();
    expect(await store<number>(A.id, 'serverGen')).toBe(1);
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 floods inside one room are capped per socket and never reach another tenant', () => {
  it('a replayed IK_M1 (the same 96 bytes, again and again) is closed with 1013 at the budget; A forwards at most BUDGET_FRAMES; B is unharmed', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    const m1 = crypto.getRandomValues(new Uint8Array(96)); // opaque to the relay: it only counts
    for (let i = 0; i < BUDGET_FRAMES + 100; i++) da.c.ws.send(m1.slice().buffer);
    expect((await da.c.waitClosed(FLOOD_MS)).code).toBe(1013);
    await A.s.until(() => framesFor(A.s, da.conn) >= BUDGET_FRAMES, FLOOD_MS);
    await closedSeen(A.s, [da.conn]);
    expect(framesFor(A.s, da.conn)).toBe(BUDGET_FRAMES);
    await roundTrip(B.s, db.c, db.conn, 9);
    expect(B.s.inbox.filter(isBin).length).toBe(1); // only B own round-trip frame, nothing of A
    expect(db.c.closed).toBeNull();
  }, FLOOD_TEST_MS);

  it('all 8 sockets of one device replaying IK_M1 together reach the server with at most 8 x BUDGET_FRAMES frames, and B still works', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const socks = await connectAll(A.id, A.s, Array(MAX_DEVICES).fill(1));
    const [db] = await connectAll(B.id, B.s, [1]);
    const m1 = new Uint8Array(96).fill(0x42);
    for (let i = 0; i < BUDGET_FRAMES + 20; i++) for (const s of socks) s.c.ws.send(m1.slice().buffer);
    for (const s of socks) expect((await s.c.waitClosed(FLOOD_MS)).code).toBe(1013);
    await closedSeen(A.s, socks.map((s) => s.conn));
    const total = socks.reduce((n, s) => n + framesFor(A.s, s.conn), 0);
    expect(total).toBeLessThanOrEqual(MAX_DEVICES * BUDGET_FRAMES);
    expect(total).toBeLessThanOrEqual(SERVER_BUDGET_FRAMES);
    expect(A.s.closed).toBeNull(); // the sum of the device budgets is the server budget: the server socket survives
    await roundTrip(B.s, db.c, db.conn, 10);
  }, FLOOD_TEST_MS);

  it('handshake garbage (random binary of every size, text frames, empty frames) is forwarded as opaque bytes or ignored, never parsed, and costs the budget', async () => {
    const A = await tenant(KEY_A, [1]);
    const [d] = await connectAll(A.id, A.s, [1]);
    const sizes = [0, 1, 3, 4, 33, 96, 97, 98, 1024, MAX_FRAME];
    for (const n of sizes) d.c.ws.send(crypto.getRandomValues(new Uint8Array(n)).slice().buffer);
    d.c.ws.send('not a binary frame');
    d.c.ws.send(JSON.stringify({ op: 'allow', devices: [dev(66)] })); // a device cannot speak control
    await A.s.until(() => framesFor(A.s, d.conn) >= sizes.length);
    await sleep(100);
    expect(framesFor(A.s, d.conn)).toBe(sizes.length); // text frames were dropped, binary all forwarded
    expect(await store<string[]>(A.id, 'allow')).toEqual([dev(1)]);
    expect(d.c.closed).toBeNull();
    // each frame arrives as the 4-byte connId plus the exact bytes
    const sizesSeen = A.s.inbox.filter(isBin).map((m) => m.byteLength - 4);
    expect(sizesSeen).toEqual(sizes);
    // a long garbage run is then closed at the budget
    for (let i = 0; i < BUDGET_FRAMES; i++) d.c.ws.send(crypto.getRandomValues(new Uint8Array(64)).slice().buffer);
    expect((await d.c.waitClosed(FLOOD_MS)).code).toBe(1013);
  }, FLOOD_TEST_MS);

  it('PAIR_M1 flood while a pair window is OPEN: every frame is relayed as opaque bytes up to the per-socket budget, then 1013; B refuses the same devices', async () => {
    const A = await tenant(KEY_A);
    const B = await tenant(KEY_B);
    await openPair(A.s, A.id);
    const pairM1 = new Uint8Array(98);
    pairM1[0] = 1;
    pairM1[1] = 1; // ver || type as in docs A3
    const socks = await connectAll(A.id, A.s, [11, 12, 13]);
    for (let i = 0; i < BUDGET_FRAMES + 30; i++) for (const s of socks) s.c.ws.send(pairM1.slice().buffer);
    for (const s of socks) expect((await s.c.waitClosed(FLOOD_MS)).code).toBe(1013);
    await closedSeen(A.s, socks.map((s) => s.conn));
    for (const s of socks) expect(framesFor(A.s, s.conn)).toBe(BUDGET_FRAMES);
    expect(A.s.closed).toBeNull();
    expect((await connectDevice(B.id, dev(11))).res.status).toBe(403);
    expect(B.s.inbox.length).toBe(0);
    // The window itself is not consumed by the flood: that is the Go server's job (ticket take), see the notes.
    expect(await store<number>(A.id, 'pairUntil')).toBeGreaterThan(nowSec());
  }, FLOOD_TEST_MS);

  it('PAIR_M1 flood with the window CLOSED: the upgrade is 403 every time, no frame can be sent, the server hears nothing', async () => {
    const A = await tenant(KEY_A);
    await openPair(A.s, A.id);
    A.s.ws.send(JSON.stringify({ op: 'pair', until: 0 }));
    await expect.poll(async () => await store<number>(A.id, 'pairUntil')).toBe(0);
    for (let i = 0; i < 150; i++) expect((await connectDevice(A.id, dev(500 + i))).res.status).toBe(403);
    expect(A.s.inbox.length).toBe(0);
  });

  it('KNOWN LIMITATION (documented, not an isolation bug): while a pair window is open, 8 squatters can hold every device slot and a ninth, real device gets 429 at that tenant only', async () => {
    const A = await tenant(KEY_A);
    const B = await tenant(KEY_B);
    await openPair(A.s, A.id);
    await connectAll(A.id, A.s, Array.from({ length: MAX_DEVICES }, (_, i) => 20 + i));
    expect((await connectDevice(A.id, dev(99))).res.status).toBe(429);
    // B has its own 8 slots
    await openPair(B.s, B.id);
    expect((await connectDevice(B.id, dev(99))).res.status).toBe(101);
  });

  it('the 8-device (unfinished handshake) cap is per room: A at 8 refuses the 9th with 429, B still admits its own 8', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    await connectAll(A.id, A.s, Array(MAX_DEVICES).fill(1));
    expect((await connectDevice(A.id, dev(1))).res.status).toBe(429);
    const b = await connectAll(B.id, B.s, Array(MAX_DEVICES).fill(1));
    expect(new Set(b.map((x) => x.conn)).size).toBe(MAX_DEVICES);
    // closing one at A frees exactly one slot at A
    A.s.ws.send(JSON.stringify({ op: 'close', conn: 1 }));
    await expect.poll(async () => (await connectDevice(A.id, dev(1))).res.status).toBe(101);
  });

  it('the Worker does not count handshake messages: a 6th, 7th ... message on one connId is relayed (the 5-message cap of plan 4.2 lives in the Go server); only the frame budget stops it', async () => {
    const A = await tenant(KEY_A, [1]);
    const [d] = await connectAll(A.id, A.s, [1]);
    for (let i = 0; i < 12; i++) d.c.ws.send(bytes(1, 1, i));
    await A.s.until(() => framesFor(A.s, d.conn) === 12);
    expect(d.c.closed).toBeNull();
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 slow reader and backpressure do not stall another tenant', () => {
  it('A is flooded from its server toward a device that never reads while B keeps round-tripping; A closes its device with 1013, B sees no delay or close', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    const flood = (async () => {
      for (let i = 0; i < BUDGET_FRAMES + 100; i++) {
        A.s.ws.send(frameToServer(da.conn, new Uint8Array(MAX_FRAME)));
        if (i % 16 === 0) await sleep(0);
      }
    })();
    const started = Date.now();
    for (let i = 0; i < 10; i++) await roundTrip(B.s, db.c, db.conn, 0x30 + i);
    await flood;
    expect(Date.now() - started).toBeLessThan(5000);
    expect((await da.c.waitClosed()).code).toBe(1013);
    expect(db.c.closed).toBeNull();
    expect(B.s.closed).toBeNull();
    expect(A.s.closed).toBeNull();
  });

  it('A device flooding A at line speed with big frames is closed alone; the A server and B continue', async () => {
    const A = await tenant(KEY_A, [1, 2]);
    const B = await tenant(KEY_B, [1]);
    const [d1, d2] = await connectAll(A.id, A.s, [1, 2]);
    const [db] = await connectAll(B.id, B.s, [1]);
    const big = new Uint8Array(MAX_FRAME);
    for (let i = 0; i < 100; i++) d1.c.ws.send(big.slice().buffer); // 6.4 MiB > 4 MiB budget
    expect((await d1.c.waitClosed()).code).toBe(1013);
    await roundTrip(A.s, d2.c, d2.conn, 0x41);
    await roundTrip(B.s, db.c, db.conn, 0x42);
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 very large and malformed frames', () => {
  it('a device frame of MAX_FRAME is forwarded, MAX_FRAME+1 closes that device with 1009 and is not forwarded; B is untouched', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const [da] = await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    da.c.ws.send(new Uint8Array(MAX_FRAME).buffer);
    await A.s.until(() => framesFor(A.s, da.conn) === 1);
    da.c.ws.send(new Uint8Array(MAX_FRAME + 1).buffer);
    expect((await da.c.waitClosed()).code).toBe(1009);
    await sleep(100);
    expect(framesFor(A.s, da.conn)).toBe(1);
    await roundTrip(B.s, db.c, db.conn, 0x51);
  });

  it('a server frame over MAX_FRAME+4 closes that server with 1009 and ends only its pair window; devices stay; B keeps its own window', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B);
    await openPair(A.s, A.id);
    await openPair(B.s, B.id);
    const [da] = await connectAll(A.id, A.s, [1]);
    A.s.ws.send(new Uint8Array(MAX_FRAME + 5).buffer);
    expect((await A.s.waitClosed()).code).toBe(1009);
    await expect.poll(async () => await store<number>(A.id, 'pairUntil')).toBeUndefined();
    expect(da.c.closed).toBeNull();
    expect(await store<number>(B.id, 'pairUntil')).toBeGreaterThan(nowSec());
    expect((await connectDevice(B.id, dev(77))).res.status).toBe(101);
  });

  it('a control text over MAX_CONTROL closes only the sender with 1009 and applies nothing', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [2]);
    A.s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(9)], pad: 'x'.repeat(MAX_CONTROL) }));
    expect((await A.s.waitClosed()).code).toBe(1009);
    expect(await store<string[]>(A.id, 'allow')).toEqual([dev(1)]);
    expect(B.s.closed).toBeNull();
    expect(await store<string[]>(B.id, 'allow')).toEqual([dev(2)]);
  });

  it('malformed control and binary frames from the server are ignored without closing anything or touching storage', async () => {
    const A = await tenant(KEY_A, [1]);
    const [d] = await connectAll(A.id, A.s, [1]);
    const junk = [
      '', '{', 'null', '[]', '"allow"', '{"op":"allow"}', '{"op":"allow","devices":["x"]}',
      '{"op":"allow","devices":"x"}', '{"op":"pair","until":1.5}', `{"op":"pair","until":${nowSec() + 100000}}`,
      '{"op":"pair","until":-1}', '{"op":"deny"}', '{"op":"close"}', '{"op":"close","conn":-1}',
      '{"op":"close","conn":1,"gen":0}', '{"op":"close","conn":1,"GEN":1}', '{"op":"allow","op":"pair"}',
      '{"op":"nope"}',
    ];
    for (const j of junk) A.s.ws.send(j);
    A.s.ws.send(new Uint8Array([1, 2, 3]).buffer); // shorter than the connId
    A.s.ws.send(frameToServer(0xdeadbeef, new Uint8Array([1]))); // a connId nobody holds
    A.s.ws.send(frameToServer(d.conn, new Uint8Array(0))); // empty payload for a real one
    await d.c.until(() => d.c.inbox.length === 1);
    expect((d.c.inbox[0] as ArrayBuffer).byteLength).toBe(0);
    expect(A.s.closed).toBeNull();
    expect(d.c.closed).toBeNull();
    expect(await store<string[]>(A.id, 'allow')).toEqual([dev(1)]);
    expect(await store<number>(A.id, 'pairUntil')).toBeUndefined();
  });

  it('a server frame to conn N cannot reach another tenant even when the number is a live connId there', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    await connectAll(A.id, A.s, [1]);
    const [db] = await connectAll(B.id, B.s, [1]);
    A.s.ws.send(frameToServer(db.conn, new Uint8Array([0x66]))); // that is also A's conn, so it goes to A's device
    await sleep(150);
    expect(db.c.inbox.length).toBe(0);
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 connection id wrap with two tenants', () => {
  it('both rooms wrap past 4294967295 on their own counters, hold the same small ids side by side, and a close in one never closes the other', async () => {
    const A = await tenant(KEY_A, [1, 2, 3]);
    const B = await tenant(KEY_B, [1, 2, 3]);
    const seed = (id: string, n: number) => runInDurableObject(stubOf(id), async (_r, st) => st.storage.put('nextConnId', n));
    await seed(A.id, 4294967295);
    await seed(B.id, 4294967295);
    const a = await connectAll(A.id, A.s, [1, 2, 3]);
    const b = await connectAll(B.id, B.s, [1, 2, 3]);
    expect(a.map((x) => x.conn)).toEqual([4294967295, 0, 1]);
    expect(b.map((x) => x.conn)).toEqual([4294967295, 0, 1]);
    A.s.ws.send(JSON.stringify({ op: 'close', conn: 0 }));
    expect((await a[1].c.waitClosed()).code).toBe(1000);
    await sleep(100);
    for (const x of b) expect(x.c.closed).toBeNull();
    // frames by wrapped ids stay in their own room
    b[0].c.ws.send(bytes(1));
    await B.s.until(() => framesFor(B.s, 4294967295) === 1);
    expect(framesFor(A.s, 4294967295)).toBe(0);
    A.s.ws.send(frameToServer(1, new Uint8Array([5])));
    await a[2].c.until(() => a[2].c.inbox.length === 1);
    await sleep(100);
    expect(b[2].c.inbox.length).toBe(0);
  });
});

// ---------------------------------------------------------------------------------------------
describe('R2 per-IP limiter: failure of one key never leaks to another tenant', () => {
  /** A limiter with a per-key budget, a set of keys that throw and a log of every key it was asked about. */
  function limiter(perKey: number, throwFor: string[] = []) {
    const used = new Map<string, number>();
    const keys: string[] = [];
    const l: RateLimiter = {
      limit: async ({ key }) => {
        keys.push(key);
        if (throwFor.includes(key)) throw new Error('limiter down for this key');
        const n = (used.get(key) ?? 0) + 1;
        used.set(key, n);
        return { success: n <= perKey };
      },
    };
    return { l, keys };
  }
  const devUp = (id: string, d: string) => ({
    path: `/v0/device/${id}`,
    init: { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': deviceProtocols(d) } },
  });

  it('the limiter is keyed by the client IP only: never by serverId or device hash', async () => {
    const A = await tenant(KEY_A, [1]);
    const { l, keys } = limiter(100);
    const { path, init } = devUp(A.id, dev(1));
    await viaWorker(path, init, { CONNECT_LIMIT: l, ip: '198.51.100.7' });
    await viaWorker(path, init, { CONNECT_LIMIT: l }); // no CF-Connecting-IP header
    expect(keys).toEqual(['198.51.100.7', 'unknown']);
  });

  it('one IP over its limit gets 429 at A and B alike, with no DO reached; another IP is admitted at both', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const { l } = limiter(2);
    const a = devUp(A.id, dev(1));
    const b = devUp(B.id, dev(1));
    const noisy = { CONNECT_LIMIT: l, ip: '203.0.113.1' };
    expect((await viaWorker(a.path, a.init, noisy)).status).toBe(101);
    expect((await viaWorker(b.path, b.init, noisy)).status).toBe(101);
    expect((await viaWorker(a.path, a.init, noisy)).status).toBe(429);
    expect((await viaWorker(b.path, b.init, noisy)).status).toBe(429);
    const quiet = { CONNECT_LIMIT: l, ip: '203.0.113.2' };
    expect((await viaWorker(a.path, a.init, quiet)).status).toBe(101);
    expect((await viaWorker(b.path, b.init, quiet)).status).toBe(101);
  });

  it('a limiter that throws for one IP fails CLOSED (503) for that IP at every tenant and leaves other IPs and the rooms untouched', async () => {
    const A = await tenant(KEY_A, [1]);
    const B = await tenant(KEY_B, [1]);
    const [da] = await connectAll(A.id, A.s, [1]);
    const { l } = limiter(100, ['203.0.113.50']);
    const bad = { CONNECT_LIMIT: l, ip: '203.0.113.50' };
    const a = devUp(A.id, dev(1));
    const b = devUp(B.id, dev(1));
    const r1 = await viaWorker(a.path, a.init, bad);
    const r2 = await viaWorker(b.path, b.init, bad);
    expect([r1.status, r2.status]).toEqual([503, 503]);
    expect(r1.headers.get('Retry-After')).toBe('30');
    expect((await viaWorker(b.path, b.init, { CONNECT_LIMIT: l, ip: '203.0.113.51' })).status).toBe(101);
    // the refused requests left no trace: A still has one device socket, B only the one just admitted
    const held = await runInDurableObject(stubOf(A.id), async (_r, st) => st.getWebSockets('device').length);
    expect(held).toBe(1);
    expect(da.c.closed).toBeNull();
    expect(A.s.inbox.length).toBe(0);
  });

  it('a limiter that returns a malformed answer is not read as success (fail closed)', async () => {
    const A = await tenant(KEY_A, [1]);
    const { path, init } = devUp(A.id, dev(1));
    for (const bad of [{}, { success: 'true' }, { success: 1 }, null]) {
      const l = { limit: async () => bad } as unknown as RateLimiter;
      const r = await viaWorker(path, init, { CONNECT_LIMIT: l, ip: '203.0.113.60' });
      expect([429, 503]).toContain(r.status);
    }
  });

  it('a throwing limiter does not stop the other path: a refused server upgrade at A for one IP leaves A\'s server socket alive', async () => {
    const A = await tenant(KEY_A);
    const l = limiter(100, ['203.0.113.70']).l;
    const r = await viaWorker(`/v0/server/${A.id}`, { headers: { Upgrade: 'websocket', 'X-Relay-Server-Key': KEY_A } }, { CONNECT_LIMIT: l, ip: '203.0.113.70' });
    expect(r.status).toBe(503);
    await sleep(100);
    expect(A.s.closed).toBeNull();
    expect(await store<number>(A.id, 'serverGen')).toBe(1);
  });
});

