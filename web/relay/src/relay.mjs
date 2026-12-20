// Candidate W-B: the device side of the relay protocol in JavaScript (ids, handshakes, sessions,
// DATA wire with the header as associated data, stateless mux frame codec). Moved from the W1 spike, see noise.mjs.
// Mirrors internal/relaycrypto (handshake.go, session.go, identity.go) and internal/relaymux/frame.go.
import { sha256 } from '@noble/hashes/sha2.js';
import { initiatorIK, rawStatic, concat, NoiseError, KEY_LEN, TAG_LEN, MAX_MESSAGE } from './noise.mjs';

export { rawStatic };

const enc = new TextEncoder();
const PROLOGUE_BASE = 'aiagent-relay-v1\x00';
const SERVER_ID_LABEL = 'aiagent-server-id-v1\x00';
const SAS_LABEL = 'aiagent-relay-sas-v1\x00';
export const PAIR_CONFIRM_LABEL = 'aiagent-pair-confirm-v1';

export const constants = Object.freeze({
  version: 0x01,
  typeData: 0x10,
  dataAD: Uint8Array.of(0x01, 0x10),
  types: Object.freeze({ PAIR_M1: 0x01, PAIR_M2: 0x02, IK_M1: 0x03, IK_M2: 0x04, DATA: 0x10 }),
  muxHeaderLen: 6,
  maxMuxBody: 65000,
  maxCiphertext: MAX_MESSAGE,
  tagLen: TAG_LEN,
});
export const Kind = Object.freeze({ HEADERS: 1, DATA: 2, WINDOW_UPDATE: 3, CANCEL: 4, ERROR: 5, PING: 6, PONG: 7 });
export const FLAG_END_STREAM = 0x01;
const MAX_WINDOW_UPDATE = 2 ** 31 - 1;

// RelayError carries the shared class label of docs/V6_VECTORS.md in .class.
// .reason (handshake errors only) is the Noise refusal reason: auth, dh, length, payload (see noise.mjs).
export class RelayError extends Error {
  constructor(cls, message, reason) {
    super(message ?? `relay: ${cls}`);
    this.name = 'RelayError';
    this.class = cls;
    if (reason) this.reason = reason;
  }
}
const fail = (cls, message, reason) => {
  throw new RelayError(cls, message, reason);
};

const hex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');

function base32Lower(bytes) {
  const alphabet = 'abcdefghijklmnopqrstuvwxyz234567';
  let out = '';
  let acc = 0;
  let bits = 0;
  for (const b of bytes) {
    acc = (acc << 8) | b;
    bits += 8;
    while (bits >= 5) {
      out += alphabet[(acc >>> (bits - 5)) & 31];
      bits -= 5;
    }
    acc &= (1 << bits) - 1;
  }
  if (bits > 0) out += alphabet[(acc << (5 - bits)) & 31];
  return out;
}

export const serverId = (x25519Pub, ed25519Pub) => base32Lower(sha256(concat(enc.encode(SERVER_ID_LABEL), x25519Pub, ed25519Pub))).slice(0, 26);
export const deviceHash = (x25519Pub) => hex(sha256(x25519Pub));
export const prologue = (id) => enc.encode(PROLOGUE_BASE + id);

// deriveSAS: 6 decimal digits from the handshake hash (the first 8 bytes of SHA-256(label || h), big endian, mod 10^6).
export function deriveSAS(h) {
  const m = sha256(concat(enc.encode(SAS_LABEL), h));
  const n = new DataView(m.buffer, m.byteOffset, 8).getBigUint64(0, false) % 1000000n;
  return n.toString().padStart(6, '0');
}

// Session: one pair of transport CipherStates. Frames must arrive once and in order; any failure
// on open closes the session (fail closed, start a new handshake).
// The lifetime backstop mirrors internal/relaycrypto/session.go (plan 4.5): 2^20 frames per direction, 512 MiB of
// ciphertext in both directions together, 24 h, each a little above the plan so a closing ERROR can be sealed.
// The Go server ends the session first; this is the same bound on the device side.
export const SESSION_LIMITS = Object.freeze({ frames: 2 ** 20 + 16, bytes: 512 * 2 ** 20 + 2 ** 20, ageMs: 24 * 3600e3 + 60e3 });

export class Session {
  #send;
  #recv;
  #closed = false;
  #lim;
  #now;
  #born;
  #sent = 0;
  #received = 0;
  #bytes = 0;
  // limits and now are only changed by a test.
  constructor(send, recv, handshakeHash, devHash, { limits = SESSION_LIMITS, now = Date.now } = {}) {
    this.#lim = limits;
    this.#now = now;
    this.#born = now();
    this.#send = send;
    this.#recv = recv;
    this.handshakeHash = handshakeHash;
    this.deviceHash = devHash;
  }
  get closed() {
    return this.#closed;
  }
  close() {
    this.#closed = true;
    this.#send.wipe();
    this.#recv.wipe();
  }
  // seal encrypts one frame; ad defaults to empty (version 1 frames, the pairing confirmation).
  seal(plaintext, ad = new Uint8Array(0)) {
    if (this.#closed) fail('session_closed');
    if (plaintext.length > MAX_MESSAGE - TAG_LEN) fail('oversize', 'relay: frame larger than 64 KiB');
    this.#spend(plaintext.length + TAG_LEN, '#sent');
    return this.#send.encrypt(ad, plaintext);
  }
  // #spend reserves one frame against the lifetime; past it the session closes and a new handshake is needed.
  #spend(n, dir) {
    const count = dir === '#sent' ? this.#sent : this.#received;
    if (count >= this.#lim.frames || this.#now() - this.#born > this.#lim.ageMs || this.#bytes + n > this.#lim.bytes) {
      this.close();
      fail('session_expired', 'relay: session lifetime reached, reconnect with a fresh handshake');
    }
    this.#bytes += n;
    if (dir === '#sent') this.#sent++;
    else this.#received++;
  }
  open(frame, ad = new Uint8Array(0)) {
    if (this.#closed) fail('session_closed');
    if (frame.length > MAX_MESSAGE) {
      this.close();
      fail('oversize');
    }
    this.#spend(frame.length, '#received');
    try {
      return this.#recv.decrypt(ad, frame);
    } catch {
      this.close();
      fail('auth', 'relay: frame failed authentication (tampered, replayed, reordered or reflected)');
    }
  }
  // sealData wraps one mux frame as a DATA wire message: 01 10 || AEAD(mux, ad = 01 10).
  sealData(muxFrame) {
    return concat(constants.dataAD, this.seal(muxFrame, constants.dataAD));
  }
  // openData is the reference receiver of docs/V6_VECTORS.md: header, size, then the AEAD.
  openData(wire) {
    if (this.#closed) fail('session_closed');
    const reject = (cls) => {
      this.close();
      fail(cls);
    };
    if (wire.length < 2) reject('truncated');
    if (wire[0] !== constants.version || wire[1] !== constants.typeData) reject('header');
    const ct = wire.subarray(2);
    if (ct.length < TAG_LEN) reject('truncated');
    if (ct.length > MAX_MESSAGE) reject('oversize');
    return this.open(ct, wire.subarray(0, 2));
  }
}

// mux: the stateless frame codec (internal/relaymux/frame.go). Streams and flow control are NOT here.
function validateFrame(kind, streamId, flags, body) {
  if (body.length > constants.maxMuxBody) fail('oversize');
  if (!Number.isInteger(kind) || kind < Kind.HEADERS || kind > Kind.PONG) fail('unknown_kind');
  if (!Number.isInteger(flags) || (flags & ~FLAG_END_STREAM) !== 0 || ((flags & FLAG_END_STREAM) !== 0 && kind !== Kind.HEADERS && kind !== Kind.DATA)) fail('bad_flags');
  if (!Number.isInteger(streamId) || streamId < 0 || streamId > 0xffffffff) fail('bad_stream_id');
  const odd = streamId % 2 === 1;
  if (kind === Kind.HEADERS || kind === Kind.DATA || kind === Kind.CANCEL) {
    if (!odd) fail('bad_stream_id');
  } else if (kind === Kind.WINDOW_UPDATE || kind === Kind.ERROR) {
    if (streamId !== 0 && !odd) fail('bad_stream_id');
  } else if (streamId !== 0) fail('bad_stream_id');
  const u32 = () => new DataView(body.buffer, body.byteOffset, 4).getUint32(0, false);
  switch (kind) {
    case Kind.HEADERS:
      if (body.length === 0) fail('bad_length');
      break;
    case Kind.DATA:
      if (body.length === 0 && (flags & FLAG_END_STREAM) === 0) fail('empty_data');
      break;
    case Kind.WINDOW_UPDATE:
      if (body.length !== 4) fail('bad_length');
      if (u32() === 0 || u32() > MAX_WINDOW_UPDATE) fail('bad_value');
      break;
    case Kind.ERROR:
      if (body.length !== 4) fail('bad_length');
      if (u32() < 1 || u32() > 7) fail('bad_value');
      break;
    case Kind.CANCEL:
      if (body.length !== 0) fail('bad_length');
      break;
    default: // PING, PONG
      if (body.length !== 8) fail('bad_length');
  }
}

export const mux = Object.freeze({
  decode(b) {
    if (b.length < constants.muxHeaderLen) fail('truncated');
    if (b.length > constants.muxHeaderLen + constants.maxMuxBody) fail('oversize');
    const f = { kind: b[0], streamId: new DataView(b.buffer, b.byteOffset, b.length).getUint32(1, false), flags: b[5], body: b.subarray(constants.muxHeaderLen) };
    validateFrame(f.kind, f.streamId, f.flags, f.body);
    return f;
  },
  encode({ kind, streamId, flags = 0, body = new Uint8Array(0) }) {
    validateFrame(kind, streamId, flags, body);
    const out = new Uint8Array(constants.muxHeaderLen + body.length);
    out[0] = kind;
    new DataView(out.buffer).setUint32(1, streamId, false);
    out[5] = flags;
    out.set(body, constants.muxHeaderLen);
    return out;
  },
});

const isKey = (k) => k instanceof Uint8Array && k.length === KEY_LEN;

// createDevice pins the server identity from the pairing link. `static` is either
// {staticPrivate: 32 bytes} or {staticKey: {publicKey, dh}} (a WebCrypto non-extractable key, see
// webcrypto.mjs). The serverId must be derived from BOTH server public keys.
// `initiator` is for tests only (see makeInitiator in noise.mjs); the shipped entry never passes it.
export function createDevice({ staticPrivate, staticKey, serverId: id, serverPublic, serverSigningPublic }, initiator = initiatorIK) {
  const s = staticKey ?? rawStatic(staticPrivate);
  if (!isKey(serverPublic) || !isKey(serverSigningPublic) || !isKey(s.publicKey)) fail('bad_key', 'relay: keys must be 32 bytes');
  if (serverId(serverPublic, serverSigningPublic) !== id) fail('server_id_mismatch', 'relay: serverId does not match the server public keys');
  const hash = deviceHash(s.publicKey);
  const begin = async (psk) => {
    const hs = await initiator({ prologue: prologue(id), s, rs: serverPublic, psk });
    const finish = async (message2) => {
      try {
        const r = await hs.finish(message2);
        return new Session(r.send, r.recv, r.handshakeHash, hash);
      } catch (e) {
        if (e instanceof NoiseError) fail('handshake', 'relay: handshake failed', e.reason);
        throw e;
      }
    };
    return { message1: hs.message1, finish };
  };
  return {
    hash,
    publicKey: s.publicKey,
    // startPairing writes IKpsk2 message 1 with the secret from the pairing link. finish returns the
    // session, the 6-digit code to show the owner and the key-confirmation frame to send first.
    async startPairing(secret) {
      if (!isKey(secret)) fail('bad_key', 'relay: pairing secret must be 32 bytes');
      const hs = await begin(secret);
      return {
        message1: hs.message1,
        async finish(message2) {
          const session = await hs.finish(message2);
          return { session, sas: deriveSAS(session.handshakeHash), confirmFrame: session.seal(enc.encode(PAIR_CONFIRM_LABEL)) };
        },
      };
    },
    // startReconnect writes IK message 1 (no payload).
    startReconnect: () => begin(undefined),
  };
}
