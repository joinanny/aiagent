// The two candidates against each other with fresh random keys (not the fixed vector keys), and W-B with
// its static key held as a non-extractable WebCrypto CryptoKey.
import test from 'node:test';
import assert from 'node:assert/strict';
import { x25519 } from '@noble/curves/ed25519.js';
import * as wa from '../w-a/relay.mjs';
import * as wbc from '../w-b/candidate.mjs';
import { createDevice, serverId, mux } from '../w-b/relay.mjs';
import { generateStaticKey } from '../w-b/webcrypto.mjs';

const A = await wa.load({ testRole: true });
const B = await wbc.load();
const rnd = () => x25519.utils.randomSecretKey();

async function serverKeys() {
  const priv = rnd();
  const seed = rnd();
  const ed = (await import('@noble/curves/ed25519.js')).ed25519.getPublicKey(seed);
  const pub = x25519.getPublicKey(priv);
  return { priv, seed, pub, ed, id: serverId(pub, ed) };
}

async function roundTrip(devCand, srvCand, { devicePriv, staticKey } = {}) {
  const s = await serverKeys();
  const dPriv = devicePriv ?? rnd();
  const dPub = staticKey ? staticKey.publicKey : x25519.getPublicKey(dPriv);
  const srv = await srvCand.server({ staticPrivate: s.priv, signingSeed: s.seed, serverId: s.id, allow: [dPub] });
  const pin = { serverId: s.id, serverPublic: s.pub, serverSigningPublic: s.ed };
  const dev = staticKey ? createDevice({ staticKey, ...pin }) : await devCand.device({ staticPrivate: dPriv, ...pin });
  const st = await dev.startReconnect();
  const acc = await srv.acceptReconnect(st.message1);
  const sess = await st.finish(acc.message2);
  const body = new TextEncoder().encode('{"method":"GET","path":"/me"}');
  const f = await mux.encode({ kind: 1, streamId: 1, flags: 1, body });
  assert.deepEqual(await acc.session.openData(await sess.sealData(f)), f);
  assert.deepEqual(await sess.openData(await acc.session.sealData(f)), f);
  assert.equal(sess.handshakeHash.length, 32);
  assert.deepEqual(sess.handshakeHash, acc.session.handshakeHash);
  return st.message1;
}

test('a W-B device completes IK with the W-A (Go) server and exchanges DATA both ways', () => roundTrip(B, A));
test('a W-A (Go) device completes IK with the W-B server and exchanges DATA both ways', () => roundTrip(A, B));
test('a W-B device whose static key is a non-extractable WebCrypto key completes IK with the Go server', async () => {
  const k = await generateStaticKey();
  assert.equal(k.pair.privateKey.extractable, false);
  await assert.rejects(crypto.subtle.exportKey('pkcs8', k.pair.privateKey));
  await roundTrip(B, A, { staticKey: k });
});
test('two real handshakes of one device never repeat the ephemeral key (no test ephemeral given)', async () => {
  const s = await serverKeys();
  for (const c of [A, B]) {
    const d = await c.device({ staticPrivate: rnd(), serverId: s.id, serverPublic: s.pub, serverSigningPublic: s.ed });
    const m1 = (await d.startReconnect()).message1;
    const m2 = (await d.startReconnect()).message1;
    assert.notDeepEqual(m1.slice(0, 32), m2.slice(0, 32), c.name);
  }
});
test('a W-B session refuses everything after a failed frame (fail closed)', async () => {
  const s = await serverKeys();
  const dPriv = rnd();
  const srv = await B.server({ staticPrivate: s.priv, serverId: s.id, allow: [x25519.getPublicKey(dPriv)] });
  const d = await B.device({ staticPrivate: dPriv, serverId: s.id, serverPublic: s.pub, serverSigningPublic: s.ed });
  const st = await d.startReconnect();
  const acc = await srv.acceptReconnect(st.message1);
  const sess = await st.finish(acc.message2);
  const w = await sess.sealData(await mux.encode({ kind: 6, streamId: 0, flags: 0, body: new Uint8Array(8) }));
  const bad = w.slice();
  bad[bad.length - 1] ^= 1;
  assert.throws(() => acc.session.openData(bad), { class: 'auth' });
  assert.throws(() => acc.session.openData(w), { class: 'session_closed' });
  assert.throws(() => acc.session.sealData(new Uint8Array(8)), { class: 'session_closed' });
});
test('a device refuses a pairing link whose serverId does not match both keys (both candidates)', async () => {
  const s = await serverKeys();
  const other = await serverKeys();
  for (const c of [A, B]) {
    await assert.rejects(async () => c.device({ staticPrivate: rnd(), serverId: other.id, serverPublic: s.pub, serverSigningPublic: s.ed }), { class: 'server_id_mismatch' });
  }
});
