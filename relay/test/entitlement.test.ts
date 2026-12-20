// Entitlement token (docs/V6_RELAY_QUOTA.md): the format, the verifier, the quota helpers. The known-answer
// token below is produced by the Go test helper (internal/relayclient/entitlement_signer_test.go) from a public
// test seed; both sides must keep agreeing on it byte for byte.
import { describe, expect, it } from 'vitest';
import { parseControl, presenceMode, quotaLimits, rollUsage, verifyEntitlement } from '../src/proto';

export const KAT_PUB = 'A6EHv_POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg';
export const KAT_TOKEN =
  'v1.eyJzaWQiOiJhYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5eiIsInRpZXIiOiJzdGFydGVyIiwiZXhwIjoyMDAwMDAwMDAwLCJpYXQiOjE3MDAwMDAwMDAsIm1heERldmljZXMiOjN9.7dTcOk0QUYaDCMU4QGaz5qSyvNsCfu-DQ-TJP-mZ_8n_ZoTjtLd2WX2rt7autdWNqx__cEkOjv7fbWuaxZhZAw';
const SID = 'abcdefghijklmnopqrstuvwxyz';
const NOW = 1_800_000_000;

describe('verifyEntitlement known answer (Go signer)', () => {
  it('accepts the token the Go helper signed', async () => {
    const r = await verifyEntitlement(KAT_TOKEN, KAT_PUB, SID, NOW);
    expect(r).toEqual({ ok: true, ent: { sid: SID, tier: 'starter', exp: 2_000_000_000, iat: 1_700_000_000, maxDevices: 3 } });
  });

  it('refuses another serverId, an expired token, a tampered payload or signature, another key', async () => {
    expect(await verifyEntitlement(KAT_TOKEN, KAT_PUB, 'b'.repeat(26), NOW)).toEqual({ ok: false, reason: 'wrong server' });
    expect(await verifyEntitlement(KAT_TOKEN, KAT_PUB, SID, 2_000_000_000)).toEqual({ ok: false, reason: 'expired' });
    const [v, p, s] = KAT_TOKEN.split('.');
    const flip = (x: string) => x.slice(0, 5) + (x[5] === 'A' ? 'B' : 'A') + x.slice(6);
    expect((await verifyEntitlement(`${v}.${flip(p)}.${s}`, KAT_PUB, SID, NOW)).ok).toBe(false);
    expect((await verifyEntitlement(`${v}.${p}.${flip(s)}`, KAT_PUB, SID, NOW)).ok).toBe(false);
    const other = 'A'.repeat(43);
    expect((await verifyEntitlement(KAT_TOKEN, other, SID, NOW)).ok).toBe(false);
  });

  it('refuses malformed input without throwing', async () => {
    for (const t of ['', 'x', 'v1.a', 'v2.a.b', 'v1..', 'v1.a.b.c', 'v1.' + 'a'.repeat(2000) + '.b', 'v1.%%%.%%%']) {
      expect((await verifyEntitlement(t, KAT_PUB, SID, NOW)).ok).toBe(false);
    }
    expect((await verifyEntitlement(KAT_TOKEN, 'not a key', SID, NOW)).ok).toBe(false);
  });
});

describe('control op register', () => {
  it('parses a register with or without a token and refuses a bad one', () => {
    expect(parseControl('{"op":"register","token":"v1.a.b"}', 0)).toEqual({ op: 'register', token: 'v1.a.b' });
    expect(parseControl('{"op":"register"}', 0)).toEqual({ op: 'register' });
    expect(parseControl('{"op":"register","token":5}', 0)).toBeNull();
    expect(parseControl(`{"op":"register","token":"${'a'.repeat(1100)}"}`, 0)).toBeNull();
    expect(parseControl('{"op":"register","token":"a","TOKEN":"b"}', 0)).toBeNull();
  });
});

describe('quota helpers', () => {
  it('reads limits from the variables; the tier map wins; nothing set means no limit', () => {
    expect(quotaLimits({}, 'starter')).toEqual({});
    expect(quotaLimits({ QUOTA_MINUTES_PER_DAY: '60', QUOTA_UPLOAD_MB_PER_MONTH: '500' }, 'max')).toEqual({ minutesPerDay: 60, uploadMbPerMonth: 500 });
    const tiers = JSON.stringify({ starter: { minutesPerDay: 30 }, ultra: { minutesPerDay: 600, uploadMbPerMonth: 9000 } });
    const env = { QUOTA_MINUTES_PER_DAY: '60', QUOTA_UPLOAD_MB_PER_MONTH: '500', QUOTA_TIERS: tiers };
    expect(quotaLimits(env, 'starter')).toEqual({ minutesPerDay: 30, uploadMbPerMonth: 500 });
    expect(quotaLimits(env, 'ultra')).toEqual({ minutesPerDay: 600, uploadMbPerMonth: 9000 });
    expect(quotaLimits(env, 'max')).toEqual({ minutesPerDay: 60, uploadMbPerMonth: 500 });
    expect(quotaLimits({ QUOTA_MINUTES_PER_DAY: 'abc', QUOTA_TIERS: '{bad' }, 'max')).toEqual({});
  });

  it('resets the day counter at UTC midnight and the byte counter at the UTC month', () => {
    const t = (iso: string) => Date.parse(iso);
    const u = { day: '2026-12-16', ms: 5000, month: '2026-12', bytes: 700, last: 1 };
    expect(rollUsage(u, t('2026-12-16T23:59:59Z'))).toEqual(u);
    expect(rollUsage(u, t('2026-12-17T00:00:00Z'))).toEqual({ day: '2026-12-17', ms: 0, month: '2026-12', bytes: 700, last: 1 });
    expect(rollUsage(u, t('2027-01-01T00:00:00Z'))).toEqual({ day: '2027-01-01', ms: 0, month: '2027-01', bytes: 0, last: 1 });
    expect(rollUsage(undefined, t('2026-12-16T10:00:00Z'))).toEqual({ day: '2026-12-16', ms: 0, month: '2026-12', bytes: 0, last: 0 });
  });

  it('picks the presence schedule: by tier, else Starter only when PRESENCE_ALWAYS is set', () => {
    expect(presenceMode('starter', false)).toBe('starter');
    expect(presenceMode('max', false)).toBe('long');
    expect(presenceMode('ultra', false)).toBe('long');
    expect(presenceMode(undefined, false)).toBe('off');
    expect(presenceMode(undefined, true)).toBe('starter');
  });
});
