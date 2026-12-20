// Slice W3: GET /events through the shipped client (Noise + mux + SSE + state machine) against the fake relay.
// The real Worker and the real Go server are in the browser test (go test -tags browser).
import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { createRelayClient } from '../src/client.mjs';
import { createStore, memoryBackend } from '../src/store.mjs';
import { createFakeRelay } from './fakerelay.mjs';

const open = [];
after(() => open.forEach((c) => c.close()));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (what, fn, ms = 3000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(5)) if (fn()) return;
  assert.fail('timed out waiting for ' + what);
};
const FAST = { baseMs: 20, maxMs: 80, busyFloorMs: 120, stableMs: 10000, idleMs: 5000, headMs: 3000, maxRefused: 3, maxFails: 50 };

async function paired(fakeOpts = {}, clientOpts = {}) {
  const fake = createFakeRelay(fakeOpts);
  const states = [];
  const evStates = [];
  const c = createRelayClient({ store: createStore(memoryBackend()), WebSocketImpl: fake.FakeWS, onState: (s) => states.push(s.state), onEventsState: (s) => evStates.push(s.state + (s.class ? ':' + s.class : '')), sasWaitMs: 2000, pairTries: 1, eventDelays: FAST, ...clientOpts });
  open.push(c);
  let sas;
  const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(20);
  await fake.ownerTypes(sas);
  await p;
  return { fake, c, states, evStates };
}

test('an event arrives through Noise, the mux and the SSE parser; the token is inside the frame; chunks may split anywhere', async () => {
  const { fake, c } = await paired();
  const got = [];
  const es = c.events({ onEvent: (e) => got.push(e) });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  assert.deepEqual(fake.state.routesAsked, ['/events']);
  assert.equal(fake.state.tokenSeen.at(-1), fake.token);
  fake.events.push('hello', '{"rev":1,"version":"x"}');
  fake.events.raw(': ping\n\n');
  fake.events.raw('event: sess');
  fake.events.raw('ion\r\ndata: {"id":"s1",');
  fake.events.raw('"rev":2}\r\n\r\n');
  await until('events', () => got.length === 2);
  assert.deepEqual(got.map((e) => [e.name, JSON.parse(e.data).rev]), [['hello', 1], ['session', 2]]);
  assert.ok(!Buffer.concat(fake.state.sent).includes(Buffer.from(fake.token)), 'no clear token on the wire');
  assert.ok(!JSON.stringify(c.eventsDetail).includes(fake.token));
  assert.equal(c.state, 'connected');
  // window credit goes back as events are consumed
  await until('credit', () => fake.state.credits > 0);
});

test('one-shot GETs and the stream share one session; the allowlist stays strict', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  const dials = fake.state.dials;
  assert.equal((await c.get('/me')).status, 200);
  assert.equal(fake.state.dials, dials, 'the GET used the same connection');
  for (const bad of ['/events', '/events?x=1', '/', '/api/events', '/EVENTS', '/me/', '/snapshot?', '//events', '/mutate']) {
    await assert.rejects(c.get(bad), (e) => e.class === 'route', bad);
  }
  assert.deepEqual(fake.state.routesAsked.filter((p) => p !== '/events' && p !== '/me'), []);
  assert.equal(es.start.length, 0, 'start takes no path');
});

test('at most one event stream: events() returns the same controller and a second start opens nothing', async () => {
  const { fake, c } = await paired();
  const a = c.events({ onEvent() {} });
  const b = c.events({ onEvent() {} });
  assert.equal(a, b);
  a.start();
  b.start();
  a.start();
  await until('streaming', () => a.state === 'streaming');
  assert.equal(fake.state.eventOpens, 1);
});

test('stop sends CANCEL, the stream is gone, nothing reconnects', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  assert.equal(fake.events.count, 1);
  es.stop();
  await until('cancel', () => fake.state.cancels === 1);
  assert.equal(fake.events.count, 0);
  assert.equal(es.state, 'off');
  await sleep(300);
  assert.equal(fake.state.eventOpens, 1);
  es.start(); // an explicit start opens a fresh stream on the same connection
  await until('streaming again', () => es.state === 'streaming');
  assert.equal(fake.state.eventOpens, 2);
});

test('close() (sign-out, switch off) cancels the stream, closes the connection and never reconnects', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  const dials = fake.state.dials;
  c.close();
  await sleep(400);
  assert.equal(es.state, 'off');
  assert.equal(fake.state.dials, dials);
  assert.equal(fake.state.eventOpens, 1);
});

test('the server ends the stream (30 min max age): reconnect on the same connection; a dropped socket: new IK', async () => {
  const { fake, c } = await paired();
  const got = [];
  const es = c.events({ onEvent: (e) => got.push(e.name) });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  fake.events.end();
  await until('reopened', () => fake.state.eventOpens === 2 && es.state === 'streaming');
  const dials = fake.state.dials;
  fake.dropAll(1006);
  await until('fresh IK', () => fake.state.eventOpens === 3 && es.state === 'streaming');
  assert.ok(fake.state.dials > dials);
  fake.events.push('hello', '{}');
  await until('event after recovery', () => got.includes('hello'));
});

test('a relay close 1013 backs off (with the floor), then recovers', async () => {
  const { fake, c, evStates } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  const t0 = Date.now();
  fake.dropAll(1013);
  await until('busy', () => evStates.includes('reconnecting:busy'));
  await until('recovered', () => es.state === 'streaming' && fake.state.eventOpens === 2);
  assert.ok(Date.now() - t0 >= FAST.busyFloorMs - 5, `waited ${Date.now() - t0} ms`);
});

test('lifetime end (ERROR 0 E_LIMIT): a fresh session and the stream again', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  const dials = fake.state.dials;
  fake.events.sessionError(3);
  await until('reopened on a fresh session', () => fake.state.eventOpens === 2 && es.state === 'streaming');
  assert.ok(fake.state.dials > dials, 'a new connection (fresh IK), not the old one');
});

test('ERROR 0 E_REVOKED: revoked, stopped, no reconnect storm; the client state says revoked', async () => {
  const { fake, c, evStates } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  const dials = fake.state.dials;
  fake.events.sessionError(5);
  await until('revoked', () => es.state === 'revoked');
  await sleep(500);
  assert.equal(fake.state.dials, dials);
  assert.equal(fake.state.eventOpens, 1);
  assert.equal(c.state, 'revoked');
  assert.ok(!evStates.slice(evStates.indexOf('revoked')).includes('reconnecting'));
  // only an explicit start asks again
  es.start();
  await sleep(50);
});

test('HTTP 403 on /events (the server refuses the token): revoked and stopped', async () => {
  const { fake, c } = await paired({ eventsStatus: 403 });
  const es = c.events({ onEvent() {} });
  es.start();
  await until('revoked', () => es.state === 'revoked');
  await sleep(300);
  assert.equal(fake.state.eventOpens, 1);
  assert.equal(c.state, 'revoked');
});

test('a socket the relay refuses (revoked device or relay down) stops after three tries with class refused', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  fake.revoke(); // the allow list drops the device: dials are refused from now on
  await until('failed', () => es.state === 'failed', 5000);
  assert.equal(es.detail.class, 'refused');
  const dials = fake.state.dials;
  await sleep(400);
  assert.equal(fake.state.dials, dials, 'no more dials once it gave up');
});

test('a wiped store stops the stream: not paired', async () => {
  const fake = createFakeRelay();
  const backend = memoryBackend();
  const c = createRelayClient({ store: createStore(backend), WebSocketImpl: fake.FakeWS, sasWaitMs: 2000, pairTries: 1, eventDelays: FAST });
  open.push(c);
  let sas;
  const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(20);
  await fake.ownerTypes(sas);
  await p;
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  backend._map.clear();
  fake.events.end();
  await until('failed', () => es.state === 'failed');
  assert.equal(es.detail.class, 'not_paired');
  assert.equal(c.state, 'not_paired');
});

test('a hostile stream (a 20 KiB line) is cut off and reopened with backoff', async () => {
  const { fake, c, evStates } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  fake.events.raw('data: ' + 'x'.repeat(20000));
  await until('line_too_long', () => evStates.includes('reconnecting:line_too_long'));
  await until('reopened', () => fake.state.eventOpens === 2 && es.state === 'streaming');
  assert.ok(fake.state.cancels >= 1);
});

test('forget stops the stream', async () => {
  const { fake, c } = await paired();
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  await c.forget();
  assert.equal(es.state, 'off');
  await sleep(200);
  assert.equal(fake.state.eventOpens, 1);
});

test('forget while the stream is mid-reconnect: a late failed dial does not overwrite not_paired', async () => {
  const fake = createFakeRelay();
  // every socket reports open/close 120 ms late, so a dial is still in flight when forget() runs
  class Slow extends fake.FakeWS {
    set onopen(f) { this._o = f && ((e) => setTimeout(() => f(e), 120)); }
    get onopen() { return this._o; }
    set onclose(f) { this._c = f && ((e) => setTimeout(() => f(e), 120)); }
    get onclose() { return this._c; }
  }
  const c = createRelayClient({ store: createStore(memoryBackend()), WebSocketImpl: Slow, sasWaitMs: 4000, pairTries: 1, dialTimeoutMs: 2000, eventDelays: FAST });
  open.push(c);
  let sas;
  const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await sleep(5);
  await sleep(300);
  await fake.ownerTypes(sas);
  await p;
  const es = c.events({ onEvent() {} });
  es.start();
  await until('streaming', () => es.state === 'streaming');
  fake.revoke(); // the next dial is refused
  await until('a dial in flight', () => es.state === 'opening' && c.state === 'connecting', 5000);
  await c.forget();
  await sleep(600);
  assert.equal(c.state, 'not_paired');
  assert.equal(es.state, 'off');
});
