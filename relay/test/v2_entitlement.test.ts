// Entitlement on the v2 route (docs/V6_RELAY_TLS_V2.md section 13, item 6). The v2 room is its own Durable Object
// (`v2:<id>`) and its serverId is the one derived from the host CA, so the entitlement token must name THAT id.
// These tests pin: a token for the v2 id binds a v2 server; a token for another id (the host's v1 id included) is
// refused; a v2 room that is not bound refuses devices; the v1 room of the same id string is a different room
// with its own entitlement.
import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import { Client, dev, freshServerId, http } from './helpers';
import { DEVICE_MARKER_V2 } from '../src/proto';

const b64u = (b: ArrayBuffer | Uint8Array) =>
  btoa(String.fromCharCode(...new Uint8Array(b instanceof Uint8Array ? b : new Uint8Array(b)))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

async function keypair() {
  const kp = (await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify'])) as CryptoKeyPair;
  return { priv: kp.privateKey, pub: b64u((await crypto.subtle.exportKey('raw', kp.publicKey)) as ArrayBuffer) };
}

async function mint(priv: CryptoKey, sid: string) {
  const now = Math.floor(Date.now() / 1000);
  const payload = b64u(new TextEncoder().encode(JSON.stringify({ sid, tier: 'starter', exp: now + 400 * 86400, iat: now, maxDevices: 3 })));
  const sig = await crypto.subtle.sign({ name: 'Ed25519' }, priv, new TextEncoder().encode('aiagent.entitlement.v1\n' + payload));
  return `v1.${payload}.${b64u(sig)}`;
}

const room = (v2: boolean, id: string) => env.RELAY.get(env.RELAY.idFromName(v2 ? `v2:${id}` : id));
async function enforce(v2: boolean, id: string, pub: string) {
  await runInDurableObject(room(v2, id), (inst) => {
    const r = inst as unknown as { env: Record<string, unknown> };
    r.env = { ...r.env, ENTITLEMENT_PUBKEY: pub };
  });
}
const msgs = (c: Client) => c.inbox.filter((m): m is string => typeof m === 'string').map((m) => JSON.parse(m) as Record<string, unknown>);

async function server(path: string) {
  const res = await http(path, { headers: { Upgrade: 'websocket', 'X-Relay-Server-Key': 'a'.repeat(64) } });
  return new Client(res.webSocket!);
}
const device2 = (id: string, d: string) =>
  http(`/v2/device/${id}`, { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': `${DEVICE_MARKER_V2}, aiagent.device.${d}` } });

describe('entitlement on a v2 room', () => {
  it('a token for the v2 id binds the server and then devices connect', async () => {
    const id = freshServerId();
    const { priv, pub } = await keypair();
    await enforce(true, id, pub);
    expect((await device2(id, dev(1))).status).toBe(403); // not bound yet: no entitlement
    const s = await server(`/v2/server/${id}`);
    s.ws.send(JSON.stringify({ op: 'register', token: await mint(priv, id) }));
    await s.until(() => msgs(s).some((m) => m.op === 'bound'));
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await device2(id, dev(1))).status).toBe(101);
  });

  it('a token for another id is refused, with the reason', async () => {
    const id = freshServerId();
    const { priv, pub } = await keypair();
    await enforce(true, id, pub);
    const s = await server(`/v2/server/${id}`);
    s.ws.send(JSON.stringify({ op: 'register', token: await mint(priv, freshServerId()) })); // e.g. the host's v1 id
    await s.until(() => msgs(s).some((m) => m.op === 'refused'));
    expect(msgs(s).find((m) => m.op === 'refused')?.reason).toBe('entitlement wrong server');
    expect(s.closed?.code ?? 4403).toBe(4403);
  });

  it('a v2 server with no token is refused when the Worker enforces', async () => {
    const id = freshServerId();
    const { pub } = await keypair();
    await enforce(true, id, pub);
    const s = await server(`/v2/server/${id}`);
    s.ws.send(JSON.stringify({ op: 'register' }));
    await s.until(() => msgs(s).some((m) => m.op === 'refused'));
    expect(msgs(s).find((m) => m.op === 'refused')?.reason).toBe('entitlement required');
  });

  it('the v1 room of the same id string is another room: a v2 entitlement does not open it', async () => {
    const id = freshServerId();
    const { priv, pub } = await keypair();
    await enforce(true, id, pub);
    await enforce(false, id, pub);
    const s2 = await server(`/v2/server/${id}`);
    s2.ws.send(JSON.stringify({ op: 'register', token: await mint(priv, id) }));
    await s2.until(() => msgs(s2).some((m) => m.op === 'bound'));
    s2.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await device2(id, dev(1))).status).toBe(101);
    const v1 = await http(`/v0/device/${id}`, { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': `aiagent.relay.v1, aiagent.device.${dev(1)}` } });
    expect(v1.status).toBe(403);
  });
});
