import worker from '../src/index';
import { env } from 'cloudflare:test';

export const SERVER_ID = 'abcdefghijklmnopqrstuvwxyz'.slice(0, 26).replace(/[^a-z2-7]/g, 'a');
export const KEY_A = 'a'.repeat(64);
export const KEY_B = 'b'.repeat(64);
export const dev = (n: number) => n.toString(16).padStart(64, '0');

/** A fresh random serverId per test so Durable Objects never share state. */
export function freshServerId(): string {
  const alphabet = 'abcdefghijklmnopqrstuvwxyz234567';
  const r = crypto.getRandomValues(new Uint8Array(26));
  return [...r].map((b) => alphabet[b % 32]).join('');
}

export async function http(path: string, init: RequestInit = {}, envOverride: Record<string, unknown> = {}): Promise<Response> {
  return worker.fetch(new Request('https://relay.test' + path, init), { ...env, ...envOverride } as never);
}

/** The subprotocol offer a device makes (R1, ADR 0003): a fixed marker plus one device entry. */
export const deviceProtocols = (device: string) => `aiagent.relay.v1, aiagent.device.${device}`;

/**
 * How long a test waits for the relay to finish a flood of ~2000 frames. Under CPU load the Durable
 * Object handles about 3 ms per frame (measured: 2058 frames took 6.5 to 8 s with 4 busy loops on a
 * machine at load 30), so the default 3 s of `until` is a coin flip there. The wait is on a condition,
 * so a healthy run still returns at once; this is only the failure bound. Use it with a per-test timeout
 * above it (`it(name, fn, FLOOD_TEST_MS)`).
 */
export const FLOOD_MS = 30_000;
export const FLOOD_TEST_MS = 60_000;

export class Client {
  ws: WebSocket;
  inbox: (string | ArrayBuffer)[] = [];
  closed: { code: number; reason: string } | null = null;
  private waiters: (() => void)[] = [];

  constructor(ws: WebSocket) {
    this.ws = ws;
    ws.binaryType = 'arraybuffer';
    ws.accept();
    ws.addEventListener('message', (e: MessageEvent) => {
      this.inbox.push(e.data as string | ArrayBuffer);
      this.wake();
    });
    ws.addEventListener('close', (e: CloseEvent) => {
      this.closed = { code: e.code, reason: e.reason };
      this.wake();
    });
  }

  private wake() {
    const w = this.waiters;
    this.waiters = [];
    w.forEach((f) => f());
  }

  async until(cond: () => boolean, ms = 3000): Promise<void> {
    const end = Date.now() + ms;
    while (!cond()) {
      if (Date.now() > end) throw new Error('timeout waiting for condition');
      await new Promise<void>((r) => {
        this.waiters.push(r);
        setTimeout(r, 50);
      });
    }
  }

  async next(): Promise<string | ArrayBuffer> {
    await this.until(() => this.inbox.length > 0);
    return this.inbox.shift()!;
  }

  async nextJson(): Promise<Record<string, unknown>> {
    const m = await this.next();
    if (typeof m !== 'string') throw new Error('expected text frame');
    return JSON.parse(m);
  }

  async waitClosed(ms = 3000): Promise<{ code: number; reason: string }> {
    await this.until(() => this.closed !== null, ms);
    return this.closed!;
  }
}

export async function connectServer(serverId: string, key: string | null = KEY_A): Promise<{ res: Response; c?: Client }> {
  const headers: Record<string, string> = { Upgrade: 'websocket' };
  if (key !== null) headers['X-Relay-Server-Key'] = key;
  const res = await http(`/v0/server/${serverId}`, { headers });
  if (res.status !== 101) return { res };
  return { res, c: new Client(res.webSocket!) };
}

/** A device connecting the way the clients do: hash in the Sec-WebSocket-Protocol offer, nothing in the URL. */
export async function connectDevice(serverId: string, device: string): Promise<{ res: Response; c?: Client }> {
  const res = await http(`/v0/device/${serverId}`, {
    headers: { Upgrade: 'websocket', 'Sec-WebSocket-Protocol': deviceProtocols(device) },
  });
  if (res.status !== 101) return { res };
  return { res, c: new Client(res.webSocket!) };
}

/** The legacy transport (hash in the query). Only works while the Worker has LEGACY_DEVICE_QUERY=1. */
export async function connectDeviceQuery(
  serverId: string,
  device: string,
  envOverride: Record<string, unknown> = {},
): Promise<{ res: Response; c?: Client }> {
  const res = await http(`/v0/device/${serverId}?device=${device}`, { headers: { Upgrade: 'websocket' } }, envOverride);
  if (res.status !== 101) return { res };
  return { res, c: new Client(res.webSocket!) };
}

export function bytes(...n: number[]): ArrayBuffer {
  return new Uint8Array(n).buffer;
}

export function frameToServer(conn: number, payload: Uint8Array): ArrayBuffer {
  const out = new Uint8Array(4 + payload.length);
  new DataView(out.buffer).setUint32(0, conn, false);
  out.set(payload, 4);
  return out.buffer;
}
