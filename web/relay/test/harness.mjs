// V6 relay slice V2: replay internal/relaycrypto/testdata/vectors.json against a web candidate.
//
// A candidate is an object with the shape documented in harness/CANDIDATE below (w-a/relay.mjs and
// w-b/candidate.mjs build one). The runner compares every byte and never stops at the first
// difference: each vector gives one result {id, ok, detail}, so a failing run names every vector
// that differs. Passing is evidence of interoperability, not of security.
//
// Candidate shape (all byte values are Uint8Array, all methods may be async):
//   name
//   constants            {version, typeData, dataAD, types{..}, muxHeaderLen, maxMuxBody, maxCiphertext, tagLen}
//   publicKey(priv)      X25519 public key
//   serverId(x, ed)      26-char id;  deviceHash(pub) 64 hex;  prologue(serverId) bytes
//   device({staticPrivate, serverId, serverPublic, serverSigningPublic, testEphemeral})
//       -> {hash, startPairing(psk) -> {message1, finish(m2) -> {session, sas, confirmFrame}},
//                 startReconnect()  -> {message1, finish(m2) -> session}}
//   server({staticPrivate, signingSeed, serverId, allow:[pub], psk, testEphemeral})      (test role)
//       -> {acceptPairing(m1) -> {message2, complete(confirmFrame, sas) -> session},
//           acceptReconnect(m1) -> {message2, session}}
//   session: seal(pt) / open(ct) (empty AD, version 1 frames), sealData(muxFrame) -> wire,
//            openData(wire) -> muxFrame, handshakeHash
//   deviceWebCrypto(o)   (optional) like device, but the static key is a NON-EXTRACTABLE WebCrypto X25519 key made from
//                        staticPrivate; the result has .staticExtractable === false
//   mux: decode(bytes) -> {kind, streamId, flags, body}, encode({kind, streamId, flags, body}) -> bytes
// A refusal is a thrown error whose .class is the shared class name of docs/V6_VECTORS.md. A handshake refusal
// also has .reason (auth, dh, length, payload), which the handshakeFaults vectors check.
// No Node imports here: the same file runs in a browser (bench/chrome.mjs). Node loads the file with
// harness/node.mjs.

export const hex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
export const unhex = (s) => {
  if (typeof s !== 'string' || s.length % 2 || /[^0-9a-f]/.test(s)) throw new Error('vectors: bad hex');
  const out = new Uint8Array(s.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(s.substr(2 * i, 2), 16);
  return out;
};
const KINDS = { HEADERS: 1, DATA: 2, WINDOW_UPDATE: 3, CANCEL: 4, ERROR: 5, PING: 6, PONG: 7 };

// expand turns `hex` or a {prefix, byte, totalLength} repeat spec into bytes.
function expand(hexStr, rep) {
  if (!rep) return unhex(hexStr || '');
  const out = new Uint8Array(rep.totalLength).fill(parseInt(rep.byte, 16));
  out.set(unhex(rep.prefix));
  return out;
}

// firstDiff describes where two hex strings part, short enough for a test log.
function firstDiff(got, want) {
  if (got === want) return '';
  let i = 0;
  while (i < got.length && i < want.length && got[i] === want[i]) i++;
  const at = Math.floor(i / 2);
  return `differs at byte ${at} (got ${got.length / 2} bytes, want ${want.length / 2}): got ..${got.slice(2 * at, 2 * at + 16)} want ..${want.slice(2 * at, 2 * at + 16)}`;
}

class Mismatch extends Error {}

function makeChecker() {
  return {
    bytes(what, got, wantHex) {
      const g = got instanceof Uint8Array ? hex(got) : String(got);
      if (g !== wantHex) throw new Mismatch(`${what}: ${firstDiff(g, wantHex)}`);
    },
    eq(what, got, want) {
      if (got !== want) throw new Mismatch(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    },
    async rejects(what, fn, wantClass, wantReason) {
      let out;
      try {
        out = await fn();
      } catch (e) {
        if (e instanceof Mismatch) throw e;
        if (e?.class !== wantClass) throw new Mismatch(`${what}: refused with class ${JSON.stringify(e?.class)} (${e?.message}), want ${JSON.stringify(wantClass)}`);
        if (wantReason !== undefined && e?.reason !== wantReason) throw new Mismatch(`${what}: refused for reason ${JSON.stringify(e?.reason)}, want ${JSON.stringify(wantReason)}`);
        return;
      }
      throw new Mismatch(`${what}: accepted (${out instanceof Uint8Array ? hex(out).slice(0, 32) : typeof out}), want refusal ${JSON.stringify(wantClass)}`);
    },
  };
}

// runVectors replays the whole file. It returns {candidate, total, passed, failed, results}.
export async function runVectors(c, v) {
  const results = [];
  const check = makeChecker();
  const run = async (id, fn) => {
    try {
      await fn();
      results.push({ id, ok: true });
    } catch (e) {
      results.push({ id, ok: false, detail: e instanceof Mismatch ? e.message : `threw ${e?.class ? `[${e.class}] ` : ''}${e?.message ?? e}` });
    }
  };
  const k = {
    sPriv: unhex(v.serverStaticPrivate), sPub: unhex(v.serverStaticPublic), sSeed: unhex(v.serverEd25519Seed),
    sEd: unhex(v.serverEd25519Public), dPriv: unhex(v.deviceStaticPrivate), dPub: unhex(v.deviceStaticPublic),
  };
  const mkDevice = (eph) => c.device({ staticPrivate: k.dPriv, serverId: v.serverId, serverPublic: k.sPub, serverSigningPublic: k.sEd, testEphemeral: eph });
  const mkServer = (eph, psk) => c.server({ staticPrivate: k.sPriv, signingSeed: k.sSeed, serverId: v.serverId, allow: [k.dPub], psk, testEphemeral: eph });
  // a fresh IK session pair built from the file's reconnect handshake, checked byte for byte on the way
  const reconnectPair = async () => {
    const r = v.reconnect;
    const dev = await mkDevice(unhex(r.initiatorEphemeralPrivate));
    const srv = await mkServer(unhex(r.responderEphemeralPrivate));
    const start = await dev.startReconnect();
    check.bytes('reconnect message1', start.message1, r.message1);
    const acc = await srv.acceptReconnect(start.message1);
    check.bytes('reconnect message2', acc.message2, r.message2);
    return { device: await start.finish(acc.message2), server: acc.session };
  };
  const pick = (pair, direction) => direction === 'deviceToServer' ? { tx: pair.device, rx: pair.server } : { tx: pair.server, rx: pair.device };

  // ---- identity and constants ------------------------------------------------------------------
  await run('identity/serverStaticPublic', async () => check.bytes('public key', await c.publicKey(k.sPriv), v.serverStaticPublic));
  await run('identity/deviceStaticPublic', async () => check.bytes('public key', await c.publicKey(k.dPriv), v.deviceStaticPublic));
  await run('identity/serverId', async () => check.eq('serverId', await c.serverId(k.sPub, k.sEd), v.serverId));
  await run('identity/deviceHash', async () => check.eq('deviceHash', await c.deviceHash(k.dPub), v.deviceHash));
  await run('identity/prologue', async () => check.bytes('prologue', await c.prologue(v.serverId), v.prologue));
  await run('identity/serverId_mismatch_refused', () => check.rejects('device with another serverId',
    () => c.device({ staticPrivate: k.dPriv, serverId: 'a'.repeat(26), serverPublic: k.sPub, serverSigningPublic: k.sEd }), 'server_id_mismatch'));
  await run('v2/header', async () => {
    const h = v.v2.header;
    check.bytes('version', Uint8Array.of(c.constants.version), h.version);
    check.bytes('typeData', Uint8Array.of(c.constants.typeData), h.typeData);
    check.bytes('dataAD', c.constants.dataAD, h.dataAD);
    for (const [name, code] of Object.entries(h.types)) check.bytes(`type ${name}`, Uint8Array.of(c.constants.types[name]), code);
  });
  await run('v2/limits', async () => {
    for (const name of ['muxHeaderLen', 'maxMuxBody', 'maxCiphertext', 'tagLen']) check.eq(name, c.constants[name], v.v2.limits[name]);
  });

  // ---- version 1 handshakes and transport ------------------------------------------------------
  await run('pairing/handshake+transport', async () => {
    const p = v.pairing;
    const dev = await mkDevice(unhex(p.initiatorEphemeralPrivate));
    const srv = await mkServer(unhex(p.responderEphemeralPrivate), unhex(p.psk));
    check.eq('device hash', dev.hash, v.deviceHash);
    const start = await dev.startPairing(unhex(p.psk));
    check.bytes('message1', start.message1, p.message1);
    const acc = await srv.acceptPairing(start.message1);
    check.bytes('message2', acc.message2, p.message2);
    const fin = await start.finish(acc.message2);
    check.bytes('device handshakeHash', fin.session.handshakeHash, p.handshakeHash);
    check.eq('sas', fin.sas, p.sas);
    check.bytes('confirm plaintext', new TextEncoder().encode('aiagent-pair-confirm-v1'), v.pairConfirmPlaintext);
    check.bytes('transport[0] (key confirmation frame)', fin.confirmFrame, p.transport[0].ciphertext);
    const sSess = await acc.complete(fin.confirmFrame, p.sas); // the server opens frame 0 and compares the SAS
    check.bytes('server handshakeHash', sSess.handshakeHash, p.handshakeHash);
    const pair = { device: fin.session, server: sSess };
    for (let i = 1; i < p.transport.length; i++) {
      const t = p.transport[i];
      const { tx, rx } = pick(pair, t.direction);
      const ct = await tx.seal(unhex(t.plaintext));
      check.bytes(`transport[${i}] ciphertext`, ct, t.ciphertext);
      check.bytes(`transport[${i}] plaintext`, await rx.open(unhex(t.ciphertext)), t.plaintext);
    }
  });
  await run('reconnect/handshake+transport', async () => {
    const r = v.reconnect;
    const pair = await reconnectPair();
    check.bytes('device handshakeHash', pair.device.handshakeHash, r.handshakeHash);
    check.bytes('server handshakeHash', pair.server.handshakeHash, r.handshakeHash);
    for (let i = 0; i < r.transport.length; i++) {
      const t = r.transport[i];
      const { tx, rx } = pick(pair, t.direction);
      check.bytes(`transport[${i}] ciphertext`, await tx.seal(unhex(t.plaintext)), t.ciphertext);
      check.bytes(`transport[${i}] plaintext`, await rx.open(unhex(t.ciphertext)), t.plaintext);
    }
  });

  // ---- version 2: mux layouts ------------------------------------------------------------------
  for (const f of v.v2.muxFrames) {
    await run(`muxFrames/${f.name}`, async () => {
      const got = await c.mux.decode(unhex(f.frame));
      check.eq('kind', got.kind, KINDS[f.kind]);
      check.eq('streamId', got.streamId, f.streamId);
      check.eq('flags', got.flags, f.flags);
      check.bytes('body', got.body, f.body);
      check.bytes('re-encoded frame', await c.mux.encode({ kind: KINDS[f.kind], streamId: f.streamId, flags: f.flags, body: unhex(f.body) }), f.frame);
    });
  }
  for (const f of v.v2.muxNegative) {
    await run(`muxNegative/${f.name}`, () => check.rejects('decode', () => c.mux.decode(expand(f.frame, f.frameRepeat)), f.error));
  }

  // ---- version 2: DATA wire (header as AD), positive and negative -----------------------------------
  for (const d of v.v2.dataCases) {
    await run(`dataCases/${d.name}`, async () => {
      if (d.handshake !== 'reconnect') throw new Mismatch(`unknown handshake ${d.handshake}`);
      const { rx } = pick(await reconnectPair(), d.direction);
      for (let i = 0; i < d.steps.length; i++) {
        const st = d.steps[i];
        const wire = expand(st.wire, st.wireRepeat);
        if (st.expect === 'ok') check.bytes(`step ${i} plaintext`, await rx.openData(wire), st.plaintext);
        else if (st.expect === 'reject') await check.rejects(`step ${i}`, () => rx.openData(wire), st.rejectClass);
        else throw new Mismatch(`step ${i}: unknown expect ${st.expect}`);
      }
    });
  }

  // ---- version 2: handshake negatives --------------------------------------------------------------
  for (const h of v.v2.handshakeNegative) {
    await run(`handshakeNegative/${h.name}`, async () => {
      const pairing = h.protocol === v.pairing.protocol;
      if (!pairing && h.protocol !== v.reconnect.protocol) throw new Mismatch(`unknown protocol ${h.protocol}`);
      const src = pairing ? v.pairing : v.reconnect;
      const msg = unhex(h.message);
      if (h.receiver === 'server') {
        const srv = await mkServer(unhex(src.responderEphemeralPrivate), pairing ? unhex(src.psk) : undefined);
        await check.rejects('server reading message 1', () => pairing ? srv.acceptPairing(msg) : srv.acceptReconnect(msg), h.error);
      } else if (h.receiver === 'device') {
        const dev = await mkDevice(unhex(src.initiatorEphemeralPrivate));
        const start = pairing ? await dev.startPairing(unhex(h.receiverPsk ?? src.psk)) : await dev.startReconnect();
        if (!h.receiverPsk) check.bytes('message1 (genuine, before the bad reply)', start.message1, src.message1);
        await check.rejects('device reading message 2', () => start.finish(msg), h.error);
      } else throw new Mismatch(`unknown receiver ${h.receiver}`);
    });
  }

  // ---- version 2: transcripts -------------------------------------------------------------------------
  for (const t of v.v2.transcripts) {
    await run(`transcripts/${t.name}`, async () => {
      const pair = await reconnectPair();
      for (let i = 0; i < t.steps.length; i++) {
        const st = t.steps[i];
        const { tx, rx } = pick(pair, st.direction);
        check.bytes(`step ${i} mux encode`, await c.mux.encode({ kind: KINDS[st.kind], streamId: st.streamId, flags: st.flags, body: unhex(st.body) }), st.plaintext);
        check.bytes(`step ${i} sealed wire`, await tx.sealData(unhex(st.plaintext)), st.wire);
        const pt = await rx.openData(unhex(st.wire));
        check.bytes(`step ${i} opened plaintext`, pt, st.plaintext);
        const f = await c.mux.decode(pt);
        check.eq(`step ${i} kind`, f.kind, KINDS[st.kind]);
        check.eq(`step ${i} streamId`, f.streamId, st.streamId);
        check.eq(`step ${i} flags`, f.flags, st.flags);
        check.bytes(`step ${i} body`, f.body, st.body);
        if (st.bodyText !== undefined) check.eq(`step ${i} bodyText`, new TextDecoder().decode(f.body), st.bodyText);
      }
    });
  }

  // ---- version 2 additions (ADR 0004 condition 2): more key sets, the WebCrypto key path, handshake faults ----
  // checkHandshakes replays the pairing (IKpsk2) and reconnect (IK) handshake of one key set through the
  // device factory given, byte for byte, and the server role on the other end.
  const checkHandshakes = async (id, S, makeDevice) => {
    const key = { sPriv: unhex(S.serverStaticPrivate), sPub: unhex(S.serverStaticPublic), sSeed: unhex(S.serverEd25519Seed), sEd: unhex(S.serverEd25519Public), dPriv: unhex(S.deviceStaticPrivate), dPub: unhex(S.deviceStaticPublic) };
    const dev = (eph) => makeDevice({ staticPrivate: key.dPriv, serverId: S.serverId, serverPublic: key.sPub, serverSigningPublic: key.sEd, testEphemeral: eph });
    const srv = (eph, psk) => c.server({ staticPrivate: key.sPriv, signingSeed: key.sSeed, serverId: S.serverId, allow: [key.dPub], psk, testEphemeral: eph });
    await run(`${id}/pairing`, async () => {
      const p = S.pairing;
      const d = await dev(unhex(p.initiatorEphemeralPrivate));
      if (d.staticExtractable !== undefined) check.eq('static key extractable', d.staticExtractable, false);
      const server = await srv(unhex(p.responderEphemeralPrivate), unhex(p.psk));
      check.eq('device hash', d.hash, S.deviceHash);
      const start = await d.startPairing(unhex(p.psk));
      check.bytes('message1', start.message1, p.message1);
      const acc = await server.acceptPairing(start.message1);
      check.bytes('message2', acc.message2, p.message2);
      const fin = await start.finish(acc.message2);
      check.bytes('handshakeHash', fin.session.handshakeHash, p.handshakeHash);
      check.eq('sas', fin.sas, p.sas);
      check.bytes('transport[0] (key confirmation frame)', fin.confirmFrame, p.transport[0].ciphertext);
      const sSess = await acc.complete(fin.confirmFrame, p.sas);
      const pair = { device: fin.session, server: sSess };
      for (let i = 1; i < p.transport.length; i++) {
        const t = p.transport[i];
        const { tx, rx } = pick(pair, t.direction);
        check.bytes(`transport[${i}] ciphertext`, await tx.seal(unhex(t.plaintext)), t.ciphertext);
        check.bytes(`transport[${i}] plaintext`, await rx.open(unhex(t.ciphertext)), t.plaintext);
      }
    });
    await run(`${id}/reconnect`, async () => {
      const r = S.reconnect;
      const d = await dev(unhex(r.initiatorEphemeralPrivate));
      const server = await srv(unhex(r.responderEphemeralPrivate));
      const start = await d.startReconnect();
      check.bytes('message1', start.message1, r.message1);
      const acc = await server.acceptReconnect(start.message1);
      check.bytes('message2', acc.message2, r.message2);
      const session = await start.finish(acc.message2);
      check.bytes('handshakeHash', session.handshakeHash, r.handshakeHash);
      const pair = { device: session, server: acc.session };
      for (let i = 0; i < r.transport.length; i++) {
        const t = r.transport[i];
        const { tx, rx } = pick(pair, t.direction);
        check.bytes(`transport[${i}] ciphertext`, await tx.seal(unhex(t.plaintext)), t.ciphertext);
        check.bytes(`transport[${i}] plaintext`, await rx.open(unhex(t.ciphertext)), t.plaintext);
      }
    });
  };
  const mainSet = { serverStaticPrivate: v.serverStaticPrivate, serverStaticPublic: v.serverStaticPublic, serverEd25519Seed: v.serverEd25519Seed, serverEd25519Public: v.serverEd25519Public, serverId: v.serverId, deviceStaticPrivate: v.deviceStaticPrivate, deviceStaticPublic: v.deviceStaticPublic, deviceHash: v.deviceHash, pairing: v.pairing, reconnect: v.reconnect };
  for (const S of v.v2.handshakeSets) {
    await run(`handshakeSets/${S.name}/identity`, async () => {
      check.bytes('server public key', await c.publicKey(unhex(S.serverStaticPrivate)), S.serverStaticPublic);
      check.bytes('device public key', await c.publicKey(unhex(S.deviceStaticPrivate)), S.deviceStaticPublic);
      check.eq('serverId', await c.serverId(unhex(S.serverStaticPublic), unhex(S.serverEd25519Public)), S.serverId);
      check.eq('deviceHash', await c.deviceHash(unhex(S.deviceStaticPublic)), S.deviceHash);
      check.bytes('prologue', await c.prologue(S.serverId), S.prologue);
    });
    await checkHandshakes(`handshakeSets/${S.name}`, S, c.device);
  }
  // the shipped device keeps its static key as a non-extractable WebCrypto key: the same bytes must come out
  if (c.deviceWebCrypto) {
    await checkHandshakes('webcrypto/main', mainSet, c.deviceWebCrypto);
    for (const S of v.v2.handshakeSets) await checkHandshakes(`webcrypto/${S.name}`, S, c.deviceWebCrypto);
  }
  for (const f of v.v2.handshakeFaults) {
    await run(`handshakeFaults/${f.name}`, async () => {
      const pairing = f.protocol === v.pairing.protocol;
      if (!pairing && f.protocol !== v.reconnect.protocol) throw new Mismatch(`unknown protocol ${f.protocol}`);
      const src = pairing ? v.pairing : v.reconnect;
      const msg = unhex(f.message);
      if (f.receiver === 'server') {
        const srv = await mkServer(unhex(src.responderEphemeralPrivate), pairing ? unhex(src.psk) : undefined);
        await check.rejects('server reading message 1', () => (pairing ? srv.acceptPairing(msg) : srv.acceptReconnect(msg)), f.error, f.reason);
      } else if (f.receiver === 'device') {
        const dev = await mkDevice(unhex(src.initiatorEphemeralPrivate));
        const start = pairing ? await dev.startPairing(unhex(src.psk)) : await dev.startReconnect();
        check.bytes('message1 (genuine, before the bad reply)', start.message1, src.message1);
        await check.rejects('device reading message 2', () => start.finish(msg), f.error, f.reason);
      } else throw new Mismatch(`unknown receiver ${f.receiver}`);
    });
  }

  const failed = results.filter((r) => !r.ok);
  return { candidate: c.name, total: results.length, passed: results.length - failed.length, failed: failed.length, results };
}

// report prints one line per failing vector (and a summary), the form the tests and the CLI share.
export function report(r) {
  const lines = r.results.filter((x) => !x.ok).map((x) => `FAIL ${r.candidate} ${x.id}: ${x.detail}`);
  lines.push(`${r.candidate}: ${r.passed}/${r.total} vectors pass, ${r.failed} fail`);
  return lines.join('\n');
}
