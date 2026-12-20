// Slice W3 review: when the server tells a device something and ends it right away (an ERROR(0, E_REVOKED) frame
// followed by a deny or a close), the device must receive every queued frame, in order, before it sees the close.
import { describe, expect, it } from 'vitest';
import { connectDevice, connectServer, dev, freshServerId, frameToServer } from './helpers';

async function setup() {
  const id = freshServerId();
  const s = (await connectServer(id)).c!;
  s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1)] }));
  await expect.poll(async () => (await connectDevice(id, dev(1))).res.status).toBe(101);
  s.inbox.length = 0;
  const d = (await connectDevice(id, dev(1))).c!;
  await s.until(() => s.inbox.some((m) => typeof m === 'string' && JSON.parse(m).op === 'open'));
  const open = s.inbox.map((m) => (typeof m === 'string' ? JSON.parse(m) : {})).filter((m) => m.op === 'open').pop();
  return { s, d, conn: open.conn as number, gen: open.gen as number };
}
const frames = (n: number) => Array.from({ length: n }, (_, i) => Uint8Array.of(i, 0xaa, 0xbb));

describe('queued frames are delivered before a close or a deny (FIFO)', () => {
  it('frames then deny: the device gets all of them, in order, then close 1008', async () => {
    const { s, d, conn } = await setup();
    for (const f of frames(20)) s.ws.send(frameToServer(conn, f));
    s.ws.send(JSON.stringify({ op: 'deny', device: dev(1) }));
    const closed = await d.waitClosed();
    expect(closed.code).toBe(1008);
    const got = d.inbox.filter((m) => typeof m !== 'string').map((m) => [...new Uint8Array(m as ArrayBuffer)][0]);
    expect(got).toEqual(frames(20).map((f) => f[0]));
  });

  it('frames then close with its gen: the device gets all of them, then the close', async () => {
    const { s, d, conn, gen } = await setup();
    for (const f of frames(20)) s.ws.send(frameToServer(conn, f));
    s.ws.send(JSON.stringify({ op: 'close', conn, gen }));
    await d.waitClosed();
    const got = d.inbox.filter((m) => typeof m !== 'string').map((m) => [...new Uint8Array(m as ArrayBuffer)][0]);
    expect(got).toEqual(frames(20).map((f) => f[0]));
  });
});
