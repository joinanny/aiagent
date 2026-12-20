// Slice W3 review round 1 (AI-assisted review, not an independent cryptographic audit): each test asserts what the
// code should do; they were red against c9c0bc5 and are kept as regression tests. IDs follow the verification notes.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createEventStream } from '../src/eventstream.mjs';
import { createMuxClient } from '../src/muxclient.mjs';
import { RelayError, mux, Kind, FLAG_END_STREAM } from '../src/relay.mjs';

const enc = new TextEncoder();
const D = { baseMs: 1000, maxMs: 30000, busyFloorMs: 5000, stableMs: 10000, idleMs: 75000, headMs: 30000, maxRefused: 3, maxFails: 12 };
function rig() {
  let t = 0, seq = 0; const timers = new Map(); const opens = []; const states = [];
  const clock = { set: (fn, ms) => { const id = ++seq; timers.set(id, { at: t + ms, fn, id }); return id; }, clear: (id) => timers.delete(id) };
  const advance = (ms) => { const end = t + ms; for (;;) { const d = [...timers.values()].filter((x) => x.at <= end).sort((a, b) => a.at - b.at)[0]; if (!d) break; timers.delete(d.id); t = Math.max(t, d.at); d.fn(); } t = end; };
  const es = createEventStream({
    open: async (h) => { const ctl = { h, cancelled: 0, credited: 0, cancel() { this.cancelled++; }, credit(n) { this.credited += n; } }; opens.push(ctl); return ctl; },
    onState: (s) => states.push(s.state + (s.class ? ':' + s.class : '')), timers: clock, now: () => t, random: () => 0.5, delays: D,
  });
  const flush = async () => { for (let i = 0; i < 5; i++) await Promise.resolve(); };
  return { es, opens, states, advance, flush };
}

test('R1 a session close with WebSocket code 1008 "revoked" (what the Worker sends on deny) ends the stream as revoked', async () => {
  const r = rig(); r.es.start(); await r.flush(); r.opens[0].h.onHead(200, {});
  r.opens[0].h.onError(Object.assign(new RelayError('closed', 'x'), { wsCode: 1008, session: true }));
  assert.equal(r.es.state, 'revoked', 'state after close 1008: ' + r.es.state);
});

test('R2 bytes of events parsed but not yet delivered are credited at the connection when the stream ends', async () => {
  const r = rig(); r.es.start(); await r.flush(); r.opens[0].h.onHead(200, {});
  const chunk = enc.encode('event: a\ndata: 1\n\n'.repeat(40)); // 40 events in one chunk: queue >= lowWater, no credit yet
  r.opens[0].h.onData(chunk);
  r.opens[0].h.onEnd(); // the server ends right away, before the drain timer
  assert.equal(r.opens[0].credited, chunk.length, `credited ${r.opens[0].credited} of ${chunk.length} bytes`);
});

test('R3 after revoked, start() dials again (documented as "stops forever")', async () => {
  const r = rig(); r.es.start(); await r.flush(); r.opens[0].h.onHead(200, {});
  r.opens[0].h.onError(Object.assign(new RelayError('revoked', 'x'), { session: true }));
  assert.equal(r.es.state, 'revoked');
  r.es.start(); await r.flush();
  assert.equal(r.opens.length, 1, 'a revoked controller dialled again after start()');
});

function muxRig() {
  const sent = []; const inbox = []; let wake = null;
  const session = { sealData: (b) => b, openData: (b) => b, close() {} };
  const channel = { send: (b) => sent.push(mux.decode(b)), close() {}, recv: () => (inbox.length ? Promise.resolve(inbox.shift()) : new Promise((res) => { wake = res; })) };
  const push = (f) => { const b = mux.encode(f); if (wake) { const w = wake; wake = null; w(b); } else inbox.push(b); };
  return { mc: createMuxClient(session, channel), sent, push };
}
test('R4 a GET answered by DATA carrying bytes and END returns that window at the connection (server could send it)', async () => {
  const m = muxRig();
  const p = m.mc.get('/me', {});
  await new Promise((r) => setTimeout(r, 5));
  m.push({ kind: Kind.HEADERS, streamId: 1, body: enc.encode('{"status":200}') });
  m.push({ kind: Kind.DATA, streamId: 1, flags: FLAG_END_STREAM, body: enc.encode('x'.repeat(100)) });
  await p;
  const wu = m.sent.filter((f) => f.kind === Kind.WINDOW_UPDATE && f.streamId === 0).reduce((a, f) => a + new DataView(f.body.buffer, f.body.byteOffset, 4).getUint32(0), 0);
  assert.equal(wu, 100, 'connection credit returned: ' + wu);
});

test('R5 openStream: a malformed/odd server frame for the stream (ERROR code not 4 bytes is rejected by decode); DATA after CANCEL is credited at the connection', async () => {
  const m = muxRig();
  let got = 0;
  const ctl = m.mc.openStream('/events', {}, { onHead() {}, onData(b) { got += b.length; }, onEnd() {}, onError() {} });
  await new Promise((r) => setTimeout(r, 5));
  ctl.cancel();
  m.push({ kind: Kind.DATA, streamId: 1, body: enc.encode('y'.repeat(50)) });
  await new Promise((r) => setTimeout(r, 10));
  const wu = m.sent.filter((f) => f.kind === Kind.WINDOW_UPDATE && f.streamId === 0).reduce((a, f) => a + new DataView(f.body.buffer, f.body.byteOffset, 4).getUint32(0), 0);
  assert.equal(got, 0); assert.equal(wu, 50);
});

// ---- agy findings ----
import { createRelayClient } from '../src/client.mjs';
import { createStore, memoryBackend } from '../src/store.mjs';
import { createFakeRelay } from './fakerelay.mjs';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const FAST = { baseMs: 20, maxMs: 80, busyFloorMs: 120, stableMs: 10000, idleMs: 5000, headMs: 3000, maxRefused: 3, maxFails: 50 };

test('A-H2 one chunk with more than 1024 events overflows once; the next streams must recover (queue must not stay full)', async () => {
  const r = rig(); r.es.start(); await r.flush(); r.opens[0].h.onHead(200, {});
  const seen = [];
  r.opens[0].h.onData(enc.encode('data: 1\n\n'.repeat(1100))); // 1100 events in ONE chunk (a 9.9 KB frame): overflow
  assert.ok(/reconnecting:overflow/.test(r.states.at(-1)), r.states.at(-1));
  for (let i = 0; i < 6; i++) {
    r.advance(31000); await r.flush();
    const c = r.opens.at(-1); c.h.onHead(200, {});
    c.h.onData(enc.encode('event: hello\ndata: {}\n\n'));
    r.advance(0);
    if (r.es.state === 'streaming') { seen.push('ok@' + i); break; }
  }
  assert.ok(seen.length, 'never recovered, last state ' + r.states.at(-1) + ', opens ' + r.opens.length);
});

test('A-H2b events queued when the stream is revoked are not delivered afterwards', async () => {
  const delivered = []; let t = 0; let seq = 0; const timers = new Map(); let handlers;
  const es = createEventStream({
    open: async (h) => { handlers = h; return { cancel() {}, credit() {} }; }, onEvent: (e) => delivered.push(e.name), onState() {},
    timers: { set: (fn, ms) => { const id = ++seq; timers.set(id, { fn, at: t + ms }); return id; }, clear: (id) => timers.delete(id) }, now: () => t, random: () => 0.5, delays: D,
  });
  es.start(); await Promise.resolve(); await Promise.resolve(); await Promise.resolve();
  handlers.onHead(200, {});
  handlers.onData(enc.encode('event: a\ndata: 1\n\n')); // queued, drain timer armed
  handlers.onError(Object.assign(new RelayError('revoked', 'x'), { session: true }));
  assert.equal(es.state, 'revoked');
  for (const x of [...timers.values()]) { timers.delete(x.fn); x.fn(); } // let every armed timer fire
  assert.deepEqual(delivered, [], 'delivered after revoked: ' + delivered);
});

test('A-M2.2 a GET answered 403 marks the client revoked and the live stream must not flip it back to lost/connected', async () => {
  const fake = createFakeRelay({ answer403: true });
  const c = createRelayClient({ store: createStore(memoryBackend()), WebSocketImpl: fake.FakeWS, sasWaitMs: 2000, pairTries: 1, eventDelays: FAST });
  let sas; const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(20); await fake.ownerTypes(sas); await p.catch(() => {});
  const es = c.events({ onEvent() {} }); es.start();
  for (let i = 0; i < 200 && es.state !== 'streaming'; i++) await sleep(5);
  assert.equal(es.state, 'streaming');
  await assert.rejects(c.get('/me'), (e) => e.class === 'revoked');
  assert.equal(c.state, 'revoked');
  await sleep(400);
  const out = { client: c.state, events: es.state };
  c.close();
  assert.deepEqual(out, { client: 'revoked', events: 'revoked' }, JSON.stringify(out));
});

test('A-M3 forget() while connect() is reading the store: nothing dials and the state stays not_paired', async () => {
  const fake = createFakeRelay();
  const base = createStore(memoryBackend());
  let slow = false;
  const store = { ...base, load: async () => { const r = await base.load(); if (slow) await sleep(60); return r; }, wipe: base.wipe, save: base.save };
  const states = [];
  const c = createRelayClient({ store, WebSocketImpl: fake.FakeWS, onState: (s) => states.push(s.state), sasWaitMs: 2000, pairTries: 1, eventDelays: FAST });
  let sas; const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(20); await fake.ownerTypes(sas); await p;
  c.close(); // keep the pairing, drop the connection
  slow = true;
  const dials0 = fake.state.dials;
  const cp = c.connect().catch(() => {});
  await sleep(10);
  await c.forget();
  await cp; await sleep(100);
  const out = { state: c.state, newDials: fake.state.dials - dials0 };
  c.close();
  assert.deepEqual(out, { state: 'not_paired', newDials: 0 }, JSON.stringify(out));
});

test('A-M4 DATA before HEADERS on the event stream reaches onData (no state check)', async () => {
  const m = muxRig(); let data = 0, head = 0;
  m.mc.openStream('/events', {}, { onHead() { head++; }, onData(b) { data += b.length; }, onEnd() {}, onError() {} });
  await sleep(5);
  m.push({ kind: Kind.DATA, streamId: 1, body: enc.encode('data: x\n\n') });
  await sleep(10);
  assert.equal(data, 0, `onData got ${data} bytes before any HEADERS (heads ${head})`);
});

test('A-L2b 1013 floor leaves no jitter on the first attempts', async () => {
  const waits = new Set();
  for (const rnd of [0, 0.5, 0.999]) {
    const r = rig();
    const es = createEventStream({ open: async (h) => ({ h, cancel() {}, credit() {} }), onState: (s) => { if (s.state === 'reconnecting') waits.add(s.retryInMs); }, timers: { set: () => 1, clear() {} }, now: () => 0, random: () => rnd, delays: D });
    es.start(); await r.flush(); await Promise.resolve(); await Promise.resolve();
    // fault path: call through open rejection
    const es2 = createEventStream({ open: async () => { throw Object.assign(new RelayError('closed', 'x'), { wsCode: 1013, session: true }); }, onState: (s) => { if (s.state === 'reconnecting') waits.add(s.retryInMs); }, timers: { set: () => 1, clear() {} }, now: () => 0, random: () => rnd, delays: D });
    es2.start(); await r.flush();
  }
  assert.ok(waits.size > 1, 'waits for 1013 with random 0, .5, .999: ' + [...waits]);
});

test('A-M2.3 pair({replace:true}) while the stream runs: the SAS screen must stay up', async () => {
  const fake = createFakeRelay();
  const c = createRelayClient({ store: createStore(memoryBackend()), WebSocketImpl: fake.FakeWS, sasWaitMs: 3000, pairTries: 1, eventDelays: FAST });
  let sas; const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(20); await fake.ownerTypes(sas); await p;
  const es = c.events({ onEvent() {} }); es.start();
  for (let i = 0; i < 200 && es.state !== 'streaming'; i++) await sleep(5);
  fake.state.pairWindow = true;
  let sas2; const p2 = c.pair(fake.link(), { replace: true, onSas: (s) => (sas2 = s) }).catch((e) => e);
  for (let i = 0; i < 200 && !sas2; i++) await sleep(5);
  assert.ok(sas2, 'second pairing reached the SAS screen');
  assert.equal(c.state, 'sas');
  await sleep(400);
  const st = c.state; es.stop(); c.close(); await Promise.race([p2, sleep(50)]);
  assert.equal(st, 'sas', 'state 400 ms later: ' + st);
});
