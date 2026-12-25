// aiagent relay v0 Worker: validates the path, applies a per-IP connection limit,
// then hands the upgrade to the Durable Object of that serverId.
// Dummy/test payloads only. NOT end-to-end encrypted. Never logs payloads.
import { DEVICE_HEADER, routeRequest } from './proto';
import type { RelayRoom } from './room';

export { RelayRoom } from './room';

export interface RateLimiter {
  limit(o: { key: string }): Promise<{ success: boolean }>;
}

export interface Env {
  RELAY: DurableObjectNamespace<RelayRoom>;
  /** Required. Typed optional only so a missing binding is handled (503), not crashed on. */
  CONNECT_LIMIT?: RateLimiter;
  /** "1" lets a device send its hash in the URL query (echo/preview tests). Unset in production: ADR 0003. */
  LEGACY_DEVICE_QUERY?: string;
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const route = routeRequest(request.method, new URL(request.url), {
      protocols: request.headers.get('Sec-WebSocket-Protocol'),
      legacyQuery: env.LEGACY_DEVICE_QUERY === '1',
    });
    if (!route) return new Response('not found', { status: 404 });
    if (request.headers.get('Upgrade')?.toLowerCase() !== 'websocket') {
      return new Response('websocket upgrade required', { status: 426 });
    }
    // Fails closed: no per-IP limit, no Durable Object. A missing binding or a
    // limiter error refuses the upgrade; clients retry with backoff.
    const ip = request.headers.get('CF-Connecting-IP') ?? 'unknown';
    let ok: boolean;
    try {
      if (!env.CONNECT_LIMIT) throw new Error('no CONNECT_LIMIT binding');
      ok = (await env.CONNECT_LIMIT.limit({ key: ip })).success === true;
    } catch {
      return new Response('connection limit unavailable', { status: 503, headers: { 'Retry-After': '30' } });
    }
    if (!ok) return new Response('too many connections', { status: 429, headers: { 'Retry-After': '60' } });
    // The Durable Object is only reachable through here. The device it admits is the one decided above,
    // passed in a header that is set (or removed) on every request, never taken from the client.
    const inner = new Request(request);
    inner.headers.delete(DEVICE_HEADER);
    if (route.kind === 'device') inner.headers.set(DEVICE_HEADER, route.device);
    // v1 and v2 never share a room: the v2 (native TLS) room is a separate Durable Object, so a rollout can run both
    // for the same serverId without one route's allow list, pair window or key ever touching the other's.
    const name = route.v2 ? `v2:${route.serverId}` : route.serverId;
    return env.RELAY.get(env.RELAY.idFromName(name)).fetch(inner);
  },
} satisfies ExportedHandler<Env>;
