// Relay-side flood budget (QA finding "backpressure ฝั่ง DO ไม่มีเพดาน", 2026-12-03).
// A socket that pushes more than the documented budget in one window is closed with 1013;
// every other socket in the same Durable Object keeps working.
import { describe, expect, it } from 'vitest';
import { env, runInDurableObject } from 'cloudflare:test';
import { BUDGET_BYTES, BUDGET_FRAMES, MAX_FRAME, MAX_QUEUED, SERVER_BUDGET_FRAMES } from '../src/proto';
import { Client, FLOOD_MS, FLOOD_TEST_MS, bytes, connectDevice, connectServer, dev, frameToServer, freshServerId } from './helpers';

const nowSec = () => Math.floor(Date.now() / 1000);

/** A server with two connected devices; returns their connIds as the server saw them. */
async function room() {
  const id = freshServerId();
  const s = (await connectServer(id)).c!;
  s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1), dev(2)] }));
  let d1: Client | undefined;
  await expect.poll(async () => {
    const r = await connectDevice(id, dev(1));
    d1 = r.c;
    return r.res.status;
  }).toBe(101);
  const c1 = (await s.nextJson()).conn as number;
  const d2 = (await connectDevice(id, dev(2))).c!;
  const c2 = (await s.nextJson()).conn as number;
  return { id, s, d1: d1!, c1, d2, c2 };
}

/** Binary frames the server received for one connId (text frames are skipped). */
const framesFor = (s: Client, conn: number) =>
  s.inbox.filter((m) => m instanceof ArrayBuffer && new DataView(m).getUint32(0, false) === conn).length;

/** The second device still reaches the server and the server still reaches it. */
async function secondDeviceWorks(s: Client, d2: Client, c2: number) {
  d2.ws.send(bytes(7, 7));
  await s.until(() => framesFor(s, c2) >= 1);
  s.ws.send(frameToServer(c2, new Uint8Array([8])));
  await d2.until(() => d2.inbox.some((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 8));
  expect(d2.closed).toBeNull();
  expect(s.closed).toBeNull();
}

describe('relay flood budget', () => {
  it('a device sending more than BUDGET_FRAMES in a window is closed with 1013; at most BUDGET_FRAMES reach the server', async () => {
    const { s, d1, c1, d2, c2 } = await room();
    for (let i = 0; i < BUDGET_FRAMES + 50; i++) d1.ws.send(bytes(1));
    expect((await d1.waitClosed(FLOOD_MS)).code).toBe(1013);
    await s.until(() => framesFor(s, c1) >= BUDGET_FRAMES, FLOOD_MS);
    expect(framesFor(s, c1)).toBe(BUDGET_FRAMES);
    await secondDeviceWorks(s, d2, c2);
    expect(framesFor(s, c1)).toBe(BUDGET_FRAMES);
    // The server learns the connection is gone, as for any other close.
    await s.until(() => s.inbox.some((m) => typeof m === 'string' && JSON.parse(m).op === 'closed' && JSON.parse(m).conn === c1));
  }, FLOOD_TEST_MS);

  it('a device sending more than BUDGET_BYTES in a window is closed with 1013', async () => {
    const { s, d1, c1, d2, c2 } = await room();
    const big = new Uint8Array(MAX_FRAME);
    const fit = Math.floor(BUDGET_BYTES / MAX_FRAME);
    for (let i = 0; i < fit + 5; i++) d1.ws.send(big.slice().buffer);
    expect((await d1.waitClosed(FLOOD_MS)).code).toBe(1013);
    await s.until(() => framesFor(s, c1) >= fit, FLOOD_MS);
    await secondDeviceWorks(s, d2, c2);
    expect(framesFor(s, c1)).toBe(fit);
  }, FLOOD_TEST_MS);

  it('a server flooding one (slow) device closes that device with 1013, not the server or the other device', async () => {
    const { s, d1, c1, d2, c2 } = await room();
    for (let i = 0; i < BUDGET_FRAMES + 50; i++) s.ws.send(frameToServer(c1, new Uint8Array([1])));
    expect((await d1.waitClosed(FLOOD_MS)).code).toBe(1013);
    expect(d1.inbox.length).toBeLessThanOrEqual(BUDGET_FRAMES);
    await secondDeviceWorks(s, d2, c2);
  }, FLOOD_TEST_MS);

  it('a device that does not read is closed with 1013 once MAX_QUEUED bytes wait for it, inside the window budget', async () => {
    const { id, s, c1, d2, c2 } = await room();
    // A third device whose end is never read while the server sends to it.
    s.ws.send(JSON.stringify({ op: 'allow', devices: [dev(1), dev(2), dev(3)] }));
    let d3: Client | undefined;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(3));
      d3 = r.c;
      return r.res.status;
    }).toBe(101);
    const c3 = (await s.nextJson()).conn as number;
    expect(c3).not.toBe(c1);
    const stub = env.RELAY.get(env.RELAY.idFromName(id));
    // Stall the reader: the DO side queues while the test does not yield to the client.
    const frames = Math.floor(BUDGET_BYTES / MAX_FRAME) - 1; // inside the 4 MiB window budget
    const state = await runInDurableObject(stub, async (room, st) => {
      const server = st.getWebSockets('server').find((w) => (w.deserializeAttachment() as { gen: number }).gen > 0)!;
      for (let i = 0; i < frames; i++) await room.webSocketMessage(server, frameToServer(c3, new Uint8Array(MAX_FRAME)));
      const w = st.getWebSockets(`c${c3}`)[0];
      return { readyState: w.readyState, queued: (w as unknown as { bufferedAmount?: number }).bufferedAmount };
    });
    // This check needs a runtime that reports bufferedAmount (workerd 1.20261129.1 does; the one
    // under vitest-pool-workers 0.22.0 did not). Elsewhere only the window budget applies.
    expect(typeof state.queued).toBe('number');
    expect(MAX_QUEUED).toBeLessThan(frames * MAX_FRAME);
    expect(state.readyState).not.toBe(WebSocket.OPEN);
    expect((await d3!.waitClosed()).code).toBe(1013);
    expect(d3!.inbox.length).toBeLessThan(frames);
    await secondDeviceWorks(s, d2, c2);
  });

  it('a server over its own budget is closed with 1013', async () => {
    const { id, s } = await room();
    // The flood goes straight into the Durable Object (as r6.test.ts does): over a socket the 2000+ frames take
    // seconds under CPU load, and a flood slower than BUDGET_WINDOW_MS (10 s) would restart the window and never
    // trip the budget. In-process it is one tight loop; the close still reaches the real client socket.
    const stub = env.RELAY.get(env.RELAY.idFromName(id));
    await runInDurableObject(stub, async (room, st) => {
      const server = st.getWebSockets('server').find((w) => (w.deserializeAttachment() as { gen: number }).gen > 0)!;
      for (let i = 0; i < SERVER_BUDGET_FRAMES + 10; i++) await room.webSocketMessage(server, frameToServer(0xfffffff0, new Uint8Array([1])));
    });
    expect((await s.waitClosed(FLOOD_MS)).code).toBe(1013);
  }, FLOOD_TEST_MS);

  it('the window counters live in the socket attachment, so hibernation does not reset them', async () => {
    const { id, s, d1, c1 } = await room();
    for (let i = 0; i < 3; i++) d1.ws.send(bytes(1, 2));
    await s.until(() => framesFor(s, c1) >= 3);
    const stub = env.RELAY.get(env.RELAY.idFromName(id));
    const a = await runInDurableObject(stub, async (_r, st) =>
      st.getWebSockets(`c${c1}`)[0].deserializeAttachment() as { up?: { frames: number; bytes: number } },
    );
    expect(a.up).toMatchObject({ frames: 3, bytes: 6 });
  });

  it('a pairing room with normal echo traffic stays well inside the budget', async () => {
    const id = freshServerId();
    const s = (await connectServer(id)).c!;
    s.ws.send(JSON.stringify({ op: 'pair', until: nowSec() + 60 }));
    let d: Client | undefined;
    await expect.poll(async () => {
      const r = await connectDevice(id, dev(9));
      d = r.c;
      return r.res.status;
    }).toBe(101);
    const conn = (await s.nextJson()).conn as number;
    for (let i = 0; i < 20; i++) {
      d!.ws.send(bytes(i));
      await s.until(() => framesFor(s, conn) >= i + 1);
      s.ws.send(frameToServer(conn, new Uint8Array([i])));
    }
    await d!.until(() => d!.inbox.length >= 20);
    expect(d!.closed).toBeNull();
    expect(s.closed).toBeNull();
  });
});
