import type { RateLimiter } from '../src/index';
import type { RelayRoom } from '../src/room';

declare global {
  namespace Cloudflare {
    interface Env {
      RELAY: DurableObjectNamespace<RelayRoom>;
      CONNECT_LIMIT: RateLimiter;
    }
  }
}
export {};
