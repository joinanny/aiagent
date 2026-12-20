// The SSE parser: the same events whatever the split of the bytes, and the caps.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createSSEParser, SSEError } from '../src/sse.mjs';

const enc = new TextEncoder();
const run = (chunks, limits) => {
  const events = [];
  const retries = [];
  const comments = [];
  const p = createSSEParser({ onEvent: (e) => events.push(e), onRetry: (n) => retries.push(n), onComment: (c) => comments.push(c), limits });
  for (const c of chunks) p.feed(typeof c === 'string' ? enc.encode(c) : c);
  return { events, retries, comments, p };
};
const whole = (s) => run([s]);

// [wire, events, retries, comments]
const CASES = [
  ['event: hello\ndata: {"rev":1}\n\n', [{ name: 'hello', data: '{"rev":1}', id: '' }]],
  ['event: hello\r\ndata: x\r\n\r\n', [{ name: 'hello', data: 'x', id: '' }]],
  ['event: a\rdata: x\r\r', [{ name: 'a', data: 'x', id: '' }]],
  ['data: one\ndata: two\n\n', [{ name: 'message', data: 'one\ntwo', id: '' }]],
  ['data:\ndata:\n\n', [{ name: 'message', data: '\n', id: '' }]],
  ['data: x\n', []], // no blank line: not dispatched
  ['\n\n\n', []],
  ['event: nodata\n\ndata: y\n\n', [{ name: 'message', data: 'y', id: '' }]], // the name does not leak into the next event
  [': ping\n\nevent: s\ndata: 1\n\n', [{ name: 's', data: '1', id: '' }], [], [' ping']],
  ['data:no-space\n\n', [{ name: 'message', data: 'no-space', id: '' }]],
  ['data:  two-spaces\n\n', [{ name: 'message', data: ' two-spaces', id: '' }]],
  ['data\n\n', [{ name: 'message', data: '', id: '' }]],
  ['id: 7\ndata: a\n\ndata: b\n\n', [{ name: 'message', data: 'a', id: '7' }, { name: 'message', data: 'b', id: '7' }]],
  ['id: a\0b\ndata: a\n\n', [{ name: 'message', data: 'a', id: '' }]], // an id with NUL is ignored
  ['retry: 3000\ndata: a\n\n', [{ name: 'message', data: 'a', id: '' }], [3000]],
  ['retry: abc\nretry: 12x\nretry: -5\ndata: a\n\n', [{ name: 'message', data: 'a', id: '' }], []],
  ['unknown: x\nevent: e\ndata: d\n\n', [{ name: 'e', data: 'd', id: '' }]],
  ['﻿event: e\ndata: é€😀\n\n', [{ name: 'e', data: 'é€😀', id: '' }]],
  ['event: a\ndata: 1\n\nevent: b\ndata: 2\n\n: ping\n\nevent: c\ndata: 3\n\n', [{ name: 'a', data: '1', id: '' }, { name: 'b', data: '2', id: '' }, { name: 'c', data: '3', id: '' }], [], [' ping']],
  ['data: a\r\n\n', [{ name: 'message', data: 'a', id: '' }]], // CRLF then LF: a blank line
  ['data: a\n\r\n', [{ name: 'message', data: 'a', id: '' }]],
];

test('whole-buffer parsing of the table', () => {
  for (const [wire, events, retries = [], comments = []] of CASES) {
    const r = whole(wire);
    assert.deepEqual(r.events, events, JSON.stringify(wire));
    assert.deepEqual(r.retries, retries, JSON.stringify(wire));
    assert.deepEqual(r.comments, comments, JSON.stringify(wire));
  }
});

// the same bytes cut anywhere give the same result: every single cut, every pair of cuts, and 300 random cuttings
const cuts = (bytes, at) => {
  const out = [];
  let prev = 0;
  for (const a of [...at, bytes.length]) { out.push(bytes.subarray(prev, a)); prev = a; }
  return out;
};
test('every split of every case gives the whole-buffer result (one cut, two cuts, one byte at a time)', () => {
  for (const [wire, events, retries = [], comments = []] of CASES) {
    const b = enc.encode(wire);
    const check = (chunks, what) => {
      const r = run(chunks);
      assert.deepEqual([r.events, r.retries, r.comments], [events, retries, comments], `${JSON.stringify(wire)} ${what}`);
    };
    for (let i = 0; i <= b.length; i++) check(cuts(b, [i]), `cut at ${i}`);
    for (let i = 0; i <= b.length; i++) for (let j = i; j <= b.length; j++) check(cuts(b, [i, j]), `cuts at ${i},${j}`);
    check([...b].map((x) => Uint8Array.of(x)), 'byte by byte');
  }
});

test('300 seeded random cuttings of one long stream', () => {
  let seed = 12345;
  const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff);
  const wire = CASES.map((c) => c[0]).filter((w) => w.endsWith('\n\n') || w.endsWith('\r\r')).join('') + 'event: end\r\ndata: x\r\n\r\n';
  const want = whole(wire).events;
  assert.ok(want.length > 15);
  const b = enc.encode(wire);
  for (let n = 0; n < 300; n++) {
    const at = [];
    for (let i = 0; i < 1 + Math.floor(rnd() * 12); i++) at.push(Math.floor(rnd() * b.length));
    at.sort((x, y) => x - y);
    assert.deepEqual(run(cuts(b, at)).events, want, `cuts ${at}`);
  }
});

test('a multi-byte character cut in the middle is not mangled', () => {
  const b = enc.encode('data: 😀é€\n\n');
  for (let i = 1; i < b.length; i++) assert.equal(run([b.subarray(0, i), b.subarray(i)]).events[0].data, '😀é€', `cut ${i}`);
});

test('a CR at the end of a chunk and the LF at the start of the next are one line end', () => {
  const r = run(['data: a\r', '\ndata: b\r', '\n\r', '\n']);
  assert.deepEqual(r.events, [{ name: 'message', data: 'a\nb', id: '' }]);
});

test('lastEventId carries over; reset keeps it and drops half-read input', () => {
  const r = run(['id: 5\ndata: a\n\ndata: half']);
  assert.equal(r.p.lastEventId, '5');
  r.p.reset();
  r.p.feed(enc.encode('\n\ndata: b\n\n'));
  assert.deepEqual(r.events.map((e) => e.data), ['a', 'b']);
  assert.equal(r.p.lastEventId, '5');
});

test('caps: a giant line, a giant event, a long name, a long id are fatal and the parser then refuses input', () => {
  const lim = { maxLine: 64, maxEventData: 100, maxName: 8, maxId: 8 };
  const expect = (wire, cls) => {
    const events = [];
    const p = createSSEParser({ onEvent: (e) => events.push(e), limits: lim });
    assert.throws(() => p.feed(enc.encode(wire)), (e) => e instanceof SSEError && e.class === cls, cls);
    assert.throws(() => p.feed(enc.encode('data: x\n\n')), SSEError); // poisoned
    assert.equal(events.length, 0);
  };
  expect('data: ' + 'x'.repeat(100) + '\n\n', 'line_too_long');
  expect('data: ' + 'x'.repeat(100), 'line_too_long'); // no line end yet: the partial line is already over
  expect(('data: ' + 'x'.repeat(40) + '\n').repeat(3) + '\n', 'event_too_large');
  expect('event: ' + 'n'.repeat(9) + '\n\n', 'name_too_long');
  expect('id: ' + 'i'.repeat(9) + '\n\n', 'id_too_long');
  // a giant line arriving in small chunks is cut off as soon as it passes the cap, not at its end
  const p = createSSEParser({ onEvent() {}, limits: lim });
  let fed = 0;
  assert.throws(() => { for (;;) { p.feed(enc.encode('xxxxxxxx')); fed += 8; } }, SSEError);
  assert.ok(fed <= 72, `stopped after ${fed} bytes`);
});

test('a very long stream of tiny events does not retain them', () => {
  let n = 0;
  const p = createSSEParser({ onEvent: () => n++ });
  const chunk = enc.encode('event: e\ndata: 1\n\n'.repeat(1000));
  for (let i = 0; i < 100; i++) p.feed(chunk);
  assert.equal(n, 100000);
});

test('random bytes never throw anything but SSEError and never crash', () => {
  let seed = 99;
  const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff);
  for (let n = 0; n < 200; n++) {
    const b = Uint8Array.from({ length: 1 + Math.floor(rnd() * 300) }, () => Math.floor(rnd() * 256));
    const p = createSSEParser({ onEvent() {}, limits: { maxLine: 80, maxEventData: 120 } });
    try { p.feed(b); } catch (e) { assert.ok(e instanceof SSEError); }
  }
});
