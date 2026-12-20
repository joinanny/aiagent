// A line-JSON RPC around the shipped JS Noise code so a Go test can drive it (internal/relaycrypto/xcheck_js_test.go).
// Test code, never part of the bundle.
import readline from 'node:readline';
import { x25519 } from '@noble/curves/ed25519.js';
import * as noise from '../src/noise.mjs';
import * as relay from '../src/relay.mjs';

const hex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
const unhex = (s) => Uint8Array.from((s || '').match(/../g) || [], (h) => parseInt(h, 16));
const H = new Map();
let nextH = 1;
const put = (o) => { const id = nextH++; H.set(id, o); return id; };
const fixed = (e) => () => unhex(e);
const wrapCS = (send, recv) => ({ seal: (pt, ad) => send.encrypt(ad || new Uint8Array(0), pt), open: (ct, ad) => recv.decrypt(ad || new Uint8Array(0), ct) });

const ops = {
  async initDevice(r) { // product path: relay.createDevice + makeInitiator with a fixed ephemeral
    const dev = relay.createDevice({ staticPrivate: unhex(r.devPriv), serverId: r.serverId, serverPublic: unhex(r.srvPub), serverSigningPublic: unhex(r.srvEd) }, noise.makeInitiator(fixed(r.eph)));
    const st = r.psk ? await dev.startPairing(unhex(r.psk)) : await dev.startReconnect();
    return { h: put({ st, psk: !!r.psk }), message1: hex(st.message1), deviceHash: dev.hash };
  },
  async finishDevice(r) {
    const o = H.get(r.h);
    const out = await o.st.finish(unhex(r.m2));
    if (o.psk) { const s = out.session; return { s: put(s), hash: hex(s.handshakeHash), sas: out.sas, confirm: hex(out.confirmFrame) }; }
    return { s: put(out), hash: hex(out.handshakeHash) };
  },
  async initRaw(r) {
    const i = await noise.makeInitiator(fixed(r.eph))({ prologue: unhex(r.prologue), s: noise.rawStatic(unhex(r.devPriv)), rs: unhex(r.srvPub), psk: r.psk ? unhex(r.psk) : undefined });
    return { h: put(i), message1: hex(i.message1) };
  },
  async finishRaw(r) {
    const o = H.get(r.h);
    const out = await o.finish(unhex(r.m2));
    return { s: put(wrapCS(out.send, out.recv)), hash: hex(out.handshakeHash) };
  },
  async respRead(r) {
    const resp = noise.makeResponder ? null : null; // placeholder, see respRaw
    return resp;
  },
  async seal(r) { return { ct: hex(H.get(r.s).seal(unhex(r.pt), unhex(r.ad))) }; },
  async open(r) { return { pt: hex(H.get(r.s).open(unhex(r.ct), unhex(r.ad))) }; },
  async ephPub(r) { return { pub: hex(x25519.getPublicKey(unhex(r.priv))) }; },
};

// responder lives in test/noise-responder.mjs
import { makeResponder } from '../test/noise-responder.mjs';
ops.respRaw = async (r) => {
  const resp = await makeResponder(fixed(r.eph))({ prologue: unhex(r.prologue), s: noise.rawStatic(unhex(r.srvPriv)), psk: r.psk ? unhex(r.psk) : undefined });
  const rd = await resp.read(unhex(r.m1));
  const w = rd.write();
  return { s: put(wrapCS(w.send, w.recv)), remoteStatic: hex(rd.remoteStatic), message2: hex(w.message2), hash: hex(w.handshakeHash) };
};
// craftM1: an initiator message 1 with an arbitrary static public key and an arbitrary "ss" input, for negative tests.
ops.craftM1 = async (r) => {
  const psk = r.psk ? unhex(r.psk) : undefined;
  const rs = unhex(r.srvPub);
  const ss = noise.start(noise.protocolName(psk), unhex(r.prologue), rs);
  const e = noise.newEphemeral(fixed(r.eph));
  ss.mixHash(e.pub);
  if (psk) ss.mixKey(e.pub);
  ss.mixKey(noise.dhRaw(e.priv, rs));
  const encS = ss.encryptAndHash(unhex(r.staticPub));
  ss.mixKey(unhex(r.ssIkm));
  return { message1: hex(noise.concat(e.pub, encS, ss.encryptAndHash(noise.EMPTY))) };
};

ops.sealMany = async (r) => { const s = H.get(r.s); const o = H.get(r.s); o.n = o.n || 0; for (let i = 0; i < r.n; i++) { s.seal(Uint8Array.of(1), new Uint8Array(0)); o.n++; } return { sealed: o.n }; };
ops.sealed = async (r) => ({ sealed: H.get(r.s).n || 0 });
ops.initDeviceWC = async (r) => { // same as initDevice but the device static key is a NON-EXTRACTABLE WebCrypto X25519 key (the shipped path)
  const pkcs8 = noise.concat(unhex('302e020100300506032b656e04220420'), unhex(r.devPriv));
  const priv = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'X25519' }, false, ['deriveBits']);
  const pub = await crypto.subtle.importKey('raw', x25519.getPublicKey(unhex(r.devPriv)), { name: 'X25519' }, true, []);
  const key = await (await import('../src/webcrypto.mjs')).wrapStaticKey({ privateKey: priv, publicKey: pub });
  const dev = relay.createDevice({ staticKey: key, serverId: r.serverId, serverPublic: unhex(r.srvPub), serverSigningPublic: unhex(r.srvEd) }, noise.makeInitiator(fixed(r.eph)));
  const st = r.psk ? await dev.startPairing(unhex(r.psk)) : await dev.startReconnect();
  return { h: put({ st, psk: !!r.psk }), message1: hex(st.message1), extractable: priv.extractable };
};
const rl = readline.createInterface({ input: process.stdin });
for await (const line of rl) {
  const req = JSON.parse(line);
  let res;
  try { res = await ops[req.op](req); } catch (e) { res = { err: String(e && e.message), cls: e && (e.class || e.name) }; }
  process.stdout.write(JSON.stringify({ id: req.id, ...res }) + '\n');
}
