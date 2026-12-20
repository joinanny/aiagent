import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import {
  KEY_A,
  KEY_B,
  bytes,
  connectDevice,
  connectServer,
  dev,
  frameToServer,
  freshServerId,
  http,
} from './helpers';

const nowSec = () => Math.floor(Date.now() / 1000);

describe('routing and validation', () => {
  it('bad paths are 404 before any Durable Object is touched', async () => {
    for (const p of ['/', '/v0/server/short', '/v0/server/' + 'A'.repeat(26), '/v0/device/' + 'a'.repeat(26), '/v9/x']) {
      expect((await http(p, { headers: { Upgrade: 'websocket' } })).status).toBe(404);
    }
  });
  it('a valid route without an Upgrade header is 426', async () => {
    const id = freshServerId();
    expect((await http(`/v0/server/${id}`, { headers: { 'X-Relay-Server-Key': KEY_A } })).status).toBe(426);
  });
});

describe('server key (trust on first use)', () => {
  it('missing or malformed key is 401', async () => {
    const id = freshServerId();
    expect((await connectServer(id, null)).res.status).toBe(401);
    expect((await connectServer(id, 'xyz')).res.status).toBe(401);
  });
  it('a different key after the first is 401, the same key is accepted', async () => {
    const id = freshServerId();
    const first = await connectServer(id, KEY_A);
    expect(first.res.status).toBe(101);
    expect((await connectServer(id, KEY_B)).res.status).toBe(401);
    expect((await connectServer(id, KEY_A)).res.status).toBe(101);
  });
  it('stores only the SHA-256, never the key', async () => {
    const id = freshServerId();
    await connectServer(id, KEY_A);
    const stub = env.RELAY.get(env.RELAY.idFromName(id));
    const stored = await runInDurableObject(stub, async (_i, state) => state.storage.get<string>('serverKeyHash'));
    const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(KEY_A));
    const hex = [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
    expect(stored).toBe(hex);
    expect(stored).not.toBe(KEY_A);
  });
  it('a second server socket replaces the first, which closes with 4000', async () => {
    const id = freshServerId();
    const s1 = (await connectServer(id)).c!;
    const s2 = (await connectServer(id)).c!;
    expect((await s1.waitClosed()).code).toBe(4000);
    expect(s2.closed).toBeNull();
  });
});

describe('device admission', () => {
  it('not on the allow list and no pairing window is 403', async () => {
    const id = freshServerId();
    await connectServer(id);
    expect((await connectDevice(id, dev(1))).res.status).toBe(403);
  });
  it('the allow list admits, and a new list replaces the old one', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(2)] }));
    await expect.poll(async () => (await connectDevice(id, dev(2))).res.status).toBe(101);
    expect((await connectDevice(id, dev(1))).res.status).toBe(403);
  });
  it('an oversize allow list is ignored and keeps the previous list', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    const big = Array.from({ length: 101 }, (_, i) => dev(1000 + i));
    s.ws.send(JSON.stringify({ op: 'allow', devices: big }));
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1), dev(3)] })); // later message proves ordering
    await expect.poll(async () => (await connectDevice(id, dev(3))).res.status).toBe(101);
    expect((await connectDevice(id, dev(1000))).res.status).toBe(403);
  });
  it('the pairing window admits anyone, then a past until closes it', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() - 1 }));
    await expect.poll(async () => (await connectDevice(id, dev(6))).res.status).toBe(403);
  });
  it('the pairing window expires on its own', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    // whole seconds: + 3 leaves 2 to 3 s to see the window open on a slow machine (+ 1 could end before the first poll)
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 3 }));
    await expect.poll(async () => (await connectDevice(id, dev(7))).res.status).toBe(101);
    await expect.poll(async () => (await connectDevice(id, dev(8))).res.status, { timeout: 15_000 }).toBe(403);
  });
  it('a pair window beyond now+600 is ignored', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 3600 }));
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(9)] }));
    await expect.poll(async () => (await connectDevice(id, dev(9))).res.status).toBe(101);
    expect((await connectDevice(id, dev(10))).res.status).toBe(403);
  });
  it('the 9th device is 429', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(100))).res.status).toBe(101);
    for (let i = 1; i < 8; i++) expect((await connectDevice(id, dev(100 + i))).res.status).toBe(101);
    expect((await connectDevice(id, dev(200))).res.status).toBe(429);
  });
});

describe('forwarding', () => {
  async function setup() {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1), dev(2)] }));
    let d1;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(1));
      if (r.c) d1 = r.c;
      return r.res.status;
    }).toBe(101);
    const open1 = await s.nextJson();
    expect(open1).toMatchObject({ op: 'open', device: dev(1) });
    return { id, s, d1: d1!, c1: open1.conn as number };
  }

  it('device to server is prefixed with connId, server to device is stripped', async () => {
    const { id, s, d1, c1 } = await setup();
    d1.ws.send(bytes(1, 2, 3));
    const got = (await s.next()) as ArrayBuffer;
    const v = new DataView(got);
    expect(v.getUint32(0, false)).toBe(c1);
    expect([...new Uint8Array(got, 4)]).toEqual([1, 2, 3]);

    s.ws.send(frameToServer(c1, new Uint8Array([7, 7])));
    expect([...new Uint8Array((await d1.next()) as ArrayBuffer)]).toEqual([7, 7]);

    // second device gets a different connId and does not see device one's traffic
    const d2 = (await connectDevice(id, dev(2))).c!;
    const open2 = await s.nextJson();
    expect(open2.conn).not.toBe(c1);
    s.ws.send(frameToServer(open2.conn as number, new Uint8Array([9])));
    expect([...new Uint8Array((await d2.next()) as ArrayBuffer)]).toEqual([9]);
    expect(d1.inbox.length).toBe(0);
  });

  it('unknown connId from the server is dropped silently', async () => {
    const { s, d1, c1 } = await setup();
    s.ws.send(frameToServer(c1 + 1000, new Uint8Array([1])));
    s.ws.send(frameToServer(c1, new Uint8Array([2])));
    expect([...new Uint8Array((await d1.next()) as ArrayBuffer)]).toEqual([2]);
  });

  it('device close is reported as closed, and server close op closes the device', async () => {
    const { s, d1, c1 } = await setup();
    s.ws.send(JSON.stringify({ op: 'close', conn: c1 }));
    await d1.waitClosed();
    expect(await s.nextJson()).toMatchObject({ op: 'closed', conn: c1, gen: expect.any(Number) });
  });

  it('device closing itself is reported to the server', async () => {
    const { s, d1, c1 } = await setup();
    d1.ws.close(1000, 'bye');
    expect(await s.nextJson()).toMatchObject({ op: 'closed', conn: c1, gen: expect.any(Number) });
  });

  it('no server connected: device is told noserver and frames are dropped', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    let d: import('./helpers').Client | undefined;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(1));
      d = r.c;
      return r.res.status;
    }).toBe(101);
    s.ws.close(1000, 'gone');
    await s.waitClosed();
    // the server socket may need a moment to leave the DO's list
    d!.inbox.length = 0;
    await expect.poll(async () => {
      d!.ws.send(bytes(1));
      await new Promise((r) => setTimeout(r, 100));
      return d!.inbox.some((m) => typeof m === 'string' && JSON.parse(m).op === 'noserver');
    }).toBe(true);
  });

  it('a device that connects while no server is present gets noserver at once', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    // An allowlisted device may connect while the server is away (a pair window may not: see r1.test.ts).
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    s.ws.close(1000, 'gone');
    await s.waitClosed();
    let d: import('./helpers').Client | undefined;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(1));
      d = r.c;
      return r.res.status;
    }).toBe(101);
    expect(await d!.nextJson()).toEqual({ op: 'noserver' });
  });

  it('a reconnecting server is told about devices that are still open', async () => {
    const { id, s, d1, c1 } = await setup();
    const s2 = (await connectServer(id)).c!;
    expect(await s2.nextJson()).toMatchObject({ op: 'open', conn: c1, device: dev(1) });
    d1.ws.send(bytes(5));
    expect(((await s2.next()) as ArrayBuffer).byteLength).toBe(5);
  });
});

describe('frame size', () => {
  it('a device frame over 64 KiB closes with 1009; exactly 64 KiB passes', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    let d: import('./helpers').Client | undefined;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(1));
      d = r.c;
      return r.res.status;
    }).toBe(101);
    await s.nextJson();
    d!.ws.send(new Uint8Array(65536).buffer);
    expect(((await s.next()) as ArrayBuffer).byteLength).toBe(65536 + 4);
    d!.ws.send(new Uint8Array(65537).buffer);
    expect((await d!.waitClosed()).code).toBe(1009);
  });
  it('a server frame over 64 KiB (plus the 4 byte prefix) closes the server with 1009', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(new Uint8Array(65536 + 5).buffer);
    expect((await s.waitClosed()).code).toBe(1009);
  });
});

describe('heartbeat and hibernation-safe state', () => {
  it('text ping is answered with pong by the auto response', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send('ping');
    expect(await s.next()).toBe('pong');
  });
  it('socket metadata lives in attachments and counters in storage', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    const stub = env.RELAY.get(env.RELAY.idFromName(id));
    const info = await runInDurableObject(stub, async (_i, state) => ({
      server: state.getWebSockets('server').map((w) => w.deserializeAttachment()),
      device: state.getWebSockets('device').map((w) => w.deserializeAttachment()),
      next: await state.storage.get<number>('nextConnId'),
      pair: await state.storage.get<number>('pairUntil'),
    }));
    // The one control message the server sent is counted in its flood window.
    expect(info.server).toEqual([{ role: 'server', gen: 1, up: { start: expect.any(Number), frames: 1, bytes: expect.any(Number) } }]);
    expect(info.device).toEqual([{ role: 'device', connId: expect.any(Number), gen: expect.any(Number), device: dev(1) }]);
    expect(info.next).toBeGreaterThan(info.device[0].connId);
    expect(info.pair).toBeGreaterThan(nowSec());
  });
});
