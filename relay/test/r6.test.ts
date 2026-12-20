// Round 6 (agy review): pair window on DO-initiated server close, case-exact query refusal,
// the 512 byte offer cap, the generation check in webSocketClose.
import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import { SERVER_BUDGET_FRAMES } from '../src/proto';
import { bytes, connectDevice, connectDeviceQuery, connectServer, dev, deviceProtocols, freshServerId, http } from './helpers';
import { parseDeviceOffer, routeRequest } from '../src/proto';

const nowSec = () => Math.floor(Date.now() / 1000);
const SID = 'a'.repeat(26);

/** A server connection whose client end is never accepted: it does not answer the DO's close (a stalled peer). */
async function stalledServer(id: string) {
  const r = await http(`/v0/server/${id}`, { headers: { Upgrade: 'websocket', 'X-Relay-Server-Key': 'a'.repeat(64) } });
  expect(r.status).toBe(101);
  return env.RELAY.get(env.RELAY.idFromName(id));
}

describe('R6 W-1: the DO closes the server socket itself, the pair window ends', () => {
  const cases: [string, (room: any, sws: WebSocket) => Promise<void>][] = [
    ['control frame too big (1009)', async (room, sws) => room.webSocketMessage(sws, ' '.repeat(9000))],
    ['binary frame too big (1009)', async (room, sws) => room.webSocketMessage(sws, new ArrayBuffer(64 * 1024 + 5))],
    [
      'over the server budget (1013)',
      async (room, sws) => {
        for (let i = 0; i <= SERVER_BUDGET_FRAMES + 1; i++) await room.webSocketMessage(sws, bytes(1, 2, 3));
      },
    ],
  ];
  for (const [name, act] of cases) {
    it(`${name}: an unlisted hash is refused afterwards`, async () => {
      const id = freshServerId();
      const stub = await stalledServer(id);
      await runInDurableObject(stub, async (room, st) => {
        const sws = st.getWebSockets('server')[0];
        await room.webSocketMessage(sws, JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
        await act(room, sws);
        // checked at once: a stalled peer may never deliver the close event
        expect(await st.storage.get('pairUntil')).toBeUndefined();
      });
      expect((await connectDevice(id, dev(3))).res.status).toBe(403);
    });
  }
});

describe('R6 W-6: the device query is refused in every case', () => {
  it('?DEVICE= with a valid offer is 404 in production config', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
    for (const key of ['DEVICE', 'Device', 'dEvIcE']) {
      const res = await http(
        `/v0/device/${id}?${key}=${dev(1)}`,
        { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': deviceProtocols(dev(1)) } },
        { LEGACY_DEVICE_QUERY: undefined },
      );
      expect(res.status, key).toBe(404);
    }
  });

  it('the legacy path is case-exact: only ?device= is taken, ?DEVICE= is not', async () => {
    const u = (q: string) => new URL(`https://x/v0/device/${SID}${q}`);
    expect(routeRequest('GET', u(`?DEVICE=${dev(1)}`), { legacyQuery: true })).toBeNull();
    expect(routeRequest('GET', u(`?DEVICE=${dev(1)}`), { legacyQuery: true, protocols: deviceProtocols(dev(1)) })).toBeNull();
    expect(routeRequest('GET', u(`?device=${dev(1)}`), { legacyQuery: true })).toEqual({ kind: 'device', serverId: SID, device: dev(1) });
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDeviceQuery(id, dev(1), { LEGACY_DEVICE_QUERY: '1' })).res.status).toBe(101);
    const upper = await http(`/v0/device/${id}?DEVICE=${dev(1)}`, { headers: { Upgrade: 'websocket' } }, { LEGACY_DEVICE_QUERY: '1' });
    expect(upper.status).toBe(404);
  });
});

describe('R6: the 512 byte cap on the subprotocol offer', () => {
  const base = `aiagent.relay.v1,aiagent.device.${dev(1)}`;
  // inner padding: a Headers object strips the spaces at the ends of a value
  const padded = (n: number) => `aiagent.relay.v1,${' '.repeat(n - base.length)}aiagent.device.${dev(1)}`;
  it('exactly 512 is read, 513 is refused', () => {
    expect(parseDeviceOffer(padded(512))).toBe(dev(1));
    expect(parseDeviceOffer(padded(513))).toBeNull();
  });
  it('and the Worker answers 404 for 513', async () => {
    const res = await http(`/v0/device/${freshServerId()}`, { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': padded(513) } });
    expect(res.status).toBe(404);
  });
});

describe('R6: a late close of a replaced server socket does not end the new socket pair window', () => {
  it('webSocketClose of generation 1 leaves the window of generation 2', async () => {
    const id = freshServerId();
    const stub = await stalledServer(id);
    // a second connection replaces the first; the first is still listed until its close completes
    const s2 = (await connectServer(id)).c!;
    s2.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    await expect.poll(async () => (await connectDevice(id, dev(5))).res.status).toBe(101);
    await runInDurableObject(stub, async (room) => {
      // the old socket as the runtime would hand it in a late close: its attachment says generation 1
      const old = { deserializeAttachment: () => ({ role: 'server', gen: 1 }), close() {} } as unknown as WebSocket;
      await room.webSocketClose(old, 1000, 'late');
    });
    expect((await connectDevice(id, dev(6))).res.status).toBe(101);
  });
});
