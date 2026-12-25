// Pure helpers for relay v0: routing, framing, control messages, attachments.
// No payload is ever inspected here beyond the 4-byte connId prefix.

export const MAX_FRAME = 64 * 1024;
export const MAX_ALLOW = 100;
export const MAX_DEVICES = 8;
export const MAX_PAIR_SECONDS = 600;
/** Server control text cap, checked before JSON.parse. A full 100-entry allow list is about 6.8 KB. */
export const MAX_CONTROL = 8 * 1024;

const SERVER_ID_RE = /^[a-z2-7]{26}$/;
const HASH_RE = /^[0-9a-f]{64}$/;

export const isHash = (s: unknown): s is string => typeof s === 'string' && HASH_RE.test(s);
const isUint32 = (n: unknown): n is number => typeof n === 'number' && Number.isInteger(n) && n >= 0 && n <= 0xffffffff;

/** `v2` is set only on the native TLS route /v2/ (v1 routes keep their old shape). The Worker treats both as opaque bytes. */
export type Route =
  | { kind: 'server'; serverId: string; v2?: true }
  | { kind: 'device'; serverId: string; device: string; v2?: true };

/**
 * deviceHash transport (ADR 0003). A device offers two WebSocket subprotocols: the fixed marker and
 * `aiagent.device.<64 hex>`. The URL carries nothing. The answer selects the marker only, so the hash is
 * never echoed. Anything else in the offer, a repeated marker or a second device entry is refused: one
 * request must never mean two devices.
 */
/** Internal Worker to Durable Object header carrying the device the Worker admitted. Not a client input. */
export const DEVICE_HEADER = 'X-Relay-Device';
export const DEVICE_MARKER = 'aiagent.relay.v1';
/** The v2 (native TLS) route's marker. A v1 marker on a v2 route, or the reverse, is refused. */
export const DEVICE_MARKER_V2 = 'aiagent.relay.v2';
export const markerFor = (version: 1 | 2): string => (version === 2 ? DEVICE_MARKER_V2 : DEVICE_MARKER);
const DEVICE_PREFIX = 'aiagent.device.';

export function parseDeviceOffer(protocols: string | null | undefined, marker: string = DEVICE_MARKER): string | null {
  if (typeof protocols !== 'string' || protocols.length > 512) return null;
  let markers = 0;
  let device: string | null = null;
  for (const raw of protocols.split(',')) {
    const p = raw.trim();
    if (p === marker) markers++;
    else if (p.startsWith(DEVICE_PREFIX) && device === null && isHash(p.slice(DEVICE_PREFIX.length))) device = p.slice(DEVICE_PREFIX.length);
    else return null;
  }
  return markers === 1 ? device : null;
}

export interface RouteOptions {
  /** Value of the Sec-WebSocket-Protocol request header. */
  protocols?: string | null;
  /** Accept the old `?device=` query as well. Only for the echo/preview tests; never the default. */
  legacyQuery?: boolean;
}

/** The path part of a route: which kind and which serverId. The device is decided separately. */
export function routePath(method: string, url: URL): { kind: 'server' | 'device'; serverId: string; version: 1 | 2 } | null {
  if (method !== 'GET') return null;
  const m = /^\/(v0|v2)\/(server|device)\/([^/]+)$/.exec(url.pathname);
  if (!m || !SERVER_ID_RE.test(m[3])) return null;
  return { kind: m[2] as 'server' | 'device', serverId: m[3], version: m[1] === 'v2' ? 2 : 1 };
}

export function routeRequest(method: string, url: URL, opts: RouteOptions = {}): Route | null {
  const r = routePath(method, url);
  if (!r) return null;
  if (r.kind === 'server') return r.version === 2 ? { kind: 'server', serverId: r.serverId, v2: true } : { kind: 'server', serverId: r.serverId };
  // Any spelling of the query key is a hash in the URL (it would end up in logs): refused with or without a
  // valid offer. The legacy path (echo/preview tests only) takes the exact lowercase `device`, never a case variant.
  let exact = 0;
  for (const k of url.searchParams.keys()) {
    if (k.toLowerCase() !== 'device') continue;
    if (k !== 'device') return null;
    exact++;
  }
  if (exact > 0) {
    if (!opts.legacyQuery || exact !== 1 || r.version === 2) return null; // v2 never takes the hash in the URL
    const q = url.searchParams.get('device');
    return isHash(q) ? { kind: 'device', serverId: r.serverId, device: q } : null;
  }
  const device = parseDeviceOffer(opts.protocols, markerFor(r.version));
  if (!device) return null;
  return r.version === 2 ? { kind: 'device', serverId: r.serverId, device, v2: true } : { kind: 'device', serverId: r.serverId, device };
}

/** Equal-length lowercase hex strings, compared without stopping at the first difference. */
export function ctEqualHex(a: string, b: string): boolean {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return diff === 0;
}

/** Whether `list` holds `x`; every entry is compared, so the time does not say where (or whether) it matched. */
export function ctIncludes(list: readonly string[], x: string): boolean {
  let found = 0;
  for (const e of list) found |= ctEqualHex(e, x) ? 1 : 0;
  return found === 1;
}

/** connId (uint32 big endian) + payload, for device to server frames. */
export function prefixFrame(connId: number, payload: ArrayBuffer): ArrayBuffer {
  const out = new Uint8Array(4 + payload.byteLength);
  new DataView(out.buffer).setUint32(0, connId, false);
  out.set(new Uint8Array(payload), 4);
  return out.buffer;
}

export function parseServerFrame(frame: ArrayBuffer): { connId: number; payload: ArrayBuffer } | null {
  if (frame.byteLength < 4) return null;
  return { connId: new DataView(frame).getUint32(0, false), payload: frame.slice(4) };
}

export type Control =
  | { op: 'register'; token?: string }
  | { op: 'allow'; devices: string[] }
  | { op: 'pair'; until: number }
  | { op: 'deny'; device: string }
  | { op: 'close'; conn: number; gen?: number };

const CONTROL_KEYS = new Set(['op', 'devices', 'device', 'until', 'conn', 'gen', 'token']);

/**
 * Top-level keys of a JSON object text that JSON.parse already accepted, decoded (so "\u0067en" is "gen"),
 * in order. Only depth 1 is read: nested objects belong to ignored values. Valid JSON is assumed, so a
 * string starts at a quote and ends at the next unescaped quote.
 */
function topLevelKeys(text: string): string[] {
  const keys: string[] = [];
  let depth = 0;
  let expectKey = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '"') {
      let j = i + 1;
      while (text[j] !== '"') j += text[j] === '\\' ? 2 : 1;
      if (depth === 1 && expectKey) keys.push(JSON.parse(text.slice(i, j + 1)) as string);
      expectKey = false;
      i = j;
    } else if (ch === '{' || ch === '[') {
      depth++;
      expectKey = ch === '{' && depth === 1;
    } else if (ch === '}' || ch === ']') {
      depth--;
    } else if (ch === ',') {
      expectKey = depth === 1;
    }
  }
  return keys;
}

/**
 * R5-2: JSON.parse is case-sensitive and last-key-wins, the Go client's reader is not the same, so a
 * message with a repeated known key, or a known key in another case ("GEN"), could mean two things.
 * Such text is refused whole.
 */
function hasAmbiguousKeys(text: string): boolean {
  const seen = new Set<string>();
  for (const k of topLevelKeys(text)) {
    const lower = k.toLowerCase();
    if (!CONTROL_KEYS.has(lower)) continue;
    if (k !== lower || seen.has(k)) return true;
    seen.add(k);
  }
  return false;
}

/** Server to relay control message. Anything malformed is null (ignored by the caller). */
export function parseControl(text: string, nowSeconds: number): Control | null {
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return null;
  }
  if (hasAmbiguousKeys(text)) return null;
  if (typeof v !== 'object' || v === null || Array.isArray(v)) return null;
  const o = v as Record<string, unknown>;
  switch (o.op) {
    case 'register': {
      // The optional entitlement token (docs/V6_RELAY_QUOTA.md). Never logged; checked later, with the key.
      if (o.token === undefined) return { op: 'register' };
      return typeof o.token === 'string' && o.token.length <= MAX_TOKEN ? { op: 'register', token: o.token } : null;
    }
    case 'allow': {
      if (!Array.isArray(o.devices) || o.devices.length > MAX_ALLOW || !o.devices.every(isHash)) return null;
      return { op: 'allow', devices: [...new Set(o.devices as string[])] };
    }
    case 'pair': {
      const u = o.until;
      if (typeof u !== 'number' || !Number.isInteger(u) || u < 0 || u > nowSeconds + MAX_PAIR_SECONDS) return null;
      return { op: 'pair', until: u };
    }
    case 'deny': {
      // Takes one device out of the allow list at once (A4 revoke); an unknown hash is fine (idempotent).
      return isHash(o.device) ? { op: 'deny', device: o.device } : null;
    }
    case 'close': {
      if (!isUint32(o.conn)) return null;
      if (o.gen === undefined) return { op: 'close', conn: o.conn };
      // 0 is reserved for "absent"; a present but invalid gen must never widen into an id-only close.
      return isUint32(o.gen) && o.gen >= 1 ? { op: 'close', conn: o.conn, gen: o.gen } : null;
    }
    default:
      return null;
  }
}

// Flood budget (see docs/RELAY_V0.md "Flood budget"). The relay cannot rely on the runtime to say
// how much a slow peer has queued, so it counts what it forwards instead: per socket and
// direction, in a fixed window. Going over closes that one socket with 1013 (try again later).
export const BUDGET_WINDOW_MS = 10_000;
/** Per device socket and direction, per window. */
export const BUDGET_FRAMES = 256;
export const BUDGET_BYTES = 4 * 1024 * 1024;
/** The server socket carries every device, so its own budget is the sum of theirs. */
export const SERVER_BUDGET_FRAMES = BUDGET_FRAMES * MAX_DEVICES;
export const SERVER_BUDGET_BYTES = BUDGET_BYTES * MAX_DEVICES;
export const CLOSE_OVER_BUDGET = 1013;
/**
 * Bytes allowed to wait unsent for one device (16 full frames, the Go client's per-connection
 * queue). The window budget alone lets a peer that never reads collect 4 MiB every window, so
 * when the runtime reports `bufferedAmount` the relay also closes a socket whose queue is over this.
 */
export const MAX_QUEUED = 16 * MAX_FRAME;
export const SERVER_MAX_QUEUED = MAX_QUEUED * MAX_DEVICES;

export type Window = { start: number; frames: number; bytes: number };

/**
 * Adds one frame of `bytes` to the window. A window older than BUDGET_WINDOW_MS (or one that
 * starts in the future, after a clock step) restarts. Once over, the socket stays over until the
 * window ends, so frames still in flight after the close are dropped too.
 */
export function charge(
  w: Window | undefined,
  now: number,
  bytes: number,
  limits: { frames: number; bytes: number },
): { ok: boolean; w: Window } {
  const fresh = !w || now < w.start || now - w.start >= BUDGET_WINDOW_MS;
  const next = fresh ? { start: now, frames: 1, bytes } : { start: w.start, frames: w.frames + 1, bytes: w.bytes + bytes };
  return { ok: next.frames <= limits.frames && next.bytes <= limits.bytes, w: next };
}

const isCount = (n: unknown): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0;

function parseWindow(raw: unknown): Window | undefined {
  if (typeof raw !== 'object' || raw === null) return undefined;
  const o = raw as Record<string, unknown>;
  return isCount(o.start) && isCount(o.frames) && isCount(o.bytes)
    ? { start: o.start, frames: o.frames, bytes: o.bytes }
    : undefined;
}

/**
 * Device `gen` is a per-connection generation (uint32, 1..2^32-1, 0 is reserved for "absent"): the relay
 * puts it in `open`/`closed`, the server echoes it in `close`, so a close for connection g never closes
 * a later connection that reused the same connId.
 *
 * Server `gen` is the server generation: only the socket whose gen matches storage `serverGen` may act.
 * `up` counts frames this socket sent to the relay; `down` (devices only) counts frames the relay
 * forwarded to it from the server.
 */
export type Attachment =
  | { role: 'server'; gen: number; up?: Window }
  | { role: 'device'; connId: number; gen?: number; device: string; up?: Window; down?: Window };

/** Validates what deserializeAttachment() returned after hibernation. A malformed window is dropped (restarts). */
export function parseAttachment(raw: unknown): Attachment | null {
  if (typeof raw !== 'object' || raw === null) return null;
  const o = raw as Record<string, unknown>;
  const up = parseWindow(o.up);
  if (o.role === 'server') {
    if (!Number.isSafeInteger(o.gen) || (o.gen as number) <= 0) return null;
    return { role: 'server', gen: o.gen as number, ...(up && { up }) };
  }
  if (o.role === 'device' && isUint32(o.connId) && isHash(o.device)) {
    const down = parseWindow(o.down);
    // gen is absent only on a socket accepted before this field existed (hibernated across a deploy).
    const gen = isUint32(o.gen) && o.gen >= 1 ? { gen: o.gen } : {};
    return { role: 'device', connId: o.connId, ...gen, device: o.device, ...(up && { up }), ...(down && { down }) };
  }
  return null;
}

export const NOSERVER = JSON.stringify({ op: 'noserver' });

// ---- Entitlement token and quota (docs/V6_RELAY_QUOTA.md) -------------------------------------------------------
// The push Worker signs; this Worker only holds the PUBLIC key (variable ENTITLEMENT_PUBKEY). Unset = no enforcement.

export const MAX_TOKEN = 1024;
/** Most devices a token may allow at once (Ultra is 10); without enforcement the old MAX_DEVICES applies. */
export const MAX_DEVICES_PAID = 16;
const ENT_DOMAIN = 'aiagent.entitlement.v1\n';
const TIERS = ['starter', 'max', 'ultra'] as const;
export type Tier = (typeof TIERS)[number];
const isTier = (t: unknown): t is Tier => typeof t === 'string' && (TIERS as readonly string[]).includes(t);

export interface Entitlement {
  sid: string;
  tier: Tier;
  /** Unix seconds. */
  exp: number;
  iat: number;
  maxDevices: number;
}
export type EntitlementResult = { ok: true; ent: Entitlement } | { ok: false; reason: string };

function b64urlDecode(s: string): Uint8Array | null {
  if (!/^[A-Za-z0-9_-]*$/.test(s) || s.length % 4 === 1) return null;
  try {
    const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/'));
    return Uint8Array.from(bin, (c) => c.charCodeAt(0));
  } catch {
    return null;
  }
}

/**
 * Token = "v1." + base64url(payload JSON) + "." + base64url(Ed25519 signature) over
 * "aiagent.entitlement.v1\n" + the payload text exactly as sent. Payload: sid, tier, exp, iat (unix seconds),
 * maxDevices. The signature is checked before the payload is parsed. Never throws; never logs the token.
 */
export async function verifyEntitlement(token: unknown, pubkey: string, serverId: string, nowSec: number): Promise<EntitlementResult> {
  const bad = (reason: string): EntitlementResult => ({ ok: false, reason });
  if (typeof token !== 'string' || token.length > MAX_TOKEN) return bad('malformed');
  const parts = token.split('.');
  if (parts.length !== 3 || parts[0] !== 'v1' || !parts[1] || !parts[2]) return bad('malformed');
  const sig = b64urlDecode(parts[2]);
  const key = b64urlDecode(pubkey);
  if (!sig || sig.length !== 64) return bad('malformed');
  if (!key || key.length !== 32) return bad('bad key');
  let ok = false;
  try {
    const k = await crypto.subtle.importKey('raw', key, { name: 'Ed25519' }, false, ['verify']);
    ok = await crypto.subtle.verify({ name: 'Ed25519' }, k, sig, new TextEncoder().encode(ENT_DOMAIN + parts[1]));
  } catch {
    return bad('bad key');
  }
  if (!ok) return bad('signature');
  const raw = b64urlDecode(parts[1]);
  let o: Record<string, unknown>;
  try {
    o = JSON.parse(new TextDecoder().decode(raw!));
  } catch {
    return bad('malformed');
  }
  const { sid, tier, exp, iat, maxDevices } = o ?? {};
  const int = (n: unknown): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0;
  if (typeof sid !== 'string' || !isTier(tier) || !int(exp) || !int(iat) || !int(maxDevices)) return bad('malformed');
  if (maxDevices < 1 || maxDevices > MAX_DEVICES_PAID || iat > nowSec + 300) return bad('malformed');
  if (sid !== serverId) return bad('wrong server');
  if (exp <= nowSec) return bad('expired');
  return { ok: true, ent: { sid, tier, exp, iat, maxDevices } };
}

export interface QuotaLimits {
  minutesPerDay?: number;
  uploadMbPerMonth?: number;
}

const pos = (v: unknown): number | undefined => {
  const n = typeof v === 'string' && v.trim() !== '' ? Number(v) : typeof v === 'number' ? v : NaN;
  return Number.isFinite(n) && n >= 0 ? n : undefined;
};

/**
 * Limits of one tier from Worker variables: QUOTA_MINUTES_PER_DAY and QUOTA_UPLOAD_MB_PER_MONTH for every tier,
 * QUOTA_TIERS (JSON {"starter":{"minutesPerDay":30,"uploadMbPerMonth":500}}) per tier on top. A value that is not
 * set (or not a number) is "no limit": these are guard rails, set by the operator, never constants here.
 */
export function quotaLimits(env: Record<string, unknown>, tier: Tier): QuotaLimits {
  const out: QuotaLimits = {};
  const m = pos(env.QUOTA_MINUTES_PER_DAY);
  const u = pos(env.QUOTA_UPLOAD_MB_PER_MONTH);
  if (m !== undefined) out.minutesPerDay = m;
  if (u !== undefined) out.uploadMbPerMonth = u;
  if (typeof env.QUOTA_TIERS === 'string') {
    try {
      const t = (JSON.parse(env.QUOTA_TIERS) as Record<string, Record<string, unknown>>)?.[tier];
      const tm = pos(t?.minutesPerDay);
      const tu = pos(t?.uploadMbPerMonth);
      if (tm !== undefined) out.minutesPerDay = tm;
      if (tu !== undefined) out.uploadMbPerMonth = tu;
    } catch {
      /* a broken map is ignored: the plain variables stand */
    }
  }
  return out;
}

/** Live time (ms) today and upload bytes this month, by UTC day and UTC month; `last` is the last activity (ms). */
export interface Usage {
  day: string;
  ms: number;
  month: string;
  bytes: number;
  last: number;
}

export function rollUsage(u: Usage | undefined, nowMs: number): Usage {
  const iso = new Date(nowMs).toISOString();
  const day = iso.slice(0, 10);
  const month = iso.slice(0, 7);
  const base = u ?? { day, ms: 0, month, bytes: 0, last: 0 };
  return { day, ms: base.day === day ? base.ms : 0, month, bytes: base.month === month ? base.bytes : 0, last: base.last };
}

/** "off", the Starter schedule (every 10 min), or the long one (random 90 to 120 min). Without a tier: Starter only if PRESENCE_ALWAYS. */
export type PresenceMode = 'off' | 'starter' | 'long';
export function presenceMode(tier: Tier | undefined, always: boolean): PresenceMode {
  if (tier === 'max' || tier === 'ultra') return 'long';
  if (tier === 'starter') return 'starter';
  return always ? 'starter' : 'off';
}
