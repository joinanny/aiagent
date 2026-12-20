// Proof tests of the W2 review round (agy neon findings, verified by a separate verifier with failing tests;
// docs/V6_RELAY_W2_NOTES.md "Review findings and fixes"). Each test states the CORRECT behaviour: it was red
// before the fix. AI-assisted review, not an independent cryptographic audit.
import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { createRelayClient } from '../src/client.mjs';
import { createStore, memoryBackend, dbNameFor, fromHex } from '../src/store.mjs';
import { parsePairLink, previewPairLink } from '../src/link.mjs';
import { CipherState } from '../src/noise.mjs';
import { createFakeRelay } from './fakerelay.mjs';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const opened = [];
after(() => opened.forEach((c) => { try { c.close(); } catch {} }));
const mk = (WS, backend = memoryBackend(), extra = {}) => {
  const c = createRelayClient({ store: createStore(backend), WebSocketImpl: WS, sasWaitMs: 2000, pairTries: 1, ...extra });
  opened.push(c);
  return { backend, c };
};
const pairOk = async (fake, c, link, opts) => {
  let sas;
  const p = c.pair(link ?? fake.link(), { onSas: (s) => (sas = s), ...opts });
  while (!sas) await sleep(5);
  await sleep(20);
  assert.equal(await fake.ownerTypes(sas), true);
  await p;
};
// routes ws://127.0.0.1:<port> to one of several fakes
const router = (byPort) => class { constructor(url, p) { return new byPort[new URL(url.replace(/^ws/, 'http')).port].FakeWS(url, p); } };

test('M1 the pairing lives in a database per signed-in user', async () => {
  assert.notEqual(dbNameFor('admin:root'), dbNameFor('anna'));
  assert.equal(dbNameFor('anna'), dbNameFor('anna'));
  assert.throws(() => dbNameFor(''), /user/);
  assert.throws(() => dbNameFor(undefined), /user/);
  const seen = [];
  globalThis.indexedDB = { open: (name) => { seen.push(name); throw new Error('stop'); } };
  await import('../src/index.mjs');
  for (const u of ['A', 'B']) await globalThis.AiagentRelay.browserStore(u).load().catch(() => {});
  delete globalThis.indexedDB;
  assert.equal(new Set(seen).size, 2, JSON.stringify(seen));
});

test('M2 a second link does not replace a live pairing unless the caller says replace; replacing closes the old socket', async () => {
  const f1 = createFakeRelay();
  const f2 = createFakeRelay({ token: 'SECOND-TOKEN-0123456789' });
  const { c, backend } = mk(router({ 9: f1, 10: f2 }));
  await pairOk(f1, c);
  const before = await createStore(backend).load();
  const link2 = f2.link({ relay: 'ws://127.0.0.1:10' });
  await assert.rejects(c.pair(link2), (e) => e.class === 'already_paired');
  assert.equal((await createStore(backend).load()).serverId, f1.serverId);
  assert.equal(c.state, 'connected', 'a refused replacement must not break the live pairing');
  assert.ok(f1.conns.size >= 1);
  await pairOk(f2, c, link2, { replace: true });
  const after = await createStore(backend).load();
  assert.equal(after.serverId, f2.serverId);
  assert.notEqual(after.token, before.token);
  assert.equal(f1.conns.size, 0, 'the old pairing connection must be closed');
});

test('M2 (store) a failing save leaves the old pairing whole; two tabs saving at once leave one whole pairing', async () => {
  const f = createFakeRelay();
  const backend = memoryBackend();
  const { c } = mk(f.FakeWS, backend);
  await pairOk(f, c);
  const store = createStore(backend);
  const a = await store.load();
  const rec = (pair, token) => ({ pair, token, deviceId: 'd', serverId: 'a'.repeat(26), serverPublic: new Uint8Array(32), serverSigningPublic: new Uint8Array(32), relayUrl: 'ws://127.0.0.1:9' });
  const flaky = { ...backend, put: async () => { throw new Error('quota'); } };
  const newPair = await crypto.subtle.generateKey({ name: 'X25519' }, false, ['deriveBits']);
  await assert.rejects(createStore(flaky).save(rec(newPair, 'NEW')));
  const b = await store.load();
  assert.equal(b.token, a.token);
  assert.equal(Buffer.from(await crypto.subtle.exportKey('raw', b.pair.publicKey)).toString('hex'), Buffer.from(await crypto.subtle.exportKey('raw', a.pair.publicKey)).toString('hex'));

  let lost = 0;
  for (let i = 0; i < 40; i++) {
    const m = memoryBackend();
    const slow = { ...m, get: async (k) => { await sleep(Math.random() * 3); return m.get(k); }, put: async (k, v) => { await sleep(Math.random() * 3); return m.put(k, v); } };
    const pA = await crypto.subtle.generateKey({ name: 'X25519' }, false, ['deriveBits']);
    const pB = await crypto.subtle.generateKey({ name: 'X25519' }, false, ['deriveBits']);
    await Promise.all([createStore(slow).save(rec(pA, 'TAB-A')), createStore(slow).save(rec(pB, 'TAB-B'))]);
    const got = await createStore(m).load();
    if (got === null) { lost++; continue; }
    const want = got.token === 'TAB-A' ? pA : pB; // the device key must belong to the token that was kept
    assert.equal(Buffer.from(await crypto.subtle.exportKey('raw', got.pair.publicKey)).toString('hex'), Buffer.from(await crypto.subtle.exportKey('raw', want.publicKey)).toString('hex'));
  }
  assert.equal(lost, 0, `${lost} of 40 racing saves lost the pairing`);
});

test('M2 (store) a record with invalid hex is refused, not read as zeros', () => {
  assert.throws(() => fromHex('zz01'), /hex/);
  assert.throws(() => fromHex('abc'), /hex/);
  assert.deepEqual([...fromHex('00ff')], [0, 255]);
});

test('O1 a request timeout closes the socket and says failed (not revoked)', async () => {
  const f = createFakeRelay();
  let silent = false;
  class Silent extends f.FakeWS { send(b) { if (silent && this.kind === 'ik' && this.session && b.length > 98) return; return super.send(b); } }
  const { c } = mk(Silent, memoryBackend(), { responseTimeoutMs: 80 });
  await pairOk(f, c);
  await c.get('/me'); // connected, live socket
  const live = f.conns.size;
  silent = true;
  await assert.rejects(c.get('/me'), (e) => e.class === 'timeout');
  assert.equal(c.state, 'failed');
  assert.equal(c.detail.class, 'timeout');
  assert.equal(f.state.revoked, false);
  assert.ok(f.conns.size < live, 'the socket must be closed after a timeout');
});

test('O1 concurrent get() calls share one connection', async () => {
  const f = createFakeRelay();
  const { c } = mk(f.FakeWS);
  await pairOk(f, c);
  c.close();
  const before = f.conns.size;
  await Promise.all([c.get('/me'), c.get('/snapshot'), c.get('/me')]);
  assert.equal(f.conns.size - before, 1);
});

test('O1 revoked is only shown when the server says so: a refused connection is "lost", a 403 answer is "revoked"', async () => {
  const f = createFakeRelay();
  const { c } = mk(f.FakeWS);
  await pairOk(f, c);
  f.revoke();
  await assert.rejects(c.get('/me'));
  assert.equal(c.state, 'lost');
  const g = createFakeRelay({ answer403: true });
  const { c: c2 } = mk(g.FakeWS);
  await pairOk(g, c2);
  await assert.rejects(c2.get('/me'), (e) => e.class === 'revoked');
  assert.equal(c2.state, 'revoked');
  const h = createFakeRelay({ answer404: true });
  const { c: c3 } = mk(h.FakeWS);
  await pairOk(h, c3);
  await assert.rejects(c3.get('/me'));
  assert.equal(c3.state, 'failed', 'a 404 is a route problem, not a revocation');
});

test('L7 a socket that never opens ends the dial with class timeout and is closed', async () => {
  const f = createFakeRelay();
  let closed = 0;
  class Black { constructor() { this.protocol = ''; } send() {} close() { closed++; } }
  const { c } = mk(Black, memoryBackend(), { dialTimeoutMs: 100 });
  await assert.rejects(c.pair(f.link()), (e) => e.class === 'timeout');
  assert.equal(c.state, 'failed');
  assert.ok(closed >= 1);
});

test('L2 link parser: canonical base64url only, no duplicate parameters, atob errors get a class, a stray prefix is refused', () => {
  const f = createFakeRelay();
  const link = f.link({ relay: 'wss://relay.example' });
  assert.ok(parsePairLink(link));
  const t = link.match(/t=pair_([A-Za-z0-9_-]{43})/)[1];
  const alpha = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
  const last = alpha.indexOf(t[42]);
  const alt = alpha[(last & ~15) | ((last & 15) ^ 1)];
  assert.throws(() => parsePairLink(link.replace(t, t.slice(0, 42) + alt)), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink(link.replace('#v=1', '#v=1&s=aaaaaaaaaaaaaaaaaaaaaaaaaa')), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink(link.replace('#v=1', '#v=1&v=1')), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink(link.replace(/k=[^&]+/, 'k=AAAAA')), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink(link.replace(/k=[^&]+/, 'k=%FF')), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink('javascript:alert(1)' + link.slice(link.indexOf('#'))), (e) => e.class === 'bad_link');
  assert.throws(() => parsePairLink('https://user:pw@www.joinanny.com/pair' + link.slice(link.indexOf('#'))), (e) => e.class === 'bad_link');
});

test('M2 previewPairLink shows only the server id and the relay host, never the ticket', () => {
  const f = createFakeRelay();
  const link = f.link({ relay: 'wss://relay.example:8443' });
  const p = previewPairLink(link);
  assert.deepEqual(Object.keys(p).sort(), ['relayHost', 'serverId']);
  assert.equal(p.relayHost, 'relay.example:8443');
  assert.equal(p.serverId, f.serverId);
  assert.ok(!JSON.stringify(p).includes(link.match(/pair_[A-Za-z0-9_-]{43}/)[0]));
});

test('I nonce limit: with a lowered limit the next encrypt and decrypt are refused with the limit named, and a failed decrypt does not advance', () => {
  const key = () => new Uint8Array(32).fill(9);
  const a = new CipherState(key(), 3), b = new CipherState(key(), 3);
  const ct = [0, 1, 2].map((i) => a.encrypt(new Uint8Array(0), Uint8Array.of(i)));
  assert.throws(() => a.encrypt(new Uint8Array(0), Uint8Array.of(9)), /nonce limit/);
  assert.throws(() => b.decrypt(new Uint8Array(0), ct[1]), /authentication/); // out of order: the counter stays 0
  for (const i of [0, 1, 2]) assert.deepEqual([...b.decrypt(new Uint8Array(0), ct[i])], [i]);
  assert.throws(() => b.decrypt(new Uint8Array(0), ct[2]), /nonce limit/);
});
