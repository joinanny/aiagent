// Runs inside headless Chrome (bench/chrome.mjs). Puts the result in window.__result.
const out = { userAgent: navigator.userAgent, csp: new URLSearchParams(location.search).get('csp') };
const step = async (name, fn) => {
  try { out[name] = await fn(); } catch (e) { out[name] = { error: String(e?.message ?? e) }; }
};

await step('webcryptoX25519', async () => {
  const s = crypto.subtle;
  const r = {};
  const a = await s.generateKey({ name: 'X25519' }, false, ['deriveBits']);
  const b = await s.generateKey({ name: 'X25519' }, false, ['deriveBits']);
  r.generateNonExtractable = a.privateKey.extractable === false;
  r.exportPrivateRefused = await s.exportKey('pkcs8', a.privateKey).then(() => false, () => true);
  const ab = new Uint8Array(await s.deriveBits({ name: 'X25519', public: b.publicKey }, a.privateKey, 256));
  const ba = new Uint8Array(await s.deriveBits({ name: 'X25519', public: a.publicKey }, b.privateKey, 256));
  r.deriveBitsAgrees = ab.every((x, i) => x === ba[i]);
  // the CryptoKey survives IndexedDB (structured clone) and is still usable, still not extractable
  const db = await new Promise((res, rej) => { const q = indexedDB.open('spike', 1); q.onupgradeneeded = () => q.result.createObjectStore('k'); q.onsuccess = () => res(q.result); q.onerror = () => rej(q.error); });
  await new Promise((res, rej) => { const t = db.transaction('k', 'readwrite'); t.objectStore('k').put(a, 'device'); t.oncomplete = res; t.onerror = () => rej(t.error); });
  const back = await new Promise((res, rej) => { const q = db.transaction('k').objectStore('k').get('device'); q.onsuccess = () => res(q.result); q.onerror = () => rej(q.error); });
  const again = new Uint8Array(await s.deriveBits({ name: 'X25519', public: b.publicKey }, back.privateKey, 256));
  r.indexedDbRoundTrip = again.every((x, i) => x === ab[i]) && back.privateKey.extractable === false;
  return r;
});

const vectors = await (await fetch('/vectors.json')).json();
const { runVectors, report } = await import('../bench/out/harness.js');

await step('wb', async () => {
  let t = performance.now();
  const dev = await import('../bench/out/wb-device.min.js');
  const importMs = performance.now() - t;
  const cand = await (await import('../bench/out/wb-candidate.js')).load();
  const r = await runVectors(cand, vectors);
  return { importMs: +importMs.toFixed(1), vectors: `${r.passed}/${r.total}`, failures: r.failed ? report(r) : '', ...(await timings(cand, dev)) };
});

await step('wa', async () => {
  const t = performance.now();
  const wa = await import('../w-a/relay.mjs');
  const device = await wa.load(); // fetch relay.wasm + compile + instantiate + run main
  const initMs = performance.now() - t;
  const cand = await wa.load({ testRole: true });
  const r = await runVectors(cand, vectors);
  return { initMs: +initMs.toFixed(1), vectors: `${r.passed}/${r.total}`, failures: r.failed ? report(r) : '', wasmMemoryMB: +(device.memoryBytes() / 1e6).toFixed(1), ...(await timings(cand)) };
});

// device-side IK handshake time (own test server, fixed vector keys, fresh ephemerals) and seal/open throughput
async function timings(c, wbDevice) {
  const u = (s) => new Uint8Array(s.match(/../g).map((x) => parseInt(x, 16)));
  const v = vectors;
  const mk = () => c.device({ staticPrivate: u(v.deviceStaticPrivate), serverId: v.serverId, serverPublic: u(v.serverStaticPublic), serverSigningPublic: u(v.serverEd25519Public) });
  const srvOpts = { staticPrivate: u(v.serverStaticPrivate), signingSeed: u(v.serverEd25519Seed), serverId: v.serverId, allow: [u(v.deviceStaticPublic)] };
  const d = await mk();
  let devMs = 0;
  let pair;
  const N = 100;
  for (let i = 0; i < N; i++) {
    const srv = await c.server(srvOpts);
    let t = performance.now();
    const st = await d.startReconnect();
    devMs += performance.now() - t;
    const acc = await srv.acceptReconnect(st.message1);
    t = performance.now();
    const s = await st.finish(acc.message2);
    devMs += performance.now() - t;
    pair = { dev: s, srv: acc.session };
  }
  const frame = await c.mux.encode({ kind: 2, streamId: 1, flags: 0, body: new Uint8Array(65000).fill(7) });
  const F = 100;
  let t = performance.now();
  for (let i = 0; i < F; i++) await pair.dev.sealData(frame);
  const sealMs = performance.now() - t;
  const back = [];
  for (let i = 0; i < F; i++) back.push(await pair.srv.sealData(frame));
  t = performance.now();
  for (const w of back) await pair.dev.openData(w);
  const openMs = performance.now() - t;
  const mb = (F * frame.length) / 1e6;
  const r = { deviceHandshakeAvgMs: +(devMs / N).toFixed(3), sealMBps: +(mb / (sealMs / 1000)).toFixed(1), openMBps: +(mb / (openMs / 1000)).toFixed(1) };
  if (wbDevice) { // W-B with a WebCrypto non-extractable static key: device side of a handshake
    // full IK handshake + one DATA frame each way with the static key held as a non-extractable CryptoKey
    const k = await wbDevice.generateStaticKey();
    const wd = wbDevice.createDevice({ staticKey: k, serverId: v.serverId, serverPublic: u(v.serverStaticPublic), serverSigningPublic: u(v.serverEd25519Public) });
    const ws = await c.server({ ...srvOpts, allow: [k.publicKey] });
    let ms = 0;
    let t0 = performance.now();
    const st = await wd.startReconnect();
    ms += performance.now() - t0;
    const acc = await ws.acceptReconnect(st.message1);
    t0 = performance.now();
    const sess = await st.finish(acc.message2);
    ms += performance.now() - t0;
    const ping = await c.mux.encode({ kind: 6, streamId: 0, flags: 0, body: new Uint8Array(8) });
    const there = await acc.session.openData(await sess.sealData(ping));
    const back = await sess.openData(await acc.session.sealData(ping));
    r.webcryptoKeyHandshake = { ok: there.length === 14 && back.length === 14, deviceMs: +ms.toFixed(2), privateExtractable: k.pair.privateKey.extractable };
  }
  return r;
}

window.__result = out;
