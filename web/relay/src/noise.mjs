// Candidate W-B: the Noise IK / IKpsk2 state machine for the cipher suite 25519_ChaChaPoly_SHA256.
//
// W2: moved from the W1 spike (docs/adr/0004). A hand-written Noise state machine, the exception to the
// rule in docs/V6_RELAY_PHASE1.md section 5, granted by the owner. AI-assisted work, NOT an independent
// cryptographic audit. The shipped device API cannot take a fixed ephemeral key: only makeInitiator() can
// (test entry point), and the shipped bundle never calls it with anything but the system random source.
//
// Written from the Noise specification, revision 34 (sections 5.1 to 5.3, 7.5, 9.3, 9.4). Nothing here
// is a primitive: X25519, ChaCha20-Poly1305, SHA-256 and HKDF come from the noble packages.
// Only the one pattern the relay uses exists (IK, optional psk at position 2); there is no
// pattern parser, no fallback and no negotiation.
//
//   IK:  <- s
//        -> e, es, s, ss
//        <- e, ee, se          (IKpsk2: "<- e, ee, se, psk")
import { x25519 } from '@noble/curves/ed25519.js';
import { chacha20poly1305 } from '@noble/ciphers/chacha.js';
import { sha256 } from '@noble/hashes/sha2.js';
import { extract, expand } from '@noble/hashes/hkdf.js';

export const KEY_LEN = 32;
export const TAG_LEN = 16;
export const MAX_MESSAGE = 65535;
export const EMPTY = new Uint8Array(0);
// A nonce is a 64-bit counter. JavaScript numbers are exact up to 2^53; a session ends long before
// (2^20 frames, plan 4.5), so the cipher simply refuses to go past 2^48.
const MAX_NONCE = 2 ** 48;

// NoiseError carries the reason of a refusal (docs/V6_VECTORS.md, handshake faults): 'auth' (an AEAD tag did
// not verify), 'dh' (a low-order or otherwise bad Diffie-Hellman input), 'length' (a message shorter than the
// handshake allows), 'payload' (a handshake message carrying data), 'limit' (nonce space used up).
export class NoiseError extends Error {
  constructor(message, reason = 'auth') {
    super(message);
    this.name = 'NoiseError';
    this.reason = reason;
  }
}

export function concat(...parts) {
  let n = 0;
  for (const p of parts) n += p.length;
  const out = new Uint8Array(n);
  let o = 0;
  for (const p of parts) {
    out.set(p, o);
    o += p.length;
  }
  return out;
}

export function wipe(...arrays) {
  for (const a of arrays) if (a) a.fill(0);
}

// rejectZero refuses an all-zero DH output (a low-order public key). noble throws on every low-order point and
// so does WebCrypto (OperationError, checked by test/webcrypto-low.test.mjs); this check stays as defence in
// depth for a later library or engine that does not. Removing it changes no test today (equivalent mutant).
export function rejectZero(shared) {
  let acc = 0;
  for (let i = 0; i < shared.length; i++) acc |= shared[i];
  if (shared.length !== KEY_LEN || acc === 0) throw new NoiseError('noise: bad DH output', 'dh');
  return shared;
}

export function dhRaw(priv, pub) {
  let out;
  try {
    out = x25519.getSharedSecret(priv, pub);
  } catch {
    throw new NoiseError('noise: bad DH output', 'dh');
  }
  return rejectZero(out);
}

// sdh runs the static key's DH (raw or WebCrypto) and turns any engine error (WebCrypto throws an OperationError
// DOMException for a low-order point) into a NoiseError with reason 'dh'.
export async function sdh(s, peer) {
  try {
    return rejectZero(await s.dh(peer));
  } catch (e) {
    if (e instanceof NoiseError) throw e;
    throw new NoiseError('noise: bad DH output', 'dh');
  }
}

// rawStatic wraps a raw private key as the static-key interface the handshake uses:
// {publicKey, dh(peerPublic) -> shared}. A WebCrypto non-extractable key implements the same
// interface with an async dh (see webcrypto.mjs).
export function rawStatic(priv) {
  if (!(priv instanceof Uint8Array) || priv.length !== KEY_LEN) throw new NoiseError('noise: static key must be 32 bytes');
  const copy = priv.slice();
  return { publicKey: x25519.getPublicKey(copy), dh: (peer) => dhRaw(copy, peer) };
}

// hkdf is the Noise HKDF(chaining_key, input_key_material, num_outputs): HKDF-SHA256 with the
// chaining key as salt and empty info, cut into 32-byte outputs.
function hkdf(ck, ikm, n) {
  const prk = extract(sha256, ikm, ck);
  const okm = expand(sha256, prk, undefined, KEY_LEN * n);
  const out = [];
  for (let i = 0; i < n; i++) out.push(okm.slice(i * KEY_LEN, (i + 1) * KEY_LEN));
  wipe(prk, okm);
  return out;
}

// CipherState: a key and a counter nonce (section 5.1). ChaChaPoly nonce = 4 zero bytes then the
// counter as 64-bit little endian.
export class CipherState {
  #k;
  #n = 0;
  #limit;
  // limit is only lowered by a test (the real one, 2^48, cannot be reached in a test).
  constructor(k, limit = MAX_NONCE) {
    this.#k = k;
    this.#limit = limit;
  }
  #nonce() {
    if (this.#n >= this.#limit) throw new NoiseError('noise: nonce limit reached', 'limit');
    const nonce = new Uint8Array(12);
    new DataView(nonce.buffer).setBigUint64(4, BigInt(this.#n), true);
    return nonce;
  }
  encrypt(ad, plaintext) {
    const out = chacha20poly1305(this.#k, this.#nonce(), ad).encrypt(plaintext);
    this.#n++;
    return out;
  }
  // decrypt throws on an authentication failure and leaves the counter where it was.
  decrypt(ad, ciphertext) {
    if (ciphertext.length < TAG_LEN) throw new NoiseError('noise: ciphertext shorter than the tag', 'length');
    const nonce = this.#nonce(); // the limit is refused as such, not relabelled as an authentication failure
    let out;
    try {
      out = chacha20poly1305(this.#k, nonce, ad).decrypt(ciphertext);
    } catch {
      throw new NoiseError('noise: authentication failed', 'auth');
    }
    this.#n++;
    return out;
  }
  wipe() {
    wipe(this.#k);
  }
}

// SymmetricState (section 5.2).
export class SymmetricState {
  constructor(protocolName) {
    const name = new TextEncoder().encode(protocolName);
    if (name.length <= 32) {
      this.h = new Uint8Array(32);
      this.h.set(name);
    } else {
      this.h = sha256(name);
    }
    this.ck = this.h.slice();
    this.cs = null;
  }
  mixHash(data) {
    this.h = sha256(concat(this.h, data));
  }
  mixKey(ikm) {
    const [ck, k] = hkdf(this.ck, ikm, 2);
    wipe(this.ck);
    this.cs?.wipe();
    this.ck = ck;
    this.cs = new CipherState(k);
  }
  mixKeyAndHash(ikm) {
    const [ck, tempH, k] = hkdf(this.ck, ikm, 3);
    wipe(this.ck);
    this.cs?.wipe();
    this.ck = ck;
    this.mixHash(tempH);
    this.cs = new CipherState(k);
  }
  encryptAndHash(plaintext) {
    const c = this.cs ? this.cs.encrypt(this.h, plaintext) : plaintext.slice();
    this.mixHash(c);
    return c;
  }
  decryptAndHash(ciphertext) {
    const p = this.cs ? this.cs.decrypt(this.h, ciphertext) : ciphertext.slice();
    this.mixHash(ciphertext);
    return p;
  }
  split() {
    const [k1, k2] = hkdf(this.ck, EMPTY, 2);
    wipe(this.ck);
    this.cs?.wipe();
    return [new CipherState(k1), new CipherState(k2)];
  }
}

export function checkKey(what, k) {
  if (!(k instanceof Uint8Array) || k.length !== KEY_LEN) throw new NoiseError(`noise: ${what} must be 32 bytes`, 'length');
}

export function newEphemeral(randomSecretKey) {
  const priv = randomSecretKey();
  checkKey('ephemeral key', priv);
  return { priv, pub: x25519.getPublicKey(priv) };
}

const systemRandom = () => x25519.utils.randomSecretKey();

export function start(name, prologue, responderStaticPublic) {
  const ss = new SymmetricState(name);
  ss.mixHash(prologue);
  ss.mixHash(responderStaticPublic); // pre-message "<- s"
  return ss;
}

export const protocolName = (psk) => (psk ? 'Noise_IKpsk2_25519_ChaChaPoly_SHA256' : 'Noise_IK_25519_ChaChaPoly_SHA256');

// M1_LEN and M2_LEN are the only message sizes accepted: the relay's handshakes carry no payload.
export const M1_LEN = KEY_LEN + (KEY_LEN + TAG_LEN) + TAG_LEN; // e, encrypted s, encrypted empty payload
export const M2_LEN = KEY_LEN + TAG_LEN; // e, encrypted empty payload

// initiatorIK runs the device side. It returns message 1 and a one-shot read of message 2.
//   s: {publicKey, dh}; rs: the server's static public key; psk: 32 bytes for IKpsk2, else undefined.
// finish(message2) -> {send, recv, handshakeHash}: send is the initiator-to-responder CipherState.
export const initiatorIK = makeInitiator(systemRandom);

// makeInitiator builds initiatorIK over a given source of ephemeral private keys. Only a test passes
// anything but the system random source: a repeated ephemeral key breaks the handshake's security.
export function makeInitiator(randomSecretKey) {
  return async function initiatorIK({ prologue, s, rs, psk }) {
  checkKey('server static key', rs);
  checkKey('static public key', s.publicKey);
  if (psk !== undefined) checkKey('psk', psk);
  const ss = start(protocolName(psk), prologue, rs);
  const e = newEphemeral(randomSecretKey);
  // -> e, es, s, ss
  ss.mixHash(e.pub);
  if (psk) ss.mixKey(e.pub);
  ss.mixKey(dhRaw(e.priv, rs));
  const encS = ss.encryptAndHash(s.publicKey);
  ss.mixKey(await sdh(s, rs));
  const message1 = concat(e.pub, encS, ss.encryptAndHash(EMPTY));
  let used = false;
  const finish = async (message2) => {
    if (used) throw new NoiseError('noise: handshake already finished');
    used = true;
    try {
      // shorter than the minimum is a length fault; anything longer carries bytes after the ephemeral key and the
      // empty payload's tag, which fail authentication or, if valid, are a payload (refused below)
      if (!(message2 instanceof Uint8Array) || message2.length < M2_LEN) throw new NoiseError('noise: message 2 is too short', 'length');
      // <- e, ee, se [, psk]
      const re = message2.slice(0, KEY_LEN);
      ss.mixHash(re);
      if (psk) ss.mixKey(re);
      ss.mixKey(dhRaw(e.priv, re));
      ss.mixKey(await sdh(s, re));
      if (psk) ss.mixKeyAndHash(psk);
      const payload = ss.decryptAndHash(message2.subarray(KEY_LEN));
      if (payload.length !== 0) throw new NoiseError('noise: handshake payload not empty', 'payload');
      const [c1, c2] = ss.split();
      return { send: c1, recv: c2, handshakeHash: ss.h.slice() };
    } finally {
      wipe(e.priv);
    }
  };
  return { message1, finish };
}
}
