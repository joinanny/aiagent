// TEST ROLE ONLY: the server end of the handshakes in JavaScript, so the vectors (which need both
// ends) can be replayed against candidate W-B without Go. The web client never ships this file.
import { rawStatic, NoiseError } from '../src/noise.mjs';
import { makeResponder } from './noise-responder.mjs';
import { Session, RelayError, deviceHash, deriveSAS, prologue, PAIR_CONFIRM_LABEL } from '../src/relay.mjs';

import { x25519 } from '@noble/curves/ed25519.js';
const same = (a, b) => a.length === b.length && a.every((x, i) => x === b[i]);

export function createTestServer({ staticPrivate, serverId, allow = [], psk, testEphemeral }) {
  const s = rawStatic(staticPrivate);
  const accept = async (message1, secret) => {
    try {
      const hs = await makeResponder(() => (testEphemeral ? testEphemeral.slice() : x25519.utils.randomSecretKey()))({ prologue: prologue(serverId), s, psk: secret });
      const r = await hs.read(message1);
      return { remoteStatic: r.remoteStatic, ...r.write() };
    } catch (e) {
      if (e instanceof NoiseError) throw new RelayError('handshake', undefined, e.reason);
      throw e;
    }
  };
  let window = psk;
  return {
    async acceptPairing(message1) {
      const secret = window;
      window = undefined; // consumed by this call, win or lose
      if (!secret) throw new RelayError('no_pairing');
      const r = await accept(message1, secret);
      const session = new Session(r.send, r.recv, r.handshakeHash, deviceHash(r.remoteStatic));
      return {
        message2: r.message2,
        remoteStatic: r.remoteStatic,
        async complete(confirmFrame, sas) {
          const pt = session.open(confirmFrame);
          if (new TextDecoder().decode(pt) !== PAIR_CONFIRM_LABEL) throw new RelayError('handshake');
          if (deriveSAS(session.handshakeHash) !== sas) throw new RelayError('sas_mismatch');
          return session;
        },
      };
    },
    async acceptReconnect(message1) {
      const r = await accept(message1, undefined);
      if (!(typeof allow === 'function' ? allow(r.remoteStatic) : allow.some((pub) => same(pub, r.remoteStatic)))) throw new RelayError('not_allowed');
      return { message2: r.message2, session: new Session(r.send, r.recv, r.handshakeHash, deviceHash(r.remoteStatic)) };
    },
  };
}
