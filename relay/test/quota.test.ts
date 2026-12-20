// Entitlement and quota enforcement in the room (docs/V6_RELAY_QUOTA.md). With ENTITLEMENT_PUBKEY unset
// nothing changes; with it set a server needs a valid token, devices are capped by it, and the daily live
// minutes and monthly upload bytes are counted. The room reads its Worker variables from its own env, so a
// test sets them on the live instance (and its clock) with runInDurableObject.
import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import { Client, connectDevice, connectServer, dev, freshServerId } from './helpers';

const b64u = (b: ArrayBuffer | Uint8Array) =>
  btoa(String.fromCharCode(...new Uint8Array(b instanceof Uint8Array ? b : new Uint8Array(b)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

async function keypair() {
  const kp = (await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify'])) as CryptoKeyPair;
  return { priv: kp.privateKey, pub: b64u((await crypto.subtle.exportKey('raw', kp.publicKey)) as ArrayBuffer) };
}

async function mint(priv: CryptoKey, o: { sid: string; tier?: string; exp?: number; maxDevices?: number }) {
  const now = Math.floor(Date.now() / 1000);
  const payload = b64u(new TextEncoder().encode(JSON.stringify({ sid: o.sid, tier: o.tier ?? 'starter', exp: o.exp ?? now + 400 * 86400, iat: now, maxDevices: o.maxDevices ?? 3 })));
  const sig = await crypto.subtle.sign({ name: 'Ed25519' }, priv, new TextEncoder().encode('aiagent.entitlement.v1\n' + payload));
  return `v1.${payload}.${b64u(sig)}`;
}

const stub = (id: string) => env.RELAY.get(env.RELAY.idFromName(id));
interface Room { env: Record<string, unknown>; now: () => number }
async function configure(id: string, vars: Record<string, unknown>, clock?: { t: number }) {
  await runInDurableObject(stub(id), (inst) => {
    const r = inst as unknown as Room;
    r.env = { ...r.env, ...vars };
    if (clock) r.now = () => clock.t;
  });
}

const msgs = (c: Client) => c.inbox.filter((m): m is string => typeof m === 'string').map((m) => JSON.parse(m) as Record<string, unknown>);
const settle = () => new Promise((r) => setTimeout(r, 150));

async function enforced(vars: Record<string, unknown> = {}, tok: { tier?: string; maxDevices?: number; exp?: number } = {}) {
  const id = freshServerId();
  const { priv, pub } = await keypair();
  const clock = { t: Date.now() };
  await configure(id, { ENTITLEMENT_PUBKEY: pub, ...vars }, clock);
  const s = (await connectServer(id)).c!;
  s.ws.send(JSON.stringify({ op: 'register', token: await mint(priv, { sid: id, ...tok }) }));
  await s.until(() => msgs(s).some((m) => m.op === 'quota'));
  s.ws.send(JSON.stringify({ op: 'allow', devices: [1, 2, 3, 4].map(dev) }));
  await settle();
  return { id, s, priv, pub, clock };
}

describe('no ENTITLEMENT_PUBKEY: behaves as before', () => {
  it('a register is ignored, nothing is refused and the server hears nothing back', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'register', token: 'v1.junk.junk' }));
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    expect(msgs(s).filter((m) => m.op !== 'open')).toEqual([]);
    expect(s.closed).toBeNull();
  });

  it('PRESENCE_ALWAYS makes the register answer with the Starter schedule', async () => {
    const id = freshServerId();
    await configure(id, { PRESENCE_ALWAYS: '1' });
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'register' }));
    expect(await s.nextJson()).toEqual({ op: 'presence', mode: 'starter' });
  });
});

describe('enforcement on', () => {
  it('refuses a server that sends anything before a valid token (close 4403, clear reason)', async () => {
    const id = freshServerId();
    const { pub } = await keypair();
    await configure(id, { ENTITLEMENT_PUBKEY: pub });
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    expect(await s.waitClosed()).toEqual({ code: 4403, reason: 'entitlement required' });
    expect((await connectDevice(id, dev(1))).res.status).toBe(403);
  });

  it.each([
    ['no token at all', async () => undefined, 'entitlement required'],
    ['junk', async () => 'v1.aaaa.bbbb', 'entitlement invalid'],
  ])('refuses a register with %s', async (_n, mk, reason) => {
    const id = freshServerId();
    const { pub } = await keypair();
    await configure(id, { ENTITLEMENT_PUBKEY: pub });
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'register', token: await mk() }));
    expect(await s.waitClosed()).toEqual({ code: 4403, reason });
    expect(msgs(s)[0]).toEqual({ op: 'refused', reason });
  });

  it('refuses a token for another server, an expired one, and one signed by another key', async () => {
    const { priv, pub } = await keypair();
    const other = await keypair();
    const cases: [string, (id: string) => Promise<string>, string][] = [
      ['other server', (id) => mint(priv, { sid: freshServerId() }), 'entitlement wrong server'],
      ['expired', (id) => mint(priv, { sid: id, exp: Math.floor(Date.now() / 1000) - 5 }), 'entitlement expired'],
      ['other key', (id) => mint(other.priv, { sid: id }), 'entitlement invalid'],
    ];
    for (const [, mk, reason] of cases) {
      const id = freshServerId();
      await configure(id, { ENTITLEMENT_PUBKEY: pub });
      const s = (await connectServer(id)).c!;
      s.ws.send(JSON.stringify({ op: 'register', token: await mk(id) }));
      expect(await s.waitClosed()).toEqual({ code: 4403, reason });
    }
  });

  it('a valid token binds the server: bound, presence by tier and the quota numbers come back', async () => {
    const { s } = await enforced({}, { tier: 'max' });
    expect(msgs(s)).toEqual([
      { op: 'bound' },
      { op: 'presence', mode: 'long' },
      { op: 'quota', minutes: 0, bytes: 0 },
    ]);
  });

  it('caps connected devices by the token maxDevices (429), and frees the slot when one leaves', async () => {
    const { id } = await enforced({}, { maxDevices: 2 });
    const d1 = (await connectDevice(id, dev(1))).c!;
    expect((await connectDevice(id, dev(2))).res.status).toBe(101);
    expect((await connectDevice(id, dev(3))).res.status).toBe(429);
    d1.ws.close(1000, 'bye');
    await d1.waitClosed();
    await expect.poll(async () => (await connectDevice(id, dev(3))).res.status).toBe(101);
  });

  it('refuses devices when the entitlement has expired by the clock', async () => {
    const { id, clock } = await enforced({}, { exp: Math.floor(Date.now() / 1000) + 60 });
    expect((await connectDevice(id, dev(1))).res.status).toBe(101);
    clock.t += 120_000;
    expect((await connectDevice(id, dev(2))).res.status).toBe(403);
  });
});

describe('quota counters', () => {
  const send = (d: Client, n: number) => d.ws.send(new Uint8Array(n).buffer);

  it('counts live minutes while frames flow, closes devices over the limit with a reason, and resets at the UTC day', async () => {
    const { id, s, clock } = await enforced({ QUOTA_MINUTES_PER_DAY: '2' });
    clock.t = Date.parse('2026-12-16T10:00:00Z');
    const d = (await connectDevice(id, dev(1))).c!;
    // a frame every 60 s: each gap is "live", so one minute is counted per frame
    for (let i = 0; i < 3 && !d.closed; i++) {
      send(d, 10);
      clock.t += 60_000;
      await settle();
    }
    expect(await d.waitClosed()).toEqual({ code: 4429, reason: 'quota exceeded: minutes' });
    expect((await connectDevice(id, dev(2))).res.status).toBe(429);
    const q = msgs(s).filter((m) => m.op === 'quota').at(-1)!;
    expect(q.minutes).toBeGreaterThanOrEqual(2);
    clock.t = Date.parse('2026-12-17T00:00:01Z');
    expect((await connectDevice(id, dev(2))).res.status).toBe(101);
  });

  it('does not count idle time (a gap longer than the live window)', async () => {
    const { id, s, clock } = await enforced({ QUOTA_MINUTES_PER_DAY: '1' });
    const d = (await connectDevice(id, dev(1))).c!;
    send(d, 10);
    await settle();
    clock.t += 3_600_000; // an hour of silence: the room slept
    send(d, 10);
    await settle();
    expect(d.closed).toBeNull();
    expect(msgs(s).filter((m) => m.op === 'quota').every((m) => (m.minutes as number) < 1)).toBe(true);
  });

  it('counts upload bytes, closes over the limit, and resets at the UTC month', async () => {
    const { id, s, clock } = await enforced({ QUOTA_UPLOAD_MB_PER_MONTH: '1' });
    clock.t = Date.parse('2026-12-16T10:00:00Z');
    const d = (await connectDevice(id, dev(1))).c!;
    for (let i = 0; i < 20 && !d.closed; i++) {
      send(d, 60_000);
      await settle();
    }
    expect(await d.waitClosed()).toEqual({ code: 4429, reason: 'quota exceeded: upload' });
    expect((await connectDevice(id, dev(2))).res.status).toBe(429);
    const q = msgs(s).filter((m) => m.op === 'quota').at(-1)!;
    expect(q.bytes).toBeGreaterThan(1_000_000);
    clock.t = Date.parse('2027-01-01T00:00:01Z');
    expect((await connectDevice(id, dev(2))).res.status).toBe(101);
  });

  it('takes per-tier numbers from QUOTA_TIERS', async () => {
    const { id } = await enforced({ QUOTA_UPLOAD_MB_PER_MONTH: '1000', QUOTA_TIERS: JSON.stringify({ starter: { uploadMbPerMonth: 0.1 } }) });
    const d = (await connectDevice(id, dev(1))).c!;
    for (let i = 0; i < 5 && !d.closed; i++) {
      send(d, 60_000);
      await settle();
    }
    expect((await d.waitClosed()).reason).toBe('quota exceeded: upload');
  });
});
