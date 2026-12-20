// The client end of the mux over one Noise session: one request at a time (GET only), with the
// receive window credited as data is consumed and PING answered. Streams, windows and limits follow
// docs/V6_RELAY_PHASE1.md 4.3 and internal/relaymux. The response head is the JSON {status, ...}.
import { mux, Kind, FLAG_END_STREAM, RelayError } from './relay.mjs';

const MAX_RESPONSE = 4 * 1024 * 1024;
const u32 = (n) => Uint8Array.of(n >>> 24, (n >>> 16) & 255, (n >>> 8) & 255, n & 255);
const enc = new TextEncoder();
const dec = new TextDecoder();

export function createMuxClient(session, channel, { responseTimeoutMs = 30000 } = {}) {
  let nextStream = 1;
  let dead = null;
  const streams = new Map(); // streamId -> {onFrame(f), fail(e)}: one GET at a time plus at most one event stream
  let chain = Promise.resolve();
  let eventStream = false;

  const send = (frame) => channel.send(session.sealData(mux.encode(frame)));
  const die = (e) => {
    if (dead) return;
    dead = e;
    try { e.session = true; } catch { /* frozen */ } // tells a stream's owner that the whole connection failed, not just its stream
    session.close();
    channel.close();
    const all = [...streams.values()];
    streams.clear();
    for (const h of all) h.fail(e);
  };
  // credit returns receive window to the server, for the connection and for one stream (late credit for a
  // stream the server already closed is harmless: internal/relaymux onWindowUpdateLocked).
  const credit = (streamId, n) => {
    if (n <= 0) return;
    send({ kind: Kind.WINDOW_UPDATE, streamId: 0, body: u32(n) });
    if (streamId) send({ kind: Kind.WINDOW_UPDATE, streamId, body: u32(n) });
  };
  // the server's session-level ERROR code (plan 4.5): 5 E_REVOKED, 3 E_LIMIT (session lifetime reached, or a queue overflow)
  const sessionError = (f) => {
    const code = new DataView(f.body.buffer, f.body.byteOffset, 4).getUint32(0, false);
    const cls = code === 5 ? 'revoked' : code === 3 ? 'session_limit' : 'server_error';
    const e = new RelayError(cls, 'relay: the server ended the session');
    e.muxCode = code;
    return e;
  };

  (async () => {
    try {
      for (;;) {
        const f = mux.decode(session.openData(await channel.recv(24 * 3600 * 1000)));
        if (f.kind === Kind.PING) send({ kind: Kind.PONG, streamId: 0, body: f.body });
        else if (f.kind === Kind.PONG || f.kind === Kind.WINDOW_UPDATE) continue;
        else if (f.kind === Kind.ERROR && f.streamId === 0) throw sessionError(f);
        else if (streams.has(f.streamId)) streams.get(f.streamId).onFrame(f);
        else if (f.kind === Kind.DATA && f.body.length) credit(0, f.body.length); // a stream we cancelled: its bytes still used connection window
      }
    } catch (e) {
      die(e instanceof RelayError ? e : new RelayError('closed', 'relay: connection closed'));
    }
  })();

  // get sends one GET and resolves {status, body: Uint8Array}. headers carry the X-Aiagent-Token.
  const get = (path, headers) => {
    const run = () =>
      new Promise((res, rej) => {
        if (dead) return rej(dead);
        const streamId = nextStream;
        nextStream += 2;
        const r = { status: undefined, chunks: [], size: 0 };
        const finish = () => { clearTimeout(timer); streams.delete(streamId); };
        const timer = setTimeout(() => {
          try { send({ kind: Kind.CANCEL, streamId }); } catch {}
          streams.delete(streamId);
          rej(new RelayError('timeout', 'relay: no answer in time'));
        }, responseTimeoutMs);
        const bad = (e) => { finish(); rej(e); die(e); };
        streams.set(streamId, {
          fail: (e) => { clearTimeout(timer); rej(e); },
          onFrame(f) {
            if (f.kind === Kind.HEADERS) {
              try { r.status = JSON.parse(dec.decode(f.body)).status; } catch { return bad(new RelayError('bad_response', 'relay: bad response head')); }
              if (!Number.isInteger(r.status)) return bad(new RelayError('bad_response', 'relay: bad response head'));
            } else if (f.kind === Kind.DATA) {
              r.size += f.body.length;
              if (r.size > MAX_RESPONSE) return bad(new RelayError('oversize', 'relay: response too large'));
              r.chunks.push(f.body.slice());
              if (f.body.length) credit(f.flags & FLAG_END_STREAM ? 0 : streamId, f.body.length); // END: the stream is closed, only the connection gets it back
            } else if (f.kind === Kind.CANCEL || f.kind === Kind.ERROR) {
              finish();
              return rej(new RelayError('stream_error', 'relay: the server ended the request'));
            }
            if (f.flags & FLAG_END_STREAM && (f.kind === Kind.HEADERS || f.kind === Kind.DATA)) {
              finish();
              if (r.status === undefined) return rej(new RelayError('bad_response', 'relay: response without a head'));
              const body = new Uint8Array(r.size);
              let o = 0;
              for (const c of r.chunks) { body.set(c, o); o += c.length; }
              res({ status: r.status, body });
            }
          },
        });
        try {
          send({ kind: Kind.HEADERS, streamId, flags: FLAG_END_STREAM, body: enc.encode(JSON.stringify({ method: 'GET', path, headers })) });
        } catch (e) {
          finish();
          rej(e instanceof RelayError ? e : new RelayError('closed', 'relay: connection closed'));
        }
      });
    const p = chain.then(run, run);
    chain = p.catch(() => {});
    return p;
  };

  // openStream starts one long-lived GET (SSE, slice W3) and hands the body to the caller chunk by chunk. At most
  // ONE such stream per connection (a tab holds one /events). The receive window is NOT credited here: the caller
  // calls handle.credit(n) when it has consumed n bytes, so a reader that stops reading stops the server's
  // stream, and only that stream (the connection window is larger than one stream window).
  // h: {onHead(status, head), onData(Uint8Array), onEnd(), onError(RelayError)}. Each callback runs at most once
  // after the stream ends; cancel() sends CANCEL and silences them.
  function openStream(path, headers, h) {
    if (dead) throw dead;
    if (eventStream) throw new RelayError('too_many_streams', 'relay: one event stream per connection');
    const streamId = nextStream;
    nextStream += 2;
    eventStream = true;
    let over = false;
    let gotHead = false;
    const end = () => { over = true; eventStream = false; streams.delete(streamId); };
    const ctl = {
      cancel() {
        if (over) return;
        end();
        try { send({ kind: Kind.CANCEL, streamId }); } catch {}
      },
      // after the stream is over the bytes still belong to the connection window: credit it there only
      credit(n) { if (!dead) { try { credit(over ? 0 : streamId, n); } catch {} } },
      get ended() { return over; },
    };
    streams.set(streamId, {
      fail: (e) => { if (over) return; end(); h.onError(e); },
      onFrame(f) {
        if (over) return;
        try {
          if ((f.kind === Kind.HEADERS) === gotHead && (f.kind === Kind.HEADERS || f.kind === Kind.DATA)) {
            // DATA before the head, or a second head: the stream is broken, and its bytes still cost connection window
            if (f.body.length) credit(0, f.body.length);
            ctl.cancel();
            return h.onError(new RelayError('bad_response', 'relay: frame out of order on the stream'));
          }
          if (f.kind === Kind.HEADERS) {
            gotHead = true;
            let head;
            try { head = JSON.parse(dec.decode(f.body)); } catch { head = null; }
            if (!head || !Number.isInteger(head.status)) { ctl.cancel(); return h.onError(new RelayError('bad_response', 'relay: bad response head')); }
            h.onHead(head.status, head);
          } else if (f.kind === Kind.DATA) {
            if (f.body.length) h.onData(f.body.slice());
          } else if (f.kind === Kind.CANCEL || f.kind === Kind.ERROR) {
            const e = new RelayError('stream_error', 'relay: the server ended the stream');
            if (f.kind === Kind.ERROR) e.muxCode = new DataView(f.body.buffer, f.body.byteOffset, 4).getUint32(0, false);
            end();
            return h.onError(e);
          }
          if (!over && f.flags & FLAG_END_STREAM && (f.kind === Kind.HEADERS || f.kind === Kind.DATA)) { end(); h.onEnd(); }
        } catch (e) {
          // a handler must not break the connection; the stream ends and the caller is told
          if (!over) { ctl.cancel(); }
        }
      },
    });
    try {
      send({ kind: Kind.HEADERS, streamId, flags: FLAG_END_STREAM, body: enc.encode(JSON.stringify({ method: 'GET', path, headers })) });
    } catch (e) {
      end();
      throw e instanceof RelayError ? e : new RelayError('closed', 'relay: connection closed');
    }
    return ctl;
  }
  return { get, openStream, close: () => die(new RelayError('closed', 'relay: connection closed')), get dead() { return dead; } };
}
