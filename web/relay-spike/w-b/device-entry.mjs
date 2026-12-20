// What a web client would ship from W-B: the device side only (no test server). Bundled by bench/size.mjs.
export { createDevice, mux, Session, constants, deviceHash, serverId, RelayError } from './relay.mjs';
export { generateStaticKey, wrapStaticKey, requireX25519, UnsupportedBrowser } from './webcrypto.mjs';
