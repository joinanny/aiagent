// Candidate W-A: loader and thin JavaScript face of the Go WebAssembly module (main.go).
// SPIKE. The same file runs in Node (tests, benchmarks) and in a browser.
//   load({testRole, wasmBytes, wasmUrl}) -> the candidate object of harness/vectors.mjs
const GLOBAL = '__aiagentRelaySpikeWA';
const isNode = typeof process !== 'undefined' && !!process.versions?.node;

export class RelayError extends Error {
  constructor(cls, message) {
    super(message ?? `relay: ${cls}`);
    this.name = 'RelayError';
    this.class = cls;
  }
}

async function readDist(name) {
  const url = new URL(`./dist/${name}`, import.meta.url);
  if (isNode) {
    const { readFile } = await import('node:fs/promises');
    return readFile(url);
  }
  const res = await fetch(url);
  if (!res.ok) throw new Error(`W-A: cannot fetch ${name}: ${res.status}`);
  return new Uint8Array(await res.arrayBuffer());
}

let goClass;
async function loadGo() {
  if (!goClass) {
    await import('./dist/wasm_exec.js'); // Go's support file: defines globalThis.Go
    goClass = globalThis.Go;
  }
  return goClass;
}

// instantiate starts one Go program and returns its raw function table.
export async function instantiate({ testRole = false, wasmBytes } = {}) {
  const Go = await loadGo();
  const bytes = wasmBytes ?? (await readDist(testRole ? 'relay-test.wasm' : 'relay.wasm'));
  const go = new Go();
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
  go.run(instance); // runs main() until it parks; the promise resolves only if the program exits
  const raw = globalThis[GLOBAL];
  delete globalThis[GLOBAL];
  if (!raw) throw new Error('W-A: the module did not publish its API');
  return { raw, instance };
}

export async function load(opts = {}) {
  const { raw, instance } = await instantiate(opts);
  // call unwraps {err, message} into a thrown RelayError.
  const call = (name, ...args) => {
    const fn = raw[name];
    if (!fn) throw new Error(`W-A: ${name} is not in this build`);
    const out = fn(...args);
    if (out && typeof out === 'object' && typeof out.err === 'string') throw new RelayError(out.err, out.message);
    return out;
  };
  const wrapSession = (v) => ({
    handshakeHash: v.handshakeHash,
    deviceHash: v.deviceHash,
    seal: (pt, ad = null) => call('seal', v.session, pt, ad),
    open: (frame, ad = null) => call('open', v.session, frame, ad),
    sealData: (mux) => call('sealData', v.session, mux),
    openData: (wire) => call('openData', v.session, wire),
    close: () => call('closeSession', v.session),
  });
  const lim = call('limits');
  const constants = Object.freeze({
    ...lim,
    types: Object.freeze({ PAIR_M1: 0x01, PAIR_M2: 0x02, IK_M1: 0x03, IK_M2: 0x04, DATA: 0x10 }),
  });
  return {
    name: 'W-A (Go WASM)',
    constants,
    memoryBytes: () => instance.exports.mem.buffer.byteLength,
    generateKey: () => call('generateKey'),
    publicKey: (priv) => call('publicKey', priv),
    serverId: (x, ed) => call('serverId', x, ed),
    deviceHash: (pub) => call('deviceHash', pub),
    prologue: (id) => call('prologue', id),
    device({ staticPrivate, serverId, serverPublic, serverSigningPublic, testEphemeral = null }) {
      const d = call('newDevice', staticPrivate, serverId, serverPublic, serverSigningPublic, testEphemeral);
      const started = (st, pairing) => ({
        message1: st.message1,
        finish(message2) {
          const v = call('finish', st.handshake, message2);
          return pairing ? { session: wrapSession(v), sas: v.sas, confirmFrame: v.confirmFrame } : wrapSession(v);
        },
      });
      return {
        hash: d.hash,
        publicKey: d.publicKey,
        startPairing: (psk) => started(call('startPairing', d.device, psk), true),
        startReconnect: () => started(call('startReconnect', d.device), false),
      };
    },
    // server: test role only (relay-test.wasm).
    server({ staticPrivate, signingSeed, allow = [], psk, testEphemeral }) {
      // the Go server reads its whole random stream from here: the pairing secret (when pairing), then
      // one ephemeral key (fixed for the vectors, fresh random otherwise)
      const eph = testEphemeral ?? crypto.getRandomValues(new Uint8Array(32));
      const rand = new Uint8Array((psk ? 32 : 0) + 32);
      if (psk) rand.set(psk);
      rand.set(eph, psk ? 32 : 0);
      const s = call('newServer', staticPrivate, signingSeed, rand, ...allow);
      if (psk) call('openPairing', s.server);
      return {
        acceptPairing(message1) {
          const p = call('acceptPairing', s.server, message1);
          return { message2: p.message2, complete: (confirmFrame, sas) => wrapSession(call('completePairing', p.pairing, confirmFrame, sas)) };
        },
        acceptReconnect(message1) {
          const v = call('acceptReconnect', s.server, message1);
          return { message2: v.message2, session: wrapSession(v) };
        },
      };
    },
    mux: {
      decode: (b) => call('muxDecode', b),
      encode: ({ kind, streamId, flags = 0, body = new Uint8Array(0) }) => call('muxEncode', kind, streamId, flags, body),
    },
  };
}
