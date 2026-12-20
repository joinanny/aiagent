// A non-extractable WebCrypto static key refuses every low-order public key (the handshake maps that to a
// handshake error), so a hostile m2 cannot give the device a zero or weak shared secret.
import test from 'node:test';
import assert from 'node:assert/strict';
import { generateStaticKey } from '../src/webcrypto.mjs';

const low = { zero: '00'.repeat(32), one: '01' + '00'.repeat(31), pm1: 'ecff' + 'ff'.repeat(29) + '7f', o8a: 'e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800', o8b: '5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157' };
test('WebCrypto X25519 refuses low-order points', async () => {
  const k = await generateStaticKey();
  for (const [n, h] of Object.entries(low)) {
    await assert.rejects(k.dh(Uint8Array.from(h.match(/../g), (x) => parseInt(x, 16))), undefined, n);
  }
});
