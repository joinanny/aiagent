// Key storage. The device static key is a NON-EXTRACTABLE X25519 CryptoKey kept in IndexedDB as is (it can
// be used, not copied out). The minted token and the server pins are encrypted with a non-extractable
// AES-GCM key before they are written; the encryption is bound (AAD) to the device key's hash. Honest limit:
// the AES-GCM key sits in the same origin storage, so this protects against a copied record or a raw dump of the
// database file, NOT against script running in the page (docs/V6_RELAY_PHASE1.md 5.2). Nothing is ever
// put in page-level storage, a cookie or the URL.
//
// One pairing is ONE record under one key, written with one put: the wrap key, the device key pair and the
// encrypted secrets are never split over several writes, so a failed write leaves the old pairing whole and two
// tabs saving at once leave one whole pairing (the last write), never a device key from one tab with a token
// from the other. The database is per signed-in user (dbNameFor).
import { RelayError } from './relay.mjs';

const LABEL = 'aiagent-relay-test-secrets-v1';
const KEY = 'pairing';
const GCM = { name: 'AES-GCM', length: 256 };

// browserBackend is IndexedDB: one database, one object store, values stored by structured clone.
// dbNameFor names the IndexedDB database of one signed-in user, so two accounts in one browser profile never
// share a pairing.
export function dbNameFor(user) {
  if (typeof user !== 'string' || !user) throw new RelayError('storage', 'relay: no signed-in user for the key store');
  return 'aiagent-relay-test:' + encodeURIComponent(user);
}

export function browserBackend(idb = globalThis.indexedDB, name = 'aiagent-relay-test') {
  const open = () =>
    new Promise((res, rej) => {
      const r = idb.open(name, 1);
      r.onupgradeneeded = () => r.result.createObjectStore('kv');
      r.onsuccess = () => res(r.result);
      r.onerror = () => rej(new RelayError('storage', 'relay: browser storage is not available'));
      r.onblocked = () => rej(new RelayError('storage', 'relay: browser storage is blocked'));
    });
  const tx = async (mode, fn) => {
    const db = await open();
    try {
      return await new Promise((res, rej) => {
        const t = db.transaction('kv', mode);
        const out = fn(t.objectStore('kv'));
        t.oncomplete = () => res(out.result);
        t.onerror = t.onabort = () => rej(new RelayError('storage', 'relay: browser storage failed'));
      });
    } finally {
      db.close();
    }
  };
  return {
    get: (k) => tx('readonly', (s) => s.get(k)),
    put: (k, v) => tx('readwrite', (s) => s.put(v, k)),
    del: (k) => tx('readwrite', (s) => s.delete(k)),
    clear: () => tx('readwrite', (s) => s.clear()),
  };
}

// memoryBackend is for tests (it stores CryptoKey objects by reference, as a structured clone would).
export function memoryBackend() {
  const m = new Map();
  return { get: async (k) => m.get(k), put: async (k, v) => void m.set(k, v), del: async (k) => void m.delete(k), clear: async () => m.clear(), _map: m };
}

const hexOf = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
// fromHex is strict: an odd length or a non-hex character is an error, never silently read as zeros.
export function fromHex(s) {
  if (typeof s !== 'string' || s.length % 2 || /[^0-9a-f]/.test(s)) throw new RelayError('storage', 'relay: stored record is not valid hex');
  return Uint8Array.from(s.match(/../g) || [], (h) => parseInt(h, 16));
}

export function createStore(backend, subtle = globalThis.crypto.subtle) {
  const aad = async (pub) => new TextEncoder().encode(LABEL + '\0' + hexOf(new Uint8Array(await subtle.digest('SHA-256', await subtle.exportKey('raw', pub)))));
  return {
    // save writes the whole pairing as one record with one put.
    async save({ pair, token, deviceId, serverId, serverPublic, serverSigningPublic, relayUrl }) {
      const wrap = await subtle.generateKey(GCM, false, ['encrypt', 'decrypt']); // non-extractable
      const iv = crypto.getRandomValues(new Uint8Array(12));
      const plain = new TextEncoder().encode(JSON.stringify({ token, deviceId, serverId, serverPublic: hexOf(serverPublic), serverSigningPublic: hexOf(serverSigningPublic), relayUrl }));
      const ct = new Uint8Array(await subtle.encrypt({ name: 'AES-GCM', iv, additionalData: await aad(pair.publicKey) }, wrap, plain));
      plain.fill(0);
      await backend.put(KEY, { v: 1, wrap, device: { privateKey: pair.privateKey, publicKey: pair.publicKey }, iv, ct });
    },
    // load returns null when nothing is paired. A record that does not decrypt, is not bound to its device key,
    // or holds invalid hex is treated as wiped, never as a half-working pairing.
    async load() {
      const rec = await backend.get(KEY);
      if (!rec || rec.v !== 1 || !rec.wrap || !rec.device || !rec.iv || !rec.ct) return null;
      try {
        const plain = await subtle.decrypt({ name: 'AES-GCM', iv: rec.iv, additionalData: await aad(rec.device.publicKey) }, rec.wrap, rec.ct);
        const o = JSON.parse(new TextDecoder().decode(plain));
        return { pair: rec.device, token: o.token, deviceId: o.deviceId, serverId: o.serverId, serverPublic: fromHex(o.serverPublic), serverSigningPublic: fromHex(o.serverSigningPublic), relayUrl: o.relayUrl };
      } catch {
        return null;
      }
    },
    async wipe() {
      await backend.clear();
    },
  };
}
