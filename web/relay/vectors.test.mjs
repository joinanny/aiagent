// Slice V2: every vector of internal/relaycrypto/testdata/vectors.json against the shipped JS client.
// Run: `node --test web/relay/vectors.test.mjs` (CI and `go test ./web` both run it). A failing vector fails the run.
import test from 'node:test';
import assert from 'node:assert/strict';
import { runVectors, report, hex } from './test/harness.mjs';
import { loadVectors } from './test/vectors-file.mjs';
import * as wb from './test/candidate.mjs';

const vectors = loadVectors();
// The number of results a full run must give: a harness that silently skipped a class would
// otherwise still be green.
const OLD = 8 + 2 + vectors.v2.muxFrames.length + vectors.v2.muxNegative.length + vectors.v2.dataCases.length +
  vectors.v2.handshakeNegative.length + vectors.v2.transcripts.length;
// ADR 0004 condition 2: more key sets (identity, IKpsk2, IK), the same through a non-extractable WebCrypto key
// (the main set and every other set), and the handshake faults with their reasons
const sets = vectors.v2.handshakeSets.length;
const NEW = sets * 3 + (1 + sets) * 2 + vectors.v2.handshakeFaults.length;
const EXPECTED = OLD + NEW;

test('the vectors file is version 2 and has every class', () => {
  assert.equal(vectors.version, 2);
  assert.match(vectors.testOnly, /TEST ONLY/);
  assert.deepEqual([vectors.v2.muxFrames.length, vectors.v2.muxNegative.length, vectors.v2.dataCases.length, vectors.v2.handshakeNegative.length, vectors.v2.transcripts.length], [17, 20, 14, 5, 2]);
  assert.equal(OLD, 68); // the first 68 vectors are unchanged
  assert.ok(sets >= 3, 'more than one IKpsk2 key / psk / ephemeral set');
  assert.ok(vectors.v2.handshakeFaults.length >= 60);
  const reasons = new Set(vectors.v2.handshakeFaults.map((f) => f.reason));
  assert.deepEqual([...reasons].sort(), ['auth', 'dh', 'length', 'payload']);
  // bytes flipped at several positions, not only the last bit
  const flips = new Set(vectors.v2.handshakeFaults.filter((f) => f.fault === 'bitflip').map((f) => f.name.replace(/^(reconnect|pairing)_/, '')));
  assert.ok(flips.size >= 10, [...flips].join());
});

for (const [id, mod] of [['web/relay', wb]]) {
  test(`${id}: every vector reproduces byte for byte and every negative vector is refused`, async () => {
    const r = await runVectors(await mod.load({ testRole: true }), vectors);
    console.log(report(r));
    assert.equal(r.failed, 0, report(r));
    assert.equal(r.total, EXPECTED);
  });
}

// The harness itself: a candidate that differs by one byte, or that accepts what it must refuse,
// has to fail, and the report has to name the vector.
function mutate(base, patch) {
  return { ...base, ...patch(base), name: 'mutant' };
}
const flipLast = (b) => {
  const out = b.slice();
  out[out.length - 1] ^= 1;
  return out;
};
const wrapSession = (s, patch) => new Proxy(s, { get: (t, p) => (p in patch ? patch[p](t) : typeof t[p] === 'function' ? t[p].bind(t) : t[p]) });

test('harness: one flipped byte in a sealed DATA frame fails and names the vectors', async () => {
  const base = await wb.load();
  const mutant = mutate(base, (c) => ({
    device: async (o) => {
      const d = await c.device(o);
      return { ...d, startReconnect: async () => {
        const st = await d.startReconnect();
        return { ...st, finish: async (m2) => wrapSession(await st.finish(m2), { sealData: (t) => (f) => flipLast(t.sealData(f)) }) };
      } };
    },
  }));
  const r = await runVectors(mutant, vectors);
  const failed = r.results.filter((x) => !x.ok).map((x) => x.id);
  assert.deepEqual(failed, ['transcripts/get_snapshot', 'transcripts/sse_three_events_then_cancel']);
  assert.match(report(r), /FAIL mutant transcripts\/get_snapshot: step 0 sealed wire: differs at byte \d+/);
});

test('harness: a wrong handshake byte fails every vector that depends on the handshake', async () => {
  const base = await wb.load();
  const mutant = mutate(base, (c) => ({
    device: async (o) => {
      const d = await c.device(o);
      return { ...d, startReconnect: async () => {
        const st = await d.startReconnect();
        return { ...st, message1: flipLast(st.message1) };
      } };
    },
  }));
  const r = await runVectors(mutant, vectors);
  const failed = r.results.filter((x) => !x.ok);
  assert.ok(failed.some((x) => x.id === 'reconnect/handshake+transport' && /reconnect message1: differs at byte 95/.test(x.detail)), report(r));
  assert.ok(failed.length >= 1 + vectors.v2.dataCases.length + vectors.v2.transcripts.length);
});

test('harness: a receiver that skips the header check, or a decoder that accepts a bad frame, fails', async () => {
  const base = await wb.load();
  const lax = mutate(base, (c) => ({
    mux: { ...c.mux, decode: (b) => { try { return c.mux.decode(b); } catch { return { kind: 2, streamId: 1, flags: 0, body: b }; } } },
  }));
  const r = await runVectors(lax, vectors);
  assert.equal(r.failed, vectors.v2.muxNegative.length);
  assert.match(report(r), /FAIL mutant muxNegative\/truncated_header: decode: accepted/);

  const wrongClass = mutate(base, (c) => ({
    mux: { ...c.mux, decode: (b) => { try { return c.mux.decode(b); } catch (e) { e.class = 'other'; throw e; } } },
  }));
  const r2 = await runVectors(wrongClass, vectors);
  assert.equal(r2.failed, vectors.v2.muxNegative.length);
  assert.match(report(r2), /refused with class "other"/);
});

test('harness: hex helper round trip', () => {
  assert.equal(hex(Uint8Array.of(0, 1, 255)), '0001ff');
});

test('harness: a candidate that refuses for the wrong reason fails the fault vectors by name', async () => {
  const base = await wb.load();
  const mutant = mutate(base, (c) => ({
    server: (o) => {
      const s = c.server(o);
      const relabel = (f) => async (m) => { try { return await f(m); } catch (e) { e.reason = 'auth'; throw e; } };
      return { ...s, acceptReconnect: relabel(s.acceptReconnect), acceptPairing: relabel(s.acceptPairing) };
    },
  }));
  const r = await runVectors(mutant, vectors);
  const failed = r.results.filter((x) => !x.ok).map((x) => x.id);
  assert.ok(failed.includes('handshakeFaults/reconnect_m1_low_order_ephemeral_zero'));
  assert.ok(failed.includes('handshakeFaults/pairing_m1_payload'));
  assert.ok(!failed.includes('handshakeFaults/reconnect_m1_flip_byte_0'));
  assert.match(report(r), /refused for reason "auth", want "dh"/);
});

test('harness: a device whose WebCrypto key is extractable, or that does not run the WebCrypto path, fails by name', async () => {
  const base = await wb.load();
  const extractable = mutate(base, (c) => ({ deviceWebCrypto: async (o) => ({ ...(await c.deviceWebCrypto(o)), staticExtractable: true }) }));
  const r = await runVectors(extractable, vectors);
  assert.ok(r.results.some((x) => !x.ok && x.id.startsWith('webcrypto/')));
  const none = mutate(base, () => ({ deviceWebCrypto: undefined }));
  assert.equal((await runVectors(none, vectors)).total, EXPECTED - (1 + sets) * 2);
});
