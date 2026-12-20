import { describe, expect, it } from 'vitest';
import {
  BUDGET_BYTES,
  BUDGET_FRAMES,
  BUDGET_WINDOW_MS,
  MAX_ALLOW,
  MAX_DEVICES,
  MAX_FRAME,
  SERVER_BUDGET_BYTES,
  SERVER_BUDGET_FRAMES,
  charge,
  MAX_PAIR_SECONDS,
  parseAttachment,
  parseControl,
  parseServerFrame,
  prefixFrame,
  routeRequest,
} from '../src/proto';

const SID = 'a'.repeat(26);
const HASH = 'f'.repeat(64);

describe('routeRequest', () => {
  it('accepts the two documented routes', () => {
    expect(routeRequest('GET', new URL(`https://x/v0/server/${SID}`))).toEqual({ kind: 'server', serverId: SID });
    expect(routeRequest('GET', new URL(`https://x/v0/device/${SID}?device=${HASH}`), { legacyQuery: true })).toEqual({
      kind: 'device',
      serverId: SID,
      device: HASH,
    });
  });
  it.each([
    ['POST', `/v0/server/${SID}`],
    ['GET', `/v0/server/${'a'.repeat(25)}`],
    ['GET', `/v0/server/${'a'.repeat(27)}`],
    ['GET', `/v0/server/${'A'.repeat(26)}`],
    ['GET', `/v0/server/${'1'.repeat(26)}`], // 1 is not base32 [a-z2-7]
    ['GET', `/v0/server/${SID}/extra`],
    ['GET', `/v0/server/${SID}/`],
    ['GET', `/v0/device/${SID}`],
    ['GET', `/v0/device/${SID}?device=${'F'.repeat(64)}`],
    ['GET', `/v0/device/${SID}?device=${'f'.repeat(63)}`],
    ['GET', `/v1/server/${SID}`],
    ['GET', '/'],
  ])('rejects %s %s', (method, path) => {
    expect(routeRequest(method, new URL('https://x' + path))).toBeNull();
  });
});

describe('framing', () => {
  it('prefixes a 4-byte big-endian connId and parses it back', () => {
    const f = prefixFrame(0x01020304, new Uint8Array([9, 8, 7]).buffer);
    expect([...new Uint8Array(f)]).toEqual([1, 2, 3, 4, 9, 8, 7]);
    const p = parseServerFrame(f)!;
    expect(p.connId).toBe(0x01020304);
    expect([...new Uint8Array(p.payload)]).toEqual([9, 8, 7]);
  });
  it('handles connId above 2^31', () => {
    const p = parseServerFrame(prefixFrame(0xffffffff, new ArrayBuffer(0)))!;
    expect(p.connId).toBe(0xffffffff);
  });
  it('drops frames shorter than 4 bytes', () => {
    expect(parseServerFrame(new ArrayBuffer(3))).toBeNull();
  });
  it('limits are the contract values', () => {
    expect(MAX_FRAME).toBe(65536);
    expect(MAX_ALLOW).toBe(100);
    expect(MAX_PAIR_SECONDS).toBe(600);
  });
});

describe('parseControl', () => {
  const now = 1_000_000;
  it('allow: replaces list, dedupes, caps at 100', () => {
    expect(parseControl(JSON.stringify({ op: 'allow', devices: [HASH, HASH] }), now)).toEqual({ op: 'allow', devices: [HASH] });
    const many = Array.from({ length: 100 }, (_, i) => i.toString(16).padStart(64, '0'));
    expect(parseControl(JSON.stringify({ op: 'allow', devices: many }), now)).toMatchObject({ op: 'allow' });
    const tooMany = [...many, 'e'.repeat(64)];
    expect(parseControl(JSON.stringify({ op: 'allow', devices: tooMany }), now)).toBeNull();
    expect(parseControl(JSON.stringify({ op: 'allow', devices: ['nothex'] }), now)).toBeNull();
    expect(parseControl(JSON.stringify({ op: 'allow', devices: 'x' }), now)).toBeNull();
  });
  it('pair: until must be an integer at most now+600', () => {
    expect(parseControl(JSON.stringify({ op: 'pair', until: now + 600 }), now)).toEqual({ op: 'pair', until: now + 600 });
    expect(parseControl(JSON.stringify({ op: 'pair', until: now + 601 }), now)).toBeNull();
    expect(parseControl(JSON.stringify({ op: 'pair', until: 1.5 }), now)).toBeNull();
    expect(parseControl(JSON.stringify({ op: 'pair', until: 0 }), now)).toEqual({ op: 'pair', until: 0 });
    expect(parseControl(JSON.stringify({ op: 'pair' }), now)).toBeNull();
  });
  it('close: conn must be a uint32', () => {
    expect(parseControl('{"op":"close","conn":5}', now)).toEqual({ op: 'close', conn: 5 });
    expect(parseControl('{"op":"close","conn":-1}', now)).toBeNull();
    expect(parseControl('{"op":"close","conn":4294967296}', now)).toBeNull();
  });
  it('close: gen is accepted when valid and an invalid one drops the whole message', () => {
    expect(parseControl('{"op":"close","conn":5,"gen":2}', now)).toEqual({ op: 'close', conn: 5, gen: 2 });
    expect(parseControl('{"op":"close","conn":5,"gen":0}', now)).toBeNull();
    expect(parseControl('{"op":"close","conn":5,"gen":null}', now)).toBeNull();
  });
  // R5-2: the Go client reads control messages with its own parser; text both sides could read
  // differently (duplicate or case-variant keys) is refused outright, on both sides.
  describe('strict keys (R5-2)', () => {
    const ambiguous: Array<[string, string]> = [
      ['duplicate gen, valid then invalid', '{"op":"close","conn":5,"gen":2,"gen":null}'],
      ['duplicate gen, invalid then valid', '{"op":"close","conn":5,"gen":null,"gen":2}'],
      ['duplicate gen, both valid', '{"op":"close","conn":5,"gen":2,"gen":3}'],
      ['GEN', '{"op":"close","conn":5,"GEN":2}'],
      ['Gen', '{"op":"close","conn":5,"Gen":2}'],
      ['gen and GEN', '{"op":"close","conn":5,"gen":2,"GEN":3}'],
      ['GEN then gen', '{"op":"close","conn":5,"GEN":3,"gen":2}'],
      ['duplicate conn', '{"op":"close","conn":5,"conn":6}'],
      ['CONN', '{"op":"close","CONN":5}'],
      ['duplicate op', '{"op":"close","op":"pair","conn":5}'],
      ['OP', '{"OP":"close","conn":5}'],
      ['escaped key spelling gen', '{"op":"close","conn":5,"\\u0067en":3,"gen":2}'],
      ['duplicate devices', `{"op":"allow","devices":["${HASH}"],"devices":[]}`],
      ['Devices', `{"op":"allow","Devices":["${HASH}"]}`],
      ['duplicate until', '{"op":"pair","until":0,"until":1}'],
      ['UNTIL', '{"op":"pair","UNTIL":0}'],
    ];
    for (const [name, raw] of ambiguous) {
      it(`refuses ${name}`, () => expect(parseControl(raw, now)).toBeNull());
    }
    it('keeps valid messages unchanged, including nested and unknown keys', () => {
      expect(parseControl('{"gen":2,"conn":5,"op":"close"}', now)).toEqual({ op: 'close', conn: 5, gen: 2 });
      expect(parseControl('{"op":"close","conn":5,"gen":2,"extra":{"gen":1,"gen":9,"GEN":3}}', now)).toEqual({
        op: 'close',
        conn: 5,
        gen: 2,
      });
      expect(parseControl('{"op":"close","conn":5,"genx":1,"xgen":2,"Other":[{"gen":1,"gen":2}],"s":"\\"gen\\":1"}', now)).toEqual({
        op: 'close',
        conn: 5,
      });
    });
  });
  it('junk is null', () => {
    expect(parseControl('not json', now)).toBeNull();
    expect(parseControl('{"op":"shell"}', now)).toBeNull();
    expect(parseControl('null', now)).toBeNull();
    expect(parseControl('[]', now)).toBeNull();
  });
});

describe('attachment (hibernation-safe state)', () => {
  it('round-trips through structured clone', () => {
    const a = { role: 'device', connId: 7, device: HASH } as const;
    expect(parseAttachment(structuredClone(a))).toEqual(a);
    expect(parseAttachment(structuredClone({ role: 'server', gen: 3 }))).toEqual({ role: 'server', gen: 3 });
  });
  it('a server attachment without a valid generation is refused (cannot act)', () => {
    expect(parseAttachment({ role: 'server' })).toBeNull();
    expect(parseAttachment({ role: 'server', gen: 0 })).toBeNull();
    expect(parseAttachment({ role: 'server', gen: 1.5 })).toBeNull();
  });
  it('rejects malformed attachments', () => {
    expect(parseAttachment(null)).toBeNull();
    expect(parseAttachment({ role: 'device', connId: -1, device: HASH })).toBeNull();
    expect(parseAttachment({ role: 'device', connId: 1, device: 'x' })).toBeNull();
    expect(parseAttachment({ role: 'root' })).toBeNull();
  });
  it('keeps valid flood windows and drops malformed ones (a bad window restarts, never crashes)', () => {
    const up = { start: 1000, frames: 3, bytes: 9 };
    const down = { start: 2000, frames: 1, bytes: 1 };
    expect(parseAttachment(structuredClone({ role: 'device', connId: 7, device: HASH, up, down }))).toEqual({
      role: 'device',
      connId: 7,
      device: HASH,
      up,
      down,
    });
    expect(parseAttachment({ role: 'server', gen: 2, up })).toEqual({ role: 'server', gen: 2, up });
    const bad = parseAttachment({ role: 'device', connId: 7, device: HASH, up: { start: 'x', frames: -1, bytes: 1 } });
    expect(bad).toEqual({ role: 'device', connId: 7, device: HASH });
  });
});

describe('charge (per-socket flood window)', () => {
  const limits = { frames: BUDGET_FRAMES, bytes: BUDGET_BYTES };
  it('counts frames and bytes inside one window', () => {
    let w = charge(undefined, 0, 10, limits);
    expect(w).toEqual({ ok: true, w: { start: 0, frames: 1, bytes: 10 } });
    w = charge(w.w, 5, 20, limits);
    expect(w).toEqual({ ok: true, w: { start: 0, frames: 2, bytes: 30 } });
  });
  it('the frame after BUDGET_FRAMES is refused, and stays refused for the rest of the window', () => {
    let w = { start: 0, frames: BUDGET_FRAMES - 1, bytes: 0 };
    let r = charge(w, 1, 1, limits);
    expect(r.ok).toBe(true);
    r = charge(r.w, 2, 1, limits);
    expect(r.ok).toBe(false);
    r = charge(r.w, BUDGET_WINDOW_MS - 1, 1, limits);
    expect(r.ok).toBe(false);
    w = r.w;
    expect(w.frames).toBe(BUDGET_FRAMES + 2);
  });
  it('a frame that would pass BUDGET_BYTES is refused; exactly BUDGET_BYTES is allowed', () => {
    expect(charge({ start: 0, frames: 0, bytes: BUDGET_BYTES - 10 }, 1, 10, limits).ok).toBe(true);
    expect(charge({ start: 0, frames: 0, bytes: BUDGET_BYTES - 10 }, 1, 11, limits).ok).toBe(false);
  });
  it('a new window starts after BUDGET_WINDOW_MS (and if the clock goes backwards)', () => {
    const full = { start: 0, frames: BUDGET_FRAMES + 5, bytes: BUDGET_BYTES };
    expect(charge(full, BUDGET_WINDOW_MS, 4, limits)).toEqual({ ok: true, w: { start: BUDGET_WINDOW_MS, frames: 1, bytes: 4 } });
    expect(charge({ start: 50_000, frames: 999, bytes: 0 }, 10, 4, limits)).toEqual({ ok: true, w: { start: 10, frames: 1, bytes: 4 } });
  });
  it('documented numbers', () => {
    expect([BUDGET_WINDOW_MS, BUDGET_FRAMES, BUDGET_BYTES]).toEqual([10_000, 256, 4 * 1024 * 1024]);
    expect([SERVER_BUDGET_FRAMES, SERVER_BUDGET_BYTES]).toEqual([256 * MAX_DEVICES, 4 * 1024 * 1024 * MAX_DEVICES]);
  });
});

describe('close generation (review R3-1)', () => {
  const now = 1_000_000;
  it('parses an optional uint32 gen >= 1 and ignores unknown fields', () => {
    expect(parseControl('{"op":"close","conn":5,"gen":3,"x":1}', now)).toEqual({ op: 'close', conn: 5, gen: 3 });
    expect(parseControl('{"op":"close","conn":5}', now)).toEqual({ op: 'close', conn: 5 });
  });
  it('a present but invalid gen makes the whole message malformed', () => {
    for (const g of ['0', '-1', '1.5', '"1"', 'null', '4294967296', 'true']) {
      expect(parseControl(`{"op":"close","conn":5,"gen":${g}}`, now)).toBeNull();
    }
  });
});
