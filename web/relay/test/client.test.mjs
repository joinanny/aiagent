// The shipped client (src/) against a fake relay speaking the real wire: pair, SAS, store, reconnect, GET, revoke,
// and the negative cases. The browser test (Go, -tags browser) runs the same flow against the real Worker.
import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { createRelayClient } from '../src/client.mjs';
import { createStore, memoryBackend } from '../src/store.mjs';
import { createFakeRelay } from './fakerelay.mjs';

const open = [];
after(() => open.forEach((c) => c.close()));

const make = (fake, backend = memoryBackend()) => {
  const states = [];
  const c = createRelayClient({ store: createStore(backend), WebSocketImpl: fake.FakeWS, onState: (s) => states.push(s.state), sasWaitMs: 2000, pairTries: 1 });
  open.push(c);
  return { c, states, backend };
};
const pairOk = async (fake, c) => {
  let sas;
  const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  while (!sas) await new Promise((r) => setTimeout(r, 5));
  await new Promise((r) => setTimeout(r, 20)); // the confirm frame reaches the server
  assert.match(sas, /^\d{6}$/);
  assert.equal(await fake.ownerTypes(sas), true);
  await p;
  return sas;
};

test('pair, SAS, store, GET /snapshot and /me with the token inside the Noise frame', async () => {
  const fake = createFakeRelay();
  const { c, states } = make(fake);
  await pairOk(fake, c);
  assert.equal(c.state, 'connected');
  const snap = await c.get('/snapshot');
  assert.deepEqual([snap.status, snap.json], [200, { path: '/snapshot', hello: 'snapshot' }]);
  assert.equal((await c.get('/me')).json.path, '/me');
  assert.ok(states.includes('sas'));
  assert.ok(fake.state.tokenSeen.every((t) => t === fake.token));
  // neither the ticket nor the token is on the wire in clear
  const wire = Buffer.concat(fake.state.sent);
  assert.ok(!wire.includes(Buffer.from(fake.token)));
  assert.ok(!JSON.stringify(c.detail).includes(fake.token));
});

test('the stored record holds no clear token; the device key and the wrap key are non-extractable CryptoKeys', async () => {
  const fake = createFakeRelay();
  const { c, backend } = make(fake);
  await pairOk(fake, c);
  const rec = backend._map.get('pairing');
  assert.deepEqual([...backend._map.keys()], ['pairing']); // one record, one write
  assert.ok(!Buffer.from(rec.ct).toString('latin1').includes(fake.token));
  assert.ok(!JSON.stringify(Object.keys(rec)).includes('token'));
  assert.equal(rec.device.privateKey.extractable, false);
  assert.equal(rec.wrap.extractable, false);
  // the record is bound to its wrap key and its device key: a swapped wrap key or device key means "wiped"
  const other = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
  backend._map.set('pairing', { ...rec, wrap: other });
  assert.equal(await createStore(backend).load(), null);
  const otherPair = await crypto.subtle.generateKey({ name: 'X25519' }, false, ['deriveBits']);
  backend._map.set('pairing', { ...rec, device: { privateKey: otherPair.privateKey, publicKey: otherPair.publicKey } });
  assert.equal(await createStore(backend).load(), null);
});

test('a second page load reconnects with IK from the stored keys', async () => {
  const fake = createFakeRelay();
  const a = make(fake);
  await pairOk(fake, a.c);
  a.c.close();
  const b = make(fake, a.backend);
  assert.equal(await b.c.init(), 'connecting');
  await b.c.connect();
  assert.equal((await b.c.get('/me')).status, 200);
});

test('revoke at the server makes the next call fail visibly (lost state), and it stays failed', async () => {
  const fake = createFakeRelay();
  const { c } = make(fake);
  await pairOk(fake, c);
  assert.equal((await c.get('/me')).status, 200);
  fake.revoke();
  await assert.rejects(c.get('/me'), (e) => ['closed', 'connect'].includes(e.class));
  assert.equal(c.state, 'lost'); // a refused connection: revoked or relay down, the browser cannot tell
  await assert.rejects(c.get('/snapshot'));
  assert.equal(c.state, 'lost');
});

test('wrong ticket: the handshake fails, nothing is stored, state failed', async () => {
  const fake = createFakeRelay();
  const { c, backend } = make(fake);
  await assert.rejects(c.pair(fake.link({ badTicket: true })), (e) => e.class === 'handshake');
  assert.equal(c.state, 'failed');
  assert.equal(backend._map.size === 0 || !backend._map.get('secret'), true);
});

test('wrong SAS typed by the owner: the server refuses, nothing is stored, no token reaches the page', async () => {
  const fake = createFakeRelay();
  const { c, backend } = make(fake);
  let sas;
  const p = c.pair(fake.link(), { onSas: (s) => (sas = s) });
  p.catch(() => {});
  while (!sas) await new Promise((r) => setTimeout(r, 5));
  await new Promise((r) => setTimeout(r, 20));
  const wrong = String((Number(sas) + 1) % 1000000).padStart(6, '0');
  assert.equal(await fake.ownerTypes(wrong), false);
  await assert.rejects(p);
  assert.equal(c.state, 'failed');
  assert.equal(await createStore(backend).load(), null);
});

test('the pairing ticket is single use: the same link a second time is refused', async () => {
  const fake = createFakeRelay();
  const a = make(fake);
  const link = fake.link();
  let sas;
  const p = a.c.pair(link, { onSas: (s) => (sas = s) });
  while (!sas) await new Promise((r) => setTimeout(r, 5));
  await new Promise((r) => setTimeout(r, 20));
  await fake.ownerTypes(sas);
  await p;
  const b = make(fake);
  await assert.rejects(b.c.pair(link));
  assert.equal(b.c.state, 'failed');
});

test('stored keys wiped: the next call says not paired and nothing connects', async () => {
  const fake = createFakeRelay();
  const { c, backend } = make(fake);
  await pairOk(fake, c);
  c.close();
  backend._map.clear();
  await assert.rejects(c.get('/me'), (e) => e.class === 'not_paired');
  assert.equal(c.state, 'not_paired');
});

test('forget wipes the stored pairing', async () => {
  const fake = createFakeRelay();
  const { c, backend } = make(fake);
  await pairOk(fake, c);
  await c.forget();
  assert.equal(backend._map.size, 0);
  assert.equal(c.state, 'not_paired');
});

test('only /me and /snapshot can be asked for: any other path is refused before anything is sent', async () => {
  const fake = createFakeRelay();
  const { c } = make(fake);
  await pairOk(fake, c);
  const before = fake.state.sent.length;
  for (const p of ['/events', '/aiagent/api/me', '/me?x=1', '/me/', '/connect/pair/confirm', '//snapshot']) await assert.rejects(c.get(p), (e) => e.class === 'route');
  assert.equal(fake.state.sent.length, before);
});

test('a browser without X25519 is refused with a clear message and no raw-key fallback', async () => {
  const fake = createFakeRelay();
  const c = createRelayClient({ store: createStore(memoryBackend()), WebSocketImpl: fake.FakeWS, subtle: { generateKey: async () => { throw new Error('no x25519'); } } });
  assert.equal(await c.init(), 'unsupported');
  await assert.rejects(c.pair(fake.link()), (e) => e.class === 'unsupported_browser');
  assert.equal(c.state, 'unsupported');
  assert.equal(fake.state.sent.length, 0);
});

test('a tampered server frame closes the session and the call fails', async () => {
  const fake = createFakeRelay();
  const { c } = make(fake);
  await pairOk(fake, c);
  for (const w of fake.conns) {
    if (w.kind !== 'done' && w.kind !== 'ik') continue;
    const orig = w.onmessage;
    w.onmessage = (ev) => { const b = new Uint8Array(ev.data); b[b.length - 1] ^= 1; orig({ data: b.buffer }); };
  }
  await assert.rejects(c.get('/me'));
  assert.equal(c.state, 'failed'); // the session is closed, nothing says the server revoked
});
