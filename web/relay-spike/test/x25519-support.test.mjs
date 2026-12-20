// Owner decision (ADR 0004): a browser without X25519 in WebCrypto is refused with a clear message;
// there is no raw-key fallback.
import test from 'node:test';
import assert from 'node:assert/strict';
import { requireX25519 } from '../w-b/webcrypto.mjs';

test('a WebCrypto with X25519 is accepted', async () => {
  await requireX25519(globalThis.crypto.subtle);
});
test('a WebCrypto without X25519 is refused with class unsupported_browser and a clear message', async () => {
  const noX25519 = { generateKey: async () => { throw new DOMException('Unrecognized name', 'NotSupportedError'); } };
  await assert.rejects(requireX25519(noX25519), (e) => e.class === 'unsupported_browser' && /X25519/.test(e.message) && /not supported/.test(e.message));
});
test('a page with no WebCrypto at all is refused the same way', async () => {
  await assert.rejects(requireX25519(null), { class: 'unsupported_browser' });
});
