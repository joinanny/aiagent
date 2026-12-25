// Route /v2/ (native TLS 1.3, docs/V6_RELAY_TLS_V2.md). The Worker only forwards opaque bytes; it never
// terminates TLS. These tests pin: the route and its marker, isolation from the v1 room, byte-exact forwarding.
import { describe, expect, it } from 'vitest';
import { Client, dev, frameToServer, freshServerId, http } from './helpers';
import { DEVICE_MARKER, DEVICE_MARKER_V2, parseDeviceOffer, routeRequest } from '../src/proto';

const v2Offer = (device: string) => `${DEVICE_MARKER_V2}, aiagent.device.${device}`;

async function server2(id: string, key = 'a'.repeat(64)) {
  const res = await http(`/v2/server/${id}`, { headers: { Upgrade: 'websocket', 'X-Relay-Server-Key': key } });
  return { res, c: res.status === 101 ? new Client(res.webSocket!) : undefined };
}
async function device2(id: string, device: string, protocols = v2Offer(device)) {
  const res = await http(`/v2/device/${id}`, { headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': protocols } });
  return { res, c: res.status === 101 ? new Client(res.webSocket!) : undefined };
}
async function allow(s: Client, ...devices: string[]) {
  s.ws.send(JSON.stringify({ op: 'allow', devices }));
}

describe('v2 route parsing', () => {
  const u = (p: string) => new URL('https://relay.test' + p);
  const id = 'a'.repeat(26);
  it.each([
    ['server', `/v2/server/${id}`, null, { kind: 'server', serverId: id, v2: true }],
    ['device with the v2 marker', `/v2/device/${id}`, v2Offer(dev(1)), { kind: 'device', serverId: id, device: dev(1), v2: true }],
    ['device with the v1 marker', `/v2/device/${id}`, `${DEVICE_MARKER}, aiagent.device.${dev(1)}`, null],
    ['v1 route with the v2 marker', `/v0/device/${id}`, v2Offer(dev(1)), null],
    ['v1 route still works', `/v0/device/${id}`, `${DEVICE_MARKER}, aiagent.device.${dev(1)}`, { kind: 'device', serverId: id, device: dev(1) }],
    ['v2 device hash in the query', `/v2/device/${id}?device=${dev(1)}`, v2Offer(dev(1)), null],
    ['unknown version', `/v3/server/${id}`, null, null],
  ])('%s', (_n, path, protocols, want) => {
    expect(routeRequest('GET', u(path), { protocols, legacyQuery: true })).toEqual(want);
  });
  it('both markers in one offer are refused', () => {
    expect(parseDeviceOffer(`${DEVICE_MARKER_V2}, ${DEVICE_MARKER}, aiagent.device.${dev(1)}`, DEVICE_MARKER_V2)).toBeNull();
  });
});

describe('v2 forwarding', () => {
  it('forwards device bytes to the server with the connId prefix, unchanged, and the reverse', async () => {
    const id = freshServerId();
    const s = (await server2(id)).c!;
    await allow(s, dev(1));
    let d: Client | undefined;
    await expect.poll(async () => ((d = (await device2(id, dev(1))).c), d !== undefined)).toBe(true);
    const open = await s.nextJson();
    expect(open.op).toBe('open');
    // A TLS 1.3 ClientHello-looking record plus noise: the Worker must not look at it.
    const hello = new Uint8Array([0x16, 0x03, 0x01, 0x00, 0x05, 0x01, 0x00, 0x00, 0x01, 0xff, 0x00, 0x7f, 0x80]);
    d!.ws.send(hello);
    const got = (await s.next()) as ArrayBuffer;
    expect(new Uint8Array(got)).toEqual(new Uint8Array(frameToServer(open.conn as number, hello)));
    const back = new Uint8Array([0x17, 0x03, 0x03, 0x00, 0x02, 0xde, 0xad]);
    s.ws.send(frameToServer(open.conn as number, back));
    expect(new Uint8Array((await d!.next()) as ArrayBuffer)).toEqual(back);
  });

  it('the device is answered with the v2 marker, never the v1 marker', async () => {
    const id = freshServerId();
    const s = (await server2(id)).c!;
    await allow(s, dev(1));
    let res: Response | undefined;
    await expect.poll(async () => ((res = (await device2(id, dev(1))).res), res.status)).toBe(101);
    expect(res!.headers.get('Sec-WebSocket-Protocol')).toBe(DEVICE_MARKER_V2);
  });

  it('a device not on the allow list is 403, and a v1 marker on /v2/ is 404', async () => {
    const id = freshServerId();
    await server2(id);
    expect((await device2(id, dev(1))).res.status).toBe(403);
    expect((await device2(id, dev(1), `${DEVICE_MARKER}, aiagent.device.${dev(1)}`)).res.status).toBe(404);
  });

  it('v1 and v2 rooms for the same serverId do not share state or sockets', async () => {
    const id = freshServerId();
    const s2 = (await server2(id)).c!;
    await allow(s2, dev(1));
    await expect.poll(async () => (await device2(id, dev(1))).res.status).toBe(101);
    // The v1 room of the same id has no server and an empty allow list.
    const v1 = await http(`/v0/device/${id}`, {
      headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': `${DEVICE_MARKER}, aiagent.device.${dev(1)}` },
    });
    expect(v1.status).toBe(403);
    // A v1 server for that id can bind its own key without disturbing the v2 server.
    const v1s = await http(`/v0/server/${id}`, { headers: { Upgrade: 'websocket', 'X-Relay-Server-Key': 'b'.repeat(64) } });
    expect(v1s.status).toBe(101);
    expect(s2.closed).toBeNull();
  });

  it('a v2 server needs the server key like v1', async () => {
    const id = freshServerId();
    const res = await http(`/v2/server/${id}`, { headers: { Upgrade: 'websocket' } });
    expect(res.status).toBe(401);
    expect((await http(`/v2/server/${id}`, { headers: { 'X-Relay-Server-Key': 'a'.repeat(64) } })).status).toBe(426);
  });

  it('a device frame over 64 KiB closes with 1009 on v2 as well', async () => {
    const id = freshServerId();
    const s = (await server2(id)).c!;
    await allow(s, dev(1));
    let d: Client | undefined;
    await expect.poll(async () => ((d = (await device2(id, dev(1))).c), d !== undefined)).toBe(true);
    d!.ws.send(new Uint8Array(64 * 1024 + 1));
    expect((await d!.waitClosed()).code).toBe(1009);
  });
});
