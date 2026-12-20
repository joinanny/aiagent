// Slice A4, Worker side: the server can take one device out of the allow list at once (op "deny"),
// the relay closes that device's live sockets, and answers {"op":"denied"} so the server can stop retrying.
import { describe, expect, it } from 'vitest';
import { connectDevice, connectServer, dev, freshServerId, Client } from './helpers';
import { parseControl } from '../src/proto';

const nowSec = () => Math.floor(Date.now() / 1000);

async function allowed(id: string, hashes: string[]) {
  const s = (await connectServer(id)).c!;
  s.ws.send(JSON.stringify({ op: 'allow', devices: hashes }));
  for (const h of hashes) await expect.poll(async () => (await connectDevice(id, h)).res.status).toBe(101);
  s.inbox.length = 0; // the open notices of the probes above
  return s;
}

describe('op deny', () => {
  it('removes only that device from the allow list and acknowledges it', async () => {
    const id = freshServerId();
    const s = await allowed(id, [dev(1), dev(2)]);
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(1) }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(403);
    expect((await connectDevice(id, dev(2))).res.status).toBe(101);
    const acks = s.inbox.filter((m) => typeof m === 'string' && JSON.parse(m).op === 'denied').map((m) => JSON.parse(m as string));
    expect(acks).toEqual([{ op: 'denied', device: dev(1) }]);
  });

  it('closes the live sockets of that device with 1008 and no other', async () => {
    const id = freshServerId();
    const s = await allowed(id, [dev(1), dev(2)]);
    let d1!: Client, d2!: Client;
    d1 = (await connectDevice(id, dev(1))).c!;
    d2 = (await connectDevice(id, dev(2))).c!;
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(1) }));
    expect((await d1.waitClosed()).code).toBe(1008);
    await new Promise((r) => setTimeout(r, 100));
    expect(d2.closed).toBeNull();
  });

  it('is idempotent: denying an unknown device is acknowledged too', async () => {
    const id = freshServerId();
    const s = await allowed(id, [dev(1)]);
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(9) }));
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(9) }));
    await s.until(() => s.inbox.length >= 2);
    expect(s.inbox.map((m) => JSON.parse(m as string))).toEqual([
      { op: 'denied', device: dev(9) },
      { op: 'denied', device: dev(9) },
    ]);
    expect((await connectDevice(id, dev(1))).res.status).toBe(101);
  });

  it('a replaced server socket cannot deny', async () => {
    const id = freshServerId();
    const s1 = await allowed(id, [dev(1)]);
    const s2 = (await connectServer(id)).c!;
    try {
      s1.ws.send(JSON.stringify({ op: 'deny', device: dev(1) }));
    } catch {
      /* closed already */
    }
    await new Promise((r) => setTimeout(r, 150));
    expect((await connectDevice(id, dev(1))).res.status).toBe(101);
    void s2;
  });

  it('refuses bad hashes and ambiguous keys (duplicate, case variant) whole', () => {
    const now = nowSec();
    expect(parseControl(JSON.stringify({ op: 'deny', device: dev(1) }), now)).toEqual({ op: 'deny', device: dev(1) });
    expect(parseControl(JSON.stringify({ op: 'deny', device: 'F'.repeat(64) }), now)).toBeNull();
    expect(parseControl(JSON.stringify({ op: 'deny' }), now)).toBeNull();
    expect(parseControl(`{"op":"deny","device":"${dev(1)}","device":"${dev(2)}"}`, now)).toBeNull();
    expect(parseControl(`{"op":"deny","device":"${dev(1)}","DEVICE":"${dev(2)}"}`, now)).toBeNull();
    expect(parseControl(`{"op":"deny","\\u0064evice":"${dev(1)}","device":"${dev(2)}"}`, now)).toBeNull();
    expect(parseControl(`{"op":"deny","Device":"${dev(1)}"}`, now)).toBeNull();
  });

  it('messages apply in order: a deny takes the device out, a later allow can put it back', async () => {
    const id = freshServerId();
    const s = await allowed(id, [dev(1)]);
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(1) }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(403);
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
    await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
  });
});
