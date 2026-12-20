// The V2 harness adapter for the shipped JS client (src/) with the test-only server role.
import { x25519 } from '@noble/curves/ed25519.js';
import { makeInitiator } from '../src/noise.mjs';
import * as relay from '../src/relay.mjs';
import { createTestServer } from './testserver.mjs';
import { wrapStaticKey } from '../src/webcrypto.mjs';

export async function load() {
  return {
    name: 'web/relay (noble + JS Noise)',
    constants: relay.constants,
    publicKey: (priv) => x25519.getPublicKey(priv),
    serverId: relay.serverId,
    deviceHash: relay.deviceHash,
    prologue: relay.prologue,
    // a fixed ephemeral key is replayed through makeInitiator: the shipped entry cannot do that
    device: ({ testEphemeral, ...o }) =>
      relay.createDevice(o, makeInitiator(() => (testEphemeral ? testEphemeral.slice() : x25519.utils.randomSecretKey()))),
    // the same device with its static key held by WebCrypto as a non-extractable X25519 CryptoKey (the shipped path),
    // made from the vector's private key (PKCS#8 wrapper of the raw 32 bytes)
    deviceWebCrypto: async ({ testEphemeral, staticPrivate, ...o }) => {
      const pkcs8 = new Uint8Array([0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20, ...staticPrivate]);
      const privateKey = await crypto.subtle.importKey('pkcs8', pkcs8, { name: 'X25519' }, false, ['deriveBits']);
      const publicKey = await crypto.subtle.importKey('raw', x25519.getPublicKey(staticPrivate), { name: 'X25519' }, true, []);
      const staticKey = await wrapStaticKey({ privateKey, publicKey });
      const dev = relay.createDevice({ ...o, staticKey }, makeInitiator(() => (testEphemeral ? testEphemeral.slice() : x25519.utils.randomSecretKey())));
      return { ...dev, staticExtractable: privateKey.extractable };
    },
    server: (o) => createTestServer(o),
    mux: relay.mux,
  };
}
