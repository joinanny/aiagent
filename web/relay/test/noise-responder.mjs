// TEST ROLE ONLY: the server side of Noise IK / IKpsk2, so the vectors (which need both ends) can be replayed
// without Go. It is imported by test code only and is never part of the shipped bundle (a test checks that).
import { KEY_LEN, TAG_LEN, EMPTY, NoiseError, concat, wipe, rejectZero, dhRaw, sdh, SymmetricState, checkKey, newEphemeral, start, protocolName, M1_LEN } from '../src/noise.mjs';

// responderIK is the server side. The web client never runs it; it exists so the vectors (which
// need both ends) and the candidate's own tests can be replayed without Go. Tree-shaken out of a
// device bundle.
//   s: {publicKey, dh}; psk as above. read(message1) -> {remoteStatic, write() -> {message2, send, recv, handshakeHash}}
export function makeResponder(randomSecretKey) {
  return async function responderIK({ prologue, s, psk }) {
  checkKey('static public key', s.publicKey);
  if (psk !== undefined) checkKey('psk', psk);
  const ss = start(protocolName(psk), prologue, s.publicKey);
  const read = async (message1) => {
    if (!(message1 instanceof Uint8Array) || message1.length < M1_LEN) throw new NoiseError('noise: message 1 is too short', 'length');
    const re = message1.slice(0, KEY_LEN);
    ss.mixHash(re);
    if (psk) ss.mixKey(re);
    ss.mixKey(await sdh(s, re));
    const rs = ss.decryptAndHash(message1.subarray(KEY_LEN, KEY_LEN + KEY_LEN + TAG_LEN));
    ss.mixKey(await sdh(s, rs));
    const payload = ss.decryptAndHash(message1.subarray(KEY_LEN + KEY_LEN + TAG_LEN));
    if (payload.length !== 0) throw new NoiseError('noise: handshake payload not empty', 'payload');
    const write = () => {
      const e = newEphemeral(randomSecretKey);
      ss.mixHash(e.pub);
      if (psk) ss.mixKey(e.pub);
      ss.mixKey(dhRaw(e.priv, re));
      ss.mixKey(dhRaw(e.priv, rs));
      if (psk) ss.mixKeyAndHash(psk);
      const message2 = concat(e.pub, ss.encryptAndHash(EMPTY));
      const [c1, c2] = ss.split();
      wipe(e.priv);
      return { message2, send: c2, recv: c1, handshakeHash: ss.h.slice() };
    };
    return { remoteStatic: rs, write };
  };
  return { read };
}
}
