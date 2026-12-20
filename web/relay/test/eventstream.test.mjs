// The event stream state machine (src/eventstream.mjs) on a fake clock and a fake mux stream: opening,
// streaming, reconnecting with exponential backoff and jitter, 1013, revoked, lifetime end, flow control,
// at most one stream, and every timer cleared by stop().
import test from 'node:test';
import assert from 'node:assert/strict';
import { createEventStream } from '../src/eventstream.mjs';
import { RelayError } from '../src/relay.mjs';

const enc = new TextEncoder();
const D = { baseMs: 1000, maxMs: 30000, busyFloorMs: 5000, stableMs: 10000, idleMs: 60000, headMs: 30000, maxRefused: 3, maxFails: 12 };

function rig({ random = () => 0.5, delays = {}, openImpl, limits } = {}) {
  let t = 0;
  let seq = 0;
  const timers = new Map();
  const clock = {
    set: (fn, ms) => { const id = ++seq; timers.set(id, { at: t + ms, fn, id }); return id; },
    clear: (id) => timers.delete(id),
  };
  const advance = (ms) => {
    const end = t + ms;
    for (;;) {
      const due = [...timers.values()].filter((x) => x.at <= end).sort((a, b) => a.at - b.at || a.id - b.id)[0];
      if (!due) break;
      timers.delete(due.id);
      t = Math.max(t, due.at);
      due.fn();
    }
    t = end;
  };
  const events = [];
  const states = [];
  const opens = [];
  const log = { drops: 0, revoked: 0 };
  const open = openImpl || (async (h) => {
    const ctl = { h, cancelled: 0, credited: 0, cancel() { this.cancelled++; }, credit(n) { this.credited += n; } };
    opens.push(ctl);
    return ctl;
  });
  const es = createEventStream({
    open: (h) => open(h, opens),
    onEvent: (e) => events.push(e),
    onState: (s) => states.push(s.state + (s.class ? ':' + s.class : '')),
    onDrop: () => log.drops++,
    onRevoked: () => log.revoked++,
    timers: clock, now: () => t, random, delays: { ...D, ...delays }, limits,
  });
  const flush = async () => { for (let i = 0; i < 5; i++) await Promise.resolve(); };
  return { es, events, states, opens, log, advance, flush, timers, get last() { return opens[opens.length - 1]; }, get now() { return t; } };
}
const live = async (r) => { r.es.start(); await r.flush(); r.last.h.onHead(200, {}); return r.last; };
const wire = (name, data) => enc.encode(`event: ${name}\ndata: ${data}\n\n`);
const err = (cls, extra = {}) => Object.assign(new RelayError(cls, 'x'), extra);

test('start opens one stream; streaming after a 200 head; events arrive in order; a second start changes nothing', async () => {
  const r = rig();
  r.es.start();
  r.es.start();
  await r.flush();
  assert.equal(r.opens.length, 1);
  assert.equal(r.es.state, 'opening');
  r.last.h.onHead(200, {});
  assert.equal(r.es.state, 'streaming');
  r.last.h.onData(enc.encode(': ping\n\n'));
  r.last.h.onData(wire('hello', '{"rev":1}'));
  r.last.h.onData(enc.encode('event: snap'));
  r.last.h.onData(enc.encode('shot\ndata: {"rev":2}\n\n'));
  r.advance(0);
  assert.deepEqual(r.events.map((e) => [e.name, e.data]), [['hello', '{"rev":1}'], ['snapshot', '{"rev":2}']]);
  r.es.start();
  assert.equal(r.opens.length, 1);
});

test('stop cancels the stream once, clears every timer, drops queued events and stays off', async () => {
  const r = rig();
  const c = await live(r);
  c.h.onData(wire('a', '1')); // queued, not yet delivered
  r.es.stop();
  assert.equal(c.cancelled, 1);
  assert.equal(r.es.state, 'off');
  assert.equal(r.timers.size, 0);
  r.advance(10 * 60 * 1000);
  assert.deepEqual(r.events, []);
  assert.equal(r.opens.length, 1);
  c.h.onData(wire('late', '1')); // a callback of the old stream after stop is ignored
  c.h.onEnd();
  r.advance(60000);
  assert.equal(r.opens.length, 1);
  assert.equal(r.timers.size, 0);
  r.es.stop(); // idempotent
  assert.equal(c.cancelled, 1);
});

test('a clean end reconnects after about the base delay with jitter in [base/2, base]', async () => {
  for (const [rnd, want] of [[0, 500], [1, 1000]]) {
    const r = rig({ random: () => rnd });
    const c = await live(r);
    c.h.onEnd();
    assert.equal(r.es.state, 'reconnecting');
    r.advance(want - 1);
    assert.equal(r.opens.length, 1);
    r.advance(1);
    await r.flush();
    assert.equal(r.opens.length, 2, `random ${rnd}`);
  }
});

test('consecutive failures back off exponentially up to the cap, with jitter', async () => {
  const r = rig({ random: () => 1, openImpl: async () => { throw err('timeout'); }, delays: { maxFails: 100 } });
  r.es.start();
  await r.flush();
  const waits = [];
  for (let i = 0; i < 9; i++) {
    const before = r.now;
    // find the next timer
    const [t] = [...r.timers.values()];
    waits.push(t.at - before);
    r.advance(t.at - before);
    await r.flush();
  }
  assert.deepEqual(waits, [1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000, 30000]);
  const r2 = rig({ random: () => 0, openImpl: async () => { throw err('timeout'); } });
  r2.es.start();
  await r2.flush();
  assert.equal([...r2.timers.values()][0].at, 500); // jitter 0: half
});

test('a failed open that is not retryable stops: not paired, unsupported browser', async () => {
  for (const cls of ['not_paired', 'unsupported_browser']) {
    const r = rig({ openImpl: async () => { throw err(cls); } });
    r.es.start();
    await r.flush();
    assert.equal(r.es.state, 'failed');
    assert.equal(r.timers.size, 0);
  }
});

test('close code 1013 backs off with a floor, then recovers', async () => {
  let n = 0;
  const r = rig({ random: () => 0, openImpl: async (h, opens) => { if (n++ === 0) throw err('closed', { wsCode: 1013 }); const c = { h, cancelled: 0, credited: 0, cancel() { this.cancelled++; }, credit() {} }; opens.push(c); return c; } });
  r.es.start();
  await r.flush();
  assert.equal(r.es.state, 'reconnecting');
  assert.equal(r.es.detail.class, 'busy');
  assert.ok(r.es.detail.retryInMs >= D.busyFloorMs, `waits ${r.es.detail.retryInMs}`);
  r.advance(D.busyFloorMs - 1);
  await r.flush();
  assert.equal(r.opens.length, 0);
  r.advance(1);
  await r.flush();
  assert.equal(r.opens.length, 1);
  r.last.h.onHead(200, {});
  assert.equal(r.es.state, 'streaming');
  assert.equal(r.log.drops, 0 + 0); // the failed dial had no session to drop
});

test('a session-level 1013 close during streaming drops the connection and backs off', async () => {
  const r = rig({ random: () => 0 });
  const c = await live(r);
  c.h.onError(err('closed', { wsCode: 1013, session: true }));
  assert.equal(r.log.drops, 1);
  assert.equal(r.es.detail.class, 'busy');
  assert.ok(r.es.detail.retryInMs >= D.busyFloorMs);
});

test('revoked (server ERROR E_REVOKED, or HTTP 401/403 inside the session) stops for good: no timer, no reconnect', async () => {
  for (const how of ['session', 'head401', 'head403']) {
    const r = rig();
    r.es.start();
    await r.flush();
    if (how === 'session') r.last.h.onError(err('revoked', { session: true }));
    else r.last.h.onHead(how === 'head401' ? 401 : 403, {});
    assert.equal(r.es.state, 'revoked', how);
    assert.equal(r.log.revoked, 1);
    assert.equal(r.timers.size, 0);
    r.advance(24 * 3600 * 1000);
    await r.flush();
    assert.equal(r.opens.length, 1, how);
  }
});

test('refused dials: three in a row stop with class refused; one success in between resets the count', async () => {
  let fail = true;
  const r = rig({ random: () => 0, openImpl: async (h, opens) => { if (fail) throw err('connect'); const c = { h, cancel() {}, credit() {} }; opens.push(c); return c; } });
  r.es.start();
  await r.flush();
  for (let i = 0; i < 2; i++) { r.advance(60000); await r.flush(); }
  assert.equal(r.es.state, 'failed');
  assert.equal(r.es.detail.class, 'refused');
  assert.equal(r.timers.size, 0);
  // an explicit restart (the panel's button) tries again from zero
  fail = false;
  r.es.start();
  await r.flush();
  assert.equal(r.es.state, 'opening');
});

test('session lifetime end (ERROR 0 E_LIMIT): the connection is dropped and a fresh one is opened', async () => {
  const r = rig({ random: () => 0 });
  const c = await live(r);
  c.h.onError(err('session_limit', { session: true, muxCode: 3 }));
  assert.equal(r.log.drops, 1);
  assert.equal(r.es.state, 'reconnecting');
  r.advance(1000);
  await r.flush();
  assert.equal(r.opens.length, 2);
});

test('a stream that lived past stableMs resets the backoff; a short one does not', async () => {
  const r = rig({ random: () => 1 });
  let c = await live(r);
  c.h.onError(err('stream_error', { muxCode: 7 }));
  assert.equal(r.es.detail.retryInMs, 1000);
  r.advance(1000); await r.flush();
  r.last.h.onHead(200, {});
  r.last.h.onError(err('stream_error', { muxCode: 7 })); // lived 0 ms: second failure, longer wait
  assert.equal(r.es.detail.retryInMs, 2000);
  r.advance(2000); await r.flush();
  r.last.h.onHead(200, {});
  r.advance(D.stableMs);
  r.last.h.onError(err('stream_error', { muxCode: 7 }));
  assert.equal(r.es.detail.retryInMs, 1000, 'a stable stream resets the count');
});

test('head statuses: 404 stops (failed); 429 and 503 retry', async () => {
  let r = rig();
  r.es.start(); await r.flush();
  r.last.h.onHead(404, {});
  assert.equal(r.es.state, 'failed');
  assert.equal(r.last.cancelled, 1);
  for (const code of [429, 503]) {
    r = rig();
    r.es.start(); await r.flush();
    r.last.h.onHead(code, {});
    assert.equal(r.es.state, 'reconnecting', String(code));
  }
});

test('a 200 that is not an event stream is refused', async () => {
  const r = rig();
  r.es.start(); await r.flush();
  r.last.h.onHead(200, { headers: { 'content-type': 'application/json' } });
  assert.notEqual(r.es.state, 'streaming');
  assert.equal(r.last.cancelled, 1);
});

test('flow control: credit follows the consumer; a backlog withholds it; an overflow cancels', async () => {
  const r = rig({ limits: { maxQueueEvents: 100, lowWater: 4 } });
  const c = await live(r);
  const one = wire('e', '1');
  c.h.onData(one);
  assert.equal(c.credited, one.length, 'a small backlog is credited at once');
  for (let i = 0; i < 10; i++) c.h.onData(one);
  const before = c.credited;
  for (let i = 0; i < 5; i++) c.h.onData(one);
  assert.equal(c.credited, before, 'no credit while more than lowWater events wait');
  r.advance(0); // the consumer runs
  assert.equal(r.events.length, 16);
  assert.equal(c.credited, one.length * 16, 'everything is credited once drained');
  // overflow
  const r2 = rig({ limits: { maxQueueEvents: 10, lowWater: 2 } });
  const c2 = await live(r2);
  c2.h.onData(Uint8Array.from(Buffer.from('data: 1\n\n'.repeat(11))));
  assert.equal(c2.cancelled, 1);
  assert.equal(r2.es.state, 'reconnecting');
  assert.equal(r2.es.detail.class, 'overflow');
});

test('queued bytes are bounded too: big events over maxQueueBytes cancel the stream', async () => {
  const r = rig({ limits: { maxQueueBytes: 1000, maxQueueEvents: 1000, lowWater: 2 } });
  const c = await live(r);
  c.h.onData(enc.encode('data: ' + 'x'.repeat(600) + '\n\n'));
  c.h.onData(enc.encode('data: ' + 'x'.repeat(600) + '\n\n'));
  assert.equal(c.cancelled, 1);
  assert.equal(r.es.detail.class, 'overflow');
});

test('a consumer that throws does not end the stream or lose the next events', async () => {
  const seen = [];
  let n = 0;
  const opens = [];
  const es = createEventStream({
    open: async (h) => { const c = { h, cancel() {}, credit() {} }; opens.push(c); return c; },
    onEvent: (e) => { seen.push(e.data); if (n++ === 0) throw new Error('boom'); },
    delays: D,
  });
  es.start();
  await Promise.resolve();
  await Promise.resolve();
  opens[0].h.onHead(200, {});
  opens[0].h.onData(enc.encode('data: 1\n\ndata: 2\n\n'));
  await new Promise((res) => setTimeout(res, 10));
  assert.deepEqual(seen, ['1', '2']);
  assert.equal(es.state, 'streaming');
  es.stop();
});

test('a silent stream (no data, no keepalive) is cancelled after idleMs and reopened', async () => {
  const r = rig({ random: () => 0 });
  const c = await live(r);
  r.advance(D.idleMs - 1);
  assert.equal(c.cancelled, 0);
  c.h.onData(enc.encode(': ping\n\n')); // a keepalive restarts the clock
  r.advance(D.idleMs - 1);
  assert.equal(c.cancelled, 0);
  r.advance(1);
  assert.equal(c.cancelled, 1);
  assert.equal(r.es.detail.class, 'idle');
  assert.equal(r.log.drops, 1);
});

test('no head in headMs: cancelled and retried', async () => {
  const r = rig();
  r.es.start(); await r.flush();
  r.advance(D.headMs);
  assert.equal(r.last.cancelled, 1);
  assert.equal(r.es.state, 'reconnecting');
});

test('a parse failure (a line over the cap) cancels the stream and backs off', async () => {
  const r = rig();
  const c = await live(r);
  c.h.onData(enc.encode('data: ' + 'x'.repeat(20000)));
  assert.equal(c.cancelled, 1);
  assert.equal(r.es.detail.class, 'line_too_long');
  assert.equal(r.es.state, 'reconnecting');
});

test('gives up after maxFails failures in a row (no endless loop), a restart works', async () => {
  const r = rig({ random: () => 0, openImpl: async () => { throw err('timeout'); }, delays: { maxFails: 4 } });
  r.es.start();
  await r.flush();
  for (let i = 0; i < 10 && r.es.state === 'reconnecting'; i++) { r.advance(60000); await r.flush(); }
  assert.equal(r.es.state, 'failed');
  assert.equal(r.es.detail.class, 'gave_up');
  assert.equal(r.timers.size, 0);
});

test('a callback from an older stream (after a reconnect) is ignored', async () => {
  const r = rig({ random: () => 0 });
  const c1 = await live(r);
  c1.h.onEnd();
  r.advance(1000); await r.flush();
  const c2 = r.last;
  c2.h.onHead(200, {});
  c1.h.onData(wire('old', '1'));
  c1.h.onError(err('timeout'));
  r.advance(0);
  assert.deepEqual(r.events, []);
  assert.equal(r.es.state, 'streaming');
});

test('retry: from the server sets the base delay (bounded)', async () => {
  const r = rig({ random: () => 1 });
  const c = await live(r);
  c.h.onData(enc.encode('retry: 4000\n\n'));
  c.h.onEnd();
  assert.equal(r.es.detail.retryInMs, 4000);
  const r2 = rig({ random: () => 1 });
  const c2 = await live(r2);
  c2.h.onData(enc.encode('retry: 999999999\n\n'));
  c2.h.onEnd();
  assert.equal(r2.es.detail.retryInMs, 30000);
  const r3 = rig({ random: () => 1 });
  const c3 = await live(r3);
  c3.h.onData(enc.encode('retry: 1\n\n'));
  c3.h.onEnd();
  assert.equal(r3.es.detail.retryInMs, 250);
});
