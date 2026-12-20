// Node timings for both candidates. Each measurement runs in a fresh child process (cold start and memory
// are then not shared between candidates). Numbers are from one machine; report them as an order of size.
//   node bench/bench.mjs          -> JSON on stdout, bench/out/bench.json
//   node bench/bench.mjs one <w-a|w-b>   (internal: one candidate in this process)
import { spawnSync } from 'node:child_process';
import { writeFileSync, mkdirSync, readFileSync } from 'node:fs';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { join } from 'node:path';

const spike = fileURLToPath(new URL('..', import.meta.url));
const FRAME = 65000; // largest mux body; a DATA wire is 2 + 6 + 65000 + 16 bytes
const N_FRAMES = 200; // 13 MB each way
const N_HS = 200;

async function one(which) {
  const m0 = process.memoryUsage();
  const t0 = performance.now();
  let cand, device;
  if (which === 'w-a') {
    // cold start = read nothing over the network: bytes from disk, then compile + instantiate + run main
    const bytes = readFileSync(join(spike, 'w-a/dist/relay.wasm'));
    const t = performance.now();
    const wa = await import(pathToFileURL(join(spike, 'w-a/relay.mjs')));
    cand = await wa.load({ wasmBytes: bytes });
    var initMs = performance.now() - t;
    var heavy = await wa.load({ testRole: true }); // session pairs for throughput need the server role
  } else {
    const t = performance.now();
    const wb = await import(pathToFileURL(join(spike, 'bench/out/wb-device.min.js')));
    var initMs = performance.now() - t;
    cand = { device: (o) => wb.createDevice(o), mux: wb.mux };
    const c = await import(pathToFileURL(join(spike, 'w-b/candidate.mjs')));
    var heavy = await c.load();
    var wbmod = wb;
  }
  // a common server for the device-side handshake timing: W-B's test server (both interoperate, V2)
  const { createTestServer } = await import(pathToFileURL(join(spike, 'w-b/testserver.mjs')));
  const { x25519 } = await import('@noble/curves/ed25519.js');
  const { serverId } = await import(pathToFileURL(join(spike, 'w-b/relay.mjs')));
  const sPriv = x25519.utils.randomSecretKey();
  const sPub = x25519.getPublicKey(sPriv);
  const sEd = crypto.getRandomValues(new Uint8Array(32)); // only hashed into the id here
  const id = serverId(sPub, sEd);
  const dPriv = x25519.utils.randomSecretKey();
  const srv = createTestServer({ staticPrivate: sPriv, serverId: id, allow: [x25519.getPublicKey(dPriv)] });
  const dev = await cand.device({ staticPrivate: dPriv, serverId: id, serverPublic: sPub, serverSigningPublic: sEd });
  let devMs = 0;
  let firstHs;
  for (let i = 0; i < N_HS; i++) {
    let t = performance.now();
    const st = await dev.startReconnect();
    devMs += performance.now() - t;
    const acc = await srv.acceptReconnect(st.message1);
    t = performance.now();
    await st.finish(acc.message2);
    const d = performance.now() - t;
    devMs += d;
    if (i === 0) firstHs = devMs;
  }
  // WebCrypto static key (W-B only): device side with a non-extractable X25519 CryptoKey
  let wcMs = null;
  if (which === 'w-b') {
    const { generateStaticKey } = await import(pathToFileURL(join(spike, 'w-b/webcrypto.mjs')));
    const k = await generateStaticKey();
    const s2 = createTestServer({ staticPrivate: sPriv, serverId: id, allow: [k.publicKey] });
    const d2 = wbmod.createDevice({ staticKey: k, serverId: id, serverPublic: sPub, serverSigningPublic: sEd });
    let ms = 0;
    for (let i = 0; i < N_HS; i++) {
      let t = performance.now();
      const st = await d2.startReconnect();
      ms += performance.now() - t;
      const acc = await s2.acceptReconnect(st.message1);
      t = performance.now();
      await st.finish(acc.message2);
      ms += performance.now() - t;
    }
    wcMs = ms / N_HS;
  }
  // throughput: the candidate's own session pair (fixed test keys are fine for timing)
  const v = JSON.parse(readFileSync(join(spike, '../../internal/relaycrypto/testdata/vectors.json'), 'utf8'));
  const u = (s) => new Uint8Array(Buffer.from(s, 'hex'));
  const hd = await heavy.device({ staticPrivate: u(v.deviceStaticPrivate), serverId: v.serverId, serverPublic: u(v.serverStaticPublic), serverSigningPublic: u(v.serverEd25519Public) });
  const hs = await heavy.server({ staticPrivate: u(v.serverStaticPrivate), signingSeed: u(v.serverEd25519Seed), serverId: v.serverId, allow: [u(v.deviceStaticPublic)] });
  const st = await hd.startReconnect();
  const acc = await hs.acceptReconnect(st.message1);
  const ds = await st.finish(acc.message2);
  const frame = await heavy.mux.encode({ kind: 2, streamId: 1, flags: 0, body: new Uint8Array(FRAME).fill(7) });
  let t = performance.now();
  const wires = [];
  for (let i = 0; i < N_FRAMES; i++) wires.push(await ds.sealData(frame));
  const sealMs = performance.now() - t;
  const back = [];
  for (let i = 0; i < N_FRAMES; i++) back.push(await acc.session.sealData(frame));
  t = performance.now();
  for (const w of back) await ds.openData(w);
  const openMs = performance.now() - t;
  // small frames: a typical request/response frame of 200 bytes
  const small = await heavy.mux.encode({ kind: 2, streamId: 1, flags: 0, body: new Uint8Array(200).fill(7) });
  t = performance.now();
  for (let i = 0; i < 2000; i++) await ds.sealData(small);
  const smallUs = ((performance.now() - t) / 2000) * 1000;
  const mb = (N_FRAMES * frame.length) / 1e6;
  const m1 = process.memoryUsage();
  return {
    candidate: which,
    initMs: +initMs.toFixed(1),
    deviceHandshakeFirstMs: +firstHs.toFixed(2),
    deviceHandshakeAvgMs: +(devMs / N_HS).toFixed(3),
    deviceHandshakeWebCryptoKeyAvgMs: wcMs && +wcMs.toFixed(3),
    sealMBps: +(mb / (sealMs / 1000)).toFixed(1),
    openMBps: +(mb / (openMs / 1000)).toFixed(1),
    seal200BytesUs: +smallUs.toFixed(1),
    rssDeltaMB: +((m1.rss - m0.rss) / 1e6).toFixed(1),
    wasmMemoryMB: heavy.memoryBytes ? +(cand.memoryBytes() / 1e6).toFixed(1) : null,
  };
}

if (process.argv[2] === 'one') {
  console.log(JSON.stringify(await one(process.argv[3])));
} else {
  const rows = [];
  for (const w of ['w-a', 'w-b']) {
    const runs = [];
    for (let i = 0; i < 3; i++) {
      const r = spawnSync(process.execPath, [fileURLToPath(import.meta.url), 'one', w], { encoding: 'utf8', cwd: spike });
      if (r.status !== 0) throw new Error(r.stderr);
      runs.push(JSON.parse(r.stdout.trim().split('\n').pop()));
    }
    // the median of three fresh processes per number
    const med = (k) => { const xs = runs.map((x) => x[k]).filter((x) => x !== null).sort((a, b) => a - b); return xs.length ? xs[1] ?? xs[0] : null; };
    rows.push(Object.fromEntries(Object.keys(runs[0]).map((k) => [k, k === 'candidate' ? w : med(k)])));
  }
  const out = { node: process.version, platform: `${process.platform}/${process.arch}`, frames: `${N_FRAMES} x ${FRAME + 6} B`, handshakes: N_HS, rows };
  mkdirSync(join(spike, 'bench/out'), { recursive: true });
  writeFileSync(join(spike, 'bench/out/bench.json'), JSON.stringify(out, null, 1));
  console.log(JSON.stringify(out, null, 1));
}
