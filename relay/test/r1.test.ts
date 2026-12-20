// Slice R1: where deviceHash travels (ADR 0003), no logging, pair window only while the server says a
// ticket is open, refusal before any frame is forwarded, constant-time hash lookup.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import {
  Client,
  KEY_A,
  bytes,
  connectDevice,
  connectDeviceQuery,
  connectServer,
  dev,
  deviceProtocols,
  frameToServer,
  freshServerId,
  http,
} from './helpers';
import { ctEqualHex, ctIncludes, routeRequest } from '../src/proto';

const nowSec = () => Math.floor(Date.now() / 1000);
const SID = 'a'.repeat(26);

afterEach(() => vi.restoreAllMocks());

describe('deviceHash transport (ADR 0003: Sec-WebSocket-Protocol)', () => {
  it('an allowlisted device connects with the hash in the subprotocol and the URL carries nothing', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    const r = await connectDevice(id, dev(1));
    // the answer selects the fixed marker only: the hash is never echoed back
    expect(r.res.headers.get('Sec-WebSocket-Protocol')).toBe('aiagent.relay.v1');
    expect(JSON.stringify([...r.res.headers])).not.toContain(dev(1));
  });

  it('the query form is refused by default, with or without a subprotocol', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    const noFlag = { LEGACY_DEVICE_QUERY: undefined };
    expect((await connectDeviceQuery(id, dev(1), noFlag)).res.status).toBe(404);
    const both = await http(
      `/v0/device/${id}?device=${dev(1)}`,
      { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': deviceProtocols(dev(1)) } },
      noFlag,
    );
    expect(both.status).toBe(404);
  });

  it('the query form works only behind the explicit LEGACY_DEVICE_QUERY=1 flag (echo and preview tests)', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDeviceQuery(id, dev(1), { LEGACY_DEVICE_QUERY: '1' })).res.status).toBe(101);
    expect((await connectDeviceQuery(id, dev(1), { LEGACY_DEVICE_QUERY: 'true' })).res.status).toBe(404);
  });

  it('a malformed offer is 404 before any Durable Object is touched', async () => {
    const id = freshServerId();
    const h = (p: string | null) => http(`/v0/device/${id}`, { headers: { Upgrade: 'websocket', ...(p === null ? {} : { 'Sec-WebSocket-Protocol': p }) } });
    expect((await h(null)).status).toBe(404);
    expect((await h(`aiagent.device.${dev(1)}`)).status).toBe(404); // no marker
    expect((await h(`aiagent.relay.v1`)).status).toBe(404); // no device
    expect((await h(`aiagent.relay.v1, aiagent.device.${dev(1)}, aiagent.device.${dev(2)}`)).status).toBe(404); // two devices
    expect((await h(`aiagent.relay.v1, aiagent.device.${dev(1)}, aiagent.relay.v1`)).status).toBe(404); // repeated marker
    expect((await h(`aiagent.relay.v1, aiagent.device.${'F'.repeat(64)}`)).status).toBe(404); // upper case
    expect((await h(`aiagent.relay.v1, aiagent.device.${'f'.repeat(63)}`)).status).toBe(404); // short
    expect((await h(`aiagent.relay.v1, other.thing`)).status).toBe(404); // unknown entry
  });

  it('a client-supplied X-Relay-Device header cannot stand in for the offer', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    const r = await http(`/v0/device/${id}`, { headers: { Upgrade: 'websocket', 'X-Relay-Device': dev(1) } });
    expect(r.status).toBe(404);
    // and with a valid offer for another device the header does not override it
    const r2 = await http(`/v0/device/${id}`, {
      headers: { Upgrade: 'websocket', 'X-Relay-Device': dev(1), 'Sec-WebSocket-Protocol': deviceProtocols(dev(2)) },
    });
    expect(r2.status).toBe(403);
  });

  it('routeRequest takes the hash from the offer and ignores the query unless told otherwise', () => {
    const u = (q = '') => new URL(`https://x/v0/device/${SID}${q}`);
    expect(routeRequest('GET', u(), { protocols: deviceProtocols(dev(1)) })).toEqual({ kind: 'device', serverId: SID, device: dev(1) });
    expect(routeRequest('GET', u(`?device=${dev(1)}`))).toBeNull();
    expect(routeRequest('GET', u(`?device=${dev(1)}`), { legacyQuery: true })).toEqual({ kind: 'device', serverId: SID, device: dev(1) });
  });
});

describe('nothing sensitive reaches a log', () => {
  it('no request URL, header or payload reaches console.* during a full connect, relay and close cycle', async () => {
    const spies = (['log', 'info', 'warn', 'error', 'debug', 'trace', 'dir'] as const).map((m) => vi.spyOn(console, m));
    const id = freshServerId();
    const secretPayload = new TextEncoder().encode('PAYLOAD-SECRET-9f3a');
    const s = (await connectServer(id, KEY_A)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(7)] }));
    let d!: Client;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(7));
      if (r.c) d = r.c;
      return r.res.status;
    }).toBe(101);
    expect((await connectDevice(id, dev(8))).res.status).toBe(403); // refusal path
    expect((await connectDeviceQuery(id, dev(7), { LEGACY_DEVICE_QUERY: undefined })).res.status).toBe(404); // legacy refusal
    const open = await s.nextJson();
    d.ws.send(secretPayload);
    await s.until(() => s.inbox.length > 0);
    s.ws.send(frameToServer(Number(open.conn), secretPayload));
    await d.until(() => d.inbox.length > 0);
    s.ws.send(JSON.stringify({ op: 'close', conn: open.conn, gen: open.gen }));
    await d.waitClosed();
    s.ws.close(1000, 'bye');
    const calls = spies.flatMap((sp) => sp.mock.calls).map((c) => JSON.stringify(c));
    expect(calls).toEqual([]);
  });
});

describe('pair window follows the server', () => {
  it('opens by the server op, admits any hash, and closes by the server op', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    expect((await s.nextJson()).op).toBe('open');
    s.ws.send(JSON.stringify({ op: 'pair', until: 0 }));
    await expect.poll(async () => (await connectDevice(id, dev(6))).res.status).toBe(403);
    expect((await connectDevice(id, dev(5))).res.status).toBe(403);
  });

  it('closes by expiry', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    // `until` is whole seconds, so nowSec() + 3 leaves 2 to 3 s: enough to see the window open even when the machine is
    // slow (with + 1 it could end before the first poll got through, the race this replaces). Then wait for the end by
    // condition, not by a fixed sleep.
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 3 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status, { timeout: 15_000 }).toBe(403);
  });

  it('is not honoured once the server is gone: a closed server socket ends the window', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    s.ws.close(1000, 'bye');
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(403);
  });

  it('is not carried over a server reconnect: the new socket must say it is open again', async () => {
    const id = freshServerId();
    const s1 = (await connectServer(id)).c!;
    s1.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    const s2 = (await connectServer(id)).c!;
    expect((await connectDevice(id, dev(6))).res.status).toBe(403);
    s2.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(6))).res.status).toBe(101);
  });

  it('a window longer than 10 minutes, or a replaced server socket, cannot open it', async () => {
    const id = freshServerId();
    const s1 = (await connectServer(id)).c!;
    const s2 = (await connectServer(id)).c!;
    try {
      s1.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 })); // replaced socket
    } catch {
      /* already closed: even better */
    }
    s2.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 601 })); // too long
    await new Promise((r) => setTimeout(r, 200));
    expect((await connectDevice(id, dev(5))).res.status).toBe(403);
  });
});

describe('refusal comes before any frame is forwarded', () => {
  it('a device that is neither allowlisted nor in a pair window gets 403 and the server hears nothing', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    const r = await connectDevice(id, dev(9));
    expect(r.res.status).toBe(403);
    expect(r.c).toBeUndefined(); // no socket exists to send a frame on
    await new Promise((x) => setTimeout(x, 150));
    expect(s.inbox).toEqual([]);
  });

  it('a revoked-by-list device is refused again and the server never saw an open', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    s.inbox.length = 0;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(403);
    s.inbox.length = 0;
    await connectDevice(id, dev(1));
    await new Promise((x) => setTimeout(x, 100));
    expect(s.inbox).toEqual([]);
    void bytes;
    void runInDurableObject;
    void env;
  });
});

describe('hash lookup is not an early-exit oracle', () => {
  it('ctEqualHex compares every character and only equal strings match', () => {
    expect(ctEqualHex(dev(1), dev(1))).toBe(true);
    expect(ctEqualHex(dev(1), dev(2))).toBe(false);
    expect(ctEqualHex('a'.repeat(64), 'a'.repeat(63) + 'b')).toBe(false);
    expect(ctEqualHex('b' + 'a'.repeat(63), 'a'.repeat(64))).toBe(false);
    expect(ctEqualHex('a', 'aa')).toBe(false);
  });
  it('ctIncludes finds the first, last and a missing entry', () => {
    const list = [dev(1), dev(2), dev(3)];
    expect(ctIncludes(list, dev(1))).toBe(true);
    expect(ctIncludes(list, dev(3))).toBe(true);
    expect(ctIncludes(list, dev(4))).toBe(false);
    expect(ctIncludes([], dev(1))).toBe(false);
  });
});
