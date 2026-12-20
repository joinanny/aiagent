// A WebSocket as a queue of binary messages. Text messages are relay control notes and are ignored.
import { RelayError } from './relay.mjs';

const SUB_RELAY = 'aiagent.relay.v1';
const MAX_QUEUE = 256;

// openChannel dials `${origin}/v0/device/${serverId}` offering the relay subprotocol and the device hash
// (ADR 0003). It rejects when the socket never opens (a refused device looks like this to a browser).
export function openChannel(origin, serverId, deviceHash, WS = globalThis.WebSocket, dialTimeoutMs = 15000) {
  return new Promise((res, rej) => {
    let ws;
    let settled = false;
    const timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      try { ws?.close(); } catch {}
      rej(new RelayError('timeout', 'relay: the connection did not open in time'));
    }, dialTimeoutMs);
    const done = (fn, v) => {
      if (settled) return false;
      settled = true;
      clearTimeout(timer);
      fn(v);
      return true;
    };
    try {
      ws = new WS(`${origin}/v0/device/${serverId}`, [SUB_RELAY, `aiagent.device.${deviceHash}`]);
    } catch {
      done(rej, new RelayError('connect', 'relay: cannot open the connection'));
      return;
    }
    ws.binaryType = 'arraybuffer';
    const queue = [];
    const waiters = [];
    let closed = false;
    let code = 0; // the WebSocket close code the peer sent (1013: the relay's budget), 0 if none
    const closedErr = () => Object.assign(new RelayError('closed', 'relay: connection closed'), code ? { wsCode: code } : {});
    const fail = () => {
      closed = true;
      while (waiters.length) {
        const w = waiters.shift();
        clearTimeout(w.timer);
        w.rej(closedErr());
      }
    };
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') return;
      const b = new Uint8Array(ev.data);
      const w = waiters.shift();
      if (w) { clearTimeout(w.timer); w.res(b); return; }
      queue.push(b);
      if (queue.length > MAX_QUEUE) { fail(); try { ws.close(); } catch {} } // a peer that floods us is cut off
    };
    ws.onclose = (ev) => {
      code = Number.isInteger(ev?.code) ? ev.code : 0;
      fail();
      done(rej, Object.assign(new RelayError('connect', 'relay: the relay refused or dropped the connection'), code ? { wsCode: code } : {}));
    };
    ws.onerror = () => {};
    ws.onopen = () => {
      if (settled) return; // the dial already timed out
      if (ws.protocol !== SUB_RELAY) {
        done(rej, new RelayError('connect', 'relay: unexpected subprotocol'));
        ws.close();
        return;
      }
      done(res, {
        send: (b) => {
          if (closed) throw closedErr();
          ws.send(b);
        },
        recv: (ms = 15000) =>
          queue.length
            ? Promise.resolve(queue.shift())
            : closed
              ? Promise.reject(closedErr())
              : new Promise((r, j) => {
                  const w = { res: r, rej: j, timer: setTimeout(() => { const at = waiters.indexOf(w); if (at >= 0) waiters.splice(at, 1); j(new RelayError('timeout', 'relay: no answer')); }, ms) };
                  waiters.push(w);
                }),
        close: () => { fail(); try { ws.close(); } catch {} },
        get isClosed() { return closed; },
      });
    };
  });
}
