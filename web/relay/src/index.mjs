// The shipped entry (bundled to relay-client.js): the only thing the page can reach. No test hooks,
// no fixed ephemeral keys, no server role.
import { createRelayClient } from './client.mjs';
import { createStore, browserBackend, dbNameFor } from './store.mjs';
import { parsePairLink, previewPairLink } from './link.mjs';
import { requireX25519 } from './webcrypto.mjs';

globalThis.AiagentRelay = Object.freeze({
  createRelayClient,
  // the key store of ONE signed-in user: its own IndexedDB database
  browserStore: (user) => createStore(browserBackend(globalThis.indexedDB, dbNameFor(user))),
  parsePairLink,
  previewPairLink,
  requireX25519,
});
