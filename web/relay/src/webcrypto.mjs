// A device static key held by WebCrypto as a NON-EXTRACTABLE X25519 CryptoKey. Noise only needs two
// DH results from the static key (ss and se), and deriveBits gives exactly that, so the private
// scalar never becomes bytes in JavaScript. A script running in the page can still USE the key
// while it runs (it cannot copy it out). The CryptoKey object can be stored in IndexedDB as is.
// Needs X25519 in WebCrypto: checked here in Node and in headless Chrome only.
const ALG = { name: 'X25519' };

// UnsupportedBrowser is thrown when WebCrypto cannot hold a non-extractable X25519 key. Owner decision
// (docs/adr/0004): such a browser is refused, there is no raw-key fallback.
export class UnsupportedBrowser extends Error {
  constructor() {
    super('This browser is not supported for the relay: it has no X25519 in WebCrypto, which is needed to keep the device key non-extractable. Use a current version of a supported browser.');
    this.name = 'UnsupportedBrowser';
    this.class = 'unsupported_browser';
  }
}

// requireX25519 resolves when subtle can make a non-extractable X25519 key, and throws UnsupportedBrowser
// otherwise. Call it before showing any relay pairing UI.
export async function requireX25519(subtle = globalThis.crypto?.subtle) {
  try {
    if (!subtle) throw new Error('no WebCrypto');
    const k = await subtle.generateKey(ALG, false, ['deriveBits']);
    if (!k?.privateKey || k.privateKey.extractable !== false) throw new Error('key is extractable');
  } catch {
    throw new UnsupportedBrowser();
  }
}

export async function generateStaticKey(subtle = globalThis.crypto.subtle) {
  const pair = await subtle.generateKey(ALG, false, ['deriveBits']); // extractable: false
  return wrapStaticKey(pair, subtle);
}

// wrapStaticKey turns a {privateKey, publicKey} CryptoKeyPair (for example read back from IndexedDB)
// into the {publicKey, dh} interface of noise.mjs.
export async function wrapStaticKey(pair, subtle = globalThis.crypto.subtle) {
  const publicKey = new Uint8Array(await subtle.exportKey('raw', pair.publicKey));
  return {
    publicKey,
    pair,
    async dh(peerPublic) {
      const peer = await subtle.importKey('raw', peerPublic, ALG, false, []);
      return new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: peer }, pair.privateKey, 256));
    },
  };
}
