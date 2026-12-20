// The live event stream over the relay (slice W3): one GET /events as a long-lived mux stream, parsed as SSE,
// delivered to the app, kept alive by reconnecting with exponential backoff and jitter. A pure state machine:
// the mux, the clock and the random source are passed in, so it is tested without a network or real time.
//
// States (what the panel shows):
//   off           not started, or stopped (sign-out, switch off, tab hidden)
//   opening       dialling / handshaking / waiting for the response head
//   streaming     the server answered 200 and events flow
//   reconnecting  the stream ended or failed; the next try is scheduled (detail.retryInMs)
//   revoked       the SERVER said so (ERROR E_REVOKED inside the Noise session, or HTTP 401/403): stopped for good
//   failed        stopped: not paired, unsupported browser, refused too many times, a route the server does not
//                 have, or too many failures in a row. Only an explicit start() tries again.
//
// What it never does: log, keep a secret (it never sees the token), reconnect after `revoked`, reconnect without a
// delay, or hold more than one stream. stop() clears every timer.
//
// Flow control: bytes of the stream window are credited back only when the consumer has room. The parsed events
// wait in a bounded queue (count and bytes); a reader that stops reading stops the server's stream, and only that
// stream. Over the bound the stream is cancelled and reopened (class `overflow`).
import { createSSEParser } from './sse.mjs';

export const EVENT_DELAYS = Object.freeze({
  baseMs: 1000,        // first retry, doubling
  maxMs: 30000,        // cap (the A6 notes: 1 s doubling, at most 30 s)
  busyFloorMs: 5000,   // after a relay close 1013 (budget): never sooner than this
  stableMs: 10000,     // a stream that lived this long resets the backoff
  idleMs: 75000,       // no byte at all (keepalives arrive every 20 s)
  headMs: 30000,       // no response head
  maxRefused: 3,       // dials refused in a row (a revoked device and a down relay look the same to a browser)
  maxFails: 12,        // failures in a row before giving up
});
export const EVENT_LIMITS = Object.freeze({ maxQueueEvents: 1024, maxQueueBytes: 256 * 1024, lowWater: 32, drainBatch: 64 });
const MIN_RETRY_MS = 250;

export function createEventStream({
  open, onEvent = () => {}, onState = () => {}, onDrop = () => {}, onRevoked = () => {},
  timers = { set: (f, ms) => setTimeout(f, ms), clear: (id) => clearTimeout(id) },
  now = () => Date.now(), random = Math.random, delays = {}, limits = {},
} = {}) {
  const D = { ...EVENT_DELAYS, ...delays };
  const L = { ...EVENT_LIMITS, ...limits };
  let state = 'off';
  let detail = { class: '', retryInMs: 0, attempt: 0 };
  let gen = 0;
  let ctl = null;
  let parser = null;
  let queue = [];
  let queueBytes = 0;
  let owed = 0; // bytes consumed but not yet credited back to the server
  let fails = 0;
  let refused = 0;
  let retryHint = 0;
  let streamingSince = 0;
  let retryT = null, idleT = null, stableT = null, drainT = null;

  const set = (s, cls = '', retryInMs = 0) => {
    state = s;
    detail = { class: cls, retryInMs, attempt: fails };
    onState({ state, ...detail });
  };
  const clearT = () => {
    for (const id of [retryT, idleT, stableT]) if (id !== null) timers.clear(id);
    retryT = idleT = stableT = null;
  };
  // cancel ends the stream and hands back what the page consumed but never credited (the connection window
  // would leak those bytes for good, see review W3 H1)
  const cancel = () => {
    const c = ctl;
    ctl = null;
    if (!c) return;
    try { c.cancel(); } catch { /* the connection is already gone */ }
    giveBack(c);
  };
  const giveBack = (c) => {
    const n = owed;
    owed = 0;
    if (n > 0) { try { c.credit(n); } catch { /* ended */ } }
  };
  const dropQueued = () => {
    if (drainT !== null) { timers.clear(drainT); drainT = null; }
    queue = [];
    queueBytes = 0;
  };
  const armIdle = (ms) => {
    if (idleT !== null) timers.clear(idleT);
    const my = gen;
    idleT = timers.set(() => {
      idleT = null;
      if (my !== gen) return;
      cancel();
      onDrop(); // a connection that went quiet is not trusted again
      retry(state === 'streaming' ? 'idle' : 'head_timeout');
    }, ms);
  };

  // credit returns window to the server once the consumer is nearly caught up
  const credit = () => {
    if (!ctl || owed <= 0 || queue.length >= L.lowWater) return;
    const n = owed;
    owed = 0;
    try { ctl.credit(n); } catch { /* ended */ }
  };
  const drain = () => {
    drainT = null;
    let n = 0;
    while (queue.length && n++ < L.drainBatch) {
      const ev = queue.shift();
      queueBytes -= ev.data.length;
      try { onEvent(ev); } catch { /* a consumer's failure must not end the stream */ }
    }
    credit();
    if (queue.length) drainT = timers.set(drain, 0);
  };
  const schedule = () => { if (drainT === null && queue.length) drainT = timers.set(drain, 0); };

  function terminal(s, cls) {
    gen++;
    cancel();
    clearT();
    dropQueued(); // nothing is delivered to the page once the stream is revoked or stopped
    streamingSince = 0;
    set(s, cls);
  }

  function retry(cls, { busy = false } = {}) {
    gen++;
    cancel();
    clearT();
    if (streamingSince && now() - streamingSince >= D.stableMs) { fails = 0; refused = 0; }
    streamingSince = 0;
    fails++;
    if (fails > D.maxFails) return set('failed', 'gave_up');
    const base = retryHint ? Math.min(D.maxMs, Math.max(MIN_RETRY_MS, retryHint)) : D.baseMs;
    const exp = Math.min(D.maxMs, base * 2 ** (fails - 1));
    let wait = Math.round(exp / 2 + random() * (exp / 2)); // equal jitter: never a herd, never a hot loop
    if (busy) wait = Math.max(wait, Math.round(D.busyFloorMs * (1 + random() * 0.5))); // a floor, with its own jitter
    set('reconnecting', cls, wait);
    const my = gen;
    retryT = timers.set(() => { retryT = null; if (my === gen) attempt(); }, wait);
  }

  // fault: one error from open() or from the stream (session-level errors carry .session = true)
  function fault(e) {
    const cls = e?.class || 'failed';
    if (e?.session) onDrop();
    // 1008 is what the Worker closes a device socket with when the server denies it (relay/src/room.ts deny)
    if (cls === 'revoked' || e?.wsCode === 1008) { terminal('revoked', 'revoked'); onRevoked(); return; }
    if (cls === 'not_paired' || cls === 'unsupported_browser') return terminal('failed', cls);
    if (cls === 'connect') {
      if (++refused >= D.maxRefused) return terminal('failed', 'refused'); // revoked or the relay is down: stop asking
      return retry('connect');
    }
    if (e?.wsCode === 1013) return retry('busy', { busy: true });
    if (cls === 'session_limit') return retry('session_limit'); // lifetime end: the next attempt is a fresh IK
    if (cls === 'stream_error') return retry(e.muxCode === 3 ? 'limit' : e.muxCode === 6 ? 'idle_server' : e.muxCode ? 'server_error' : 'canceled');
    return retry(cls);
  }

  async function attempt() {
    const my = ++gen;
    dropQueued(); // a new stream starts with an empty queue (a full one would overflow its first event again)
    owed = 0;
    parser = createSSEParser({
      onEvent: (ev) => {
        if (queue.length >= L.maxQueueEvents || queueBytes + ev.data.length > L.maxQueueBytes) throw Object.assign(new Error('overflow'), { class: 'overflow' });
        queue.push(ev);
        queueBytes += ev.data.length;
      },
      onRetry: (ms) => { retryHint = ms; },
    });
    owed = 0;
    set('opening');
    const h = {
      onHead(status, head) {
        if (my !== gen) return;
        armIdle(D.idleMs);
        if (status === 200) {
          const ct = head && head.headers && (head.headers['content-type'] || head.headers['Content-Type']);
          if (typeof ct === 'string' && !ct.toLowerCase().startsWith('text/event-stream')) { cancel(); return retry('bad_response'); }
          refused = 0;
          streamingSince = now();
          if (stableT !== null) timers.clear(stableT);
          stableT = timers.set(() => { stableT = null; if (my === gen) { fails = 0; } }, D.stableMs);
          set('streaming');
        } else if (status === 401 || status === 403) {
          cancel();
          terminal('revoked', 'status_' + status);
          onRevoked();
        } else if (status === 429 || status === 408 || status >= 500) {
          cancel();
          retry('status_' + status);
        } else {
          terminal('failed', 'status_' + status); // 400, 404, 405, 501...: asking again will not change the answer
        }
      },
      onData(chunk) {
        if (my !== gen) return;
        armIdle(D.idleMs);
        owed += chunk.length; // credited when the page has room; handed back whole if the stream ends first
        try {
          parser.feed(chunk);
        } catch (e) {
          cancel();
          retry(e?.class || 'parse');
          return;
        }
        credit();
        schedule();
      },
      onEnd() {
        if (my !== gen) return;
        if (ctl) giveBack(ctl);
        retry('ended');
      },
      onError(e) {
        if (my !== gen) return;
        if (ctl) giveBack(ctl);
        ctl = null; // the stream is over on its own
        fault(e);
      },
    };
    let c;
    try {
      c = await open(h);
    } catch (e) {
      if (my !== gen) return;
      return fault(e);
    }
    if (my !== gen) { try { c?.cancel(); } catch { /* gone */ } return; }
    ctl = c;
    if (state === 'opening') armIdle(D.headMs);
    credit();
  }

  return {
    // start opens the stream unless one is already running; after revoked/failed/off it starts from zero.
    start() {
      // revoked stays revoked until rearm() (a new pairing) or a forget: a hidden tab coming back must not dial again
      if (state === 'opening' || state === 'streaming' || state === 'reconnecting' || state === 'revoked') return;
      fails = 0;
      refused = 0;
      retryHint = 0;
      attempt();
    },
    // markRevoked: the server said so some other way (a one-shot GET answered 401/403). Stops the stream for good.
    markRevoked() {
      if (state === 'off') return;
      terminal('revoked', 'revoked');
    },
    // rearm: a new pairing was made, so a revoked stream may be started again
    rearm() {
      if (state === 'revoked') { fails = 0; refused = 0; set('off'); }
    },
    // stop ends everything: CANCEL to the server, every timer cleared, queued events dropped.
    stop() {
      gen++;
      cancel();
      clearT();
      dropQueued();
      owed = 0;
      streamingSince = 0;
      parser = null;
      if (state !== 'off') set('off');
    },
    get state() { return state; },
    get detail() { return detail; },
    get lastEventId() { return parser ? parser.lastEventId : ''; },
  };
}
