// A fake relay + server for node tests: a WebSocket class that talks to the JS test server role directly.
// It speaks the real wire (PAIR_M1/M2 framing, IK, DATA frames, mux) so the client code under test is the
// shipped code; only the network is replaced.
import { x25519 } from '@noble/curves/ed25519.js';
import { ed25519 } from '@noble/curves/ed25519.js';
import { createTestServer } from './testserver.mjs';
import { serverId as mkServerId, mux, Kind, deviceHash } from '../src/relay.mjs';

const b64u = (b) => Buffer.from(b).toString('base64url');
const enc = new TextEncoder();

export function createFakeRelay({ token = 'TEST-TOKEN-0123456789', body = { hello: 'snapshot' }, answer403 = false, answer404 = false, eventsStatus: eventsStatus0 = 200 } = {}) {
  let eventsStatus = eventsStatus0;
  const sPriv = x25519.utils.randomSecretKey();
  const sPub = x25519.getPublicKey(sPriv);
  const edPub = ed25519.getPublicKey(ed25519.utils.randomSecretKey());
  const serverId = mkServerId(sPub, edPub);
  const ticket = x25519.utils.randomSecretKey(); // 32 random bytes
  const allowed = []; // device public keys
  const state = { pairWindow: true, sasShown: null, revoked: false, sent: [], opened: 0, tokenSeen: [], eventOpens: 0, cancels: 0, credits: 0, dials: 0, liveStreams: [], routesAsked: [] };
  let psk = ticket;
  const mkServer = () => createTestServer({ staticPrivate: sPriv, serverId, allow: (pub) => allowed.some((p) => p.length === pub.length && p.every((x, i) => x === pub[i])) && !state.revoked, psk });
  let pending = null; // {srv-acc, confirmFrame}
  const conns = new Set();

  class FakeWS {
    constructor(url, protocols) {
      this.url = url;
      this.protocols = protocols;
      this.protocol = '';
      this.binaryType = 'arraybuffer';
      this.kind = null;
      this.session = null;
      const path = new URL(url.replace(/^ws/, 'http')).pathname;
      this.okPath = path === `/v0/device/${serverId}`;
      state.dials++;
      queueMicrotask(() => this.#open());
      conns.add(this);
    }
    async #open() {
      const hash = (this.protocols[1] || '').replace('aiagent.device.', '');
      this.hash = hash;
      const known = allowed.some((p) => deviceHash(p) === hash) && !state.revoked;
      this.known = known;
      if (!this.okPath || (!known && !state.pairWindow)) {
        this.onclose?.({ code: 1006 });
        return;
      }
      this.protocol = 'aiagent.relay.v1';
      this.onopen?.({});
    }
    send(bytes) {
      state.sent.push(bytes.slice());
      this.#handle(bytes).catch(() => this.close());
    }
    #push(b) {
      queueMicrotask(() => this.onmessage?.({ data: b.buffer.slice(b.byteOffset, b.byteOffset + b.length) }));
    }
    async #handle(b) {
      if (!this.kind) {
        if (b.length === 98 && b[0] === 1 && b[1] === 1) {
          if (!state.pairWindow) return this.close();
          state.pairWindow = false; // the ticket is taken by the first message, win or lose
          const srv = mkServer();
          const acc = await srv.acceptPairing(b.subarray(2));
          this.kind = 'pair';
          this.acc = acc;
          this.devPub = null;
          this.#push(Uint8Array.from([1, 2, ...acc.message2]));
        } else if (b.length === 96) {
          const srv = mkServer();
          const acc = await srv.acceptReconnect(b);
          this.kind = 'ik';
          this.session = acc.session;
          this.#push(acc.message2);
        } else return this.close();
        return;
      }
      if (this.kind === 'pair') {
        pending = { conn: this, frame: b };
        return;
      }
      const f = mux.decode(this.session.openData(b));
      if (f.kind === Kind.CANCEL) { state.cancels++; this.streams?.delete(f.streamId); state.liveStreams = state.liveStreams.filter((x) => !(x.conn === this && x.id === f.streamId)); return; }
      if (f.kind === Kind.WINDOW_UPDATE) { if (f.streamId) state.credits += new DataView(f.body.buffer, f.body.byteOffset, 4).getUint32(0, false); return; }
      if (f.kind !== Kind.HEADERS) return;
      const req = JSON.parse(new TextDecoder().decode(f.body));
      state.tokenSeen.push(req.headers?.['X-Aiagent-Token']);
      state.routesAsked.push(req.path);
      if (req.path === '/events') {
        state.eventOpens++;
        const sendE = (frame) => this.#push(this.session.sealData(mux.encode(frame)));
        if (eventsStatus !== 200) { sendE({ kind: Kind.HEADERS, streamId: f.streamId, flags: 1, body: enc.encode(JSON.stringify({ status: eventsStatus })) }); return; }
        if (req.headers?.['X-Aiagent-Token'] !== token) { sendE({ kind: Kind.HEADERS, streamId: f.streamId, flags: 1, body: enc.encode(JSON.stringify({ status: 403 })) }); return; }
        sendE({ kind: Kind.HEADERS, streamId: f.streamId, body: enc.encode(JSON.stringify({ status: 200, headers: { 'content-type': 'text/event-stream' } })) });
        state.liveStreams.push({ conn: this, id: f.streamId, send: sendE });
        return;
      }
      state.opened++;
      const ok = !answer403 && !answer404 && req.headers?.['X-Aiagent-Token'] === token && ['/me', '/snapshot'].includes(req.path) && req.method === 'GET';
      const payload = enc.encode(JSON.stringify(ok ? { path: req.path, ...body } : { code: 'AIAGENT_RELAY_ROUTE' }));
      const send = (frame) => this.#push(this.session.sealData(mux.encode(frame)));
      send({ kind: Kind.HEADERS, streamId: f.streamId, body: enc.encode(JSON.stringify({ status: ok ? 200 : answer403 ? 403 : 404 })) });
      send({ kind: Kind.DATA, streamId: f.streamId, flags: 1, body: payload });
    }
    close() {
      conns.delete(this);
      state.liveStreams = state.liveStreams.filter((x) => x.conn !== this);
      queueMicrotask(() => this.onclose?.({ code: 1000 }));
    }
  }

  return {
    FakeWS, serverId, state, token,
    link: ({ badTicket = false, relay = 'ws://127.0.0.1:9' } = {}) => {
      const t = badTicket ? x25519.utils.randomSecretKey() : ticket;
      const k = new Uint8Array(64);
      k.set(sPub);
      k.set(edPub, 32);
      return `https://www.joinanny.com/pair#v=1&s=${serverId}&k=${b64u(k)}&t=pair_${b64u(t)}&r=${relay}`;
    },
    // the owner types the digits at the server: right ones mint the token and send it as the first Noise
    // frame, wrong ones close the connection and mint nothing
    async ownerTypes(sas) {
      const c = pending.conn;
      try {
        const session = await c.acc.complete(pending.frame, sas);
        allowed.push(c.acc.remoteStatic);
        c.kind = 'done';
        const frame = session.seal(enc.encode(JSON.stringify({ ok: true, token, deviceId: 'dev-test-1' })));
        queueMicrotask(() => c.onmessage?.({ data: frame.buffer.slice(frame.byteOffset, frame.byteOffset + frame.length) }));
        return true;
      } catch {
        c.close();
        return false;
      }
    },
    allowDevice: (pub) => allowed.push(pub),
    setEventsStatus: (n) => { eventsStatus = n; },
    // the server side of the live streams: each helper acts on every open /events stream
    events: {
      raw: (bytes) => { for (const x of state.liveStreams) x.send({ kind: Kind.DATA, streamId: x.id, body: typeof bytes === 'string' ? enc.encode(bytes) : bytes }); },
      push(name, data) { this.raw(`event: ${name}\ndata: ${data}\n\n`); },
      end: () => { for (const x of state.liveStreams) x.send({ kind: Kind.DATA, streamId: x.id, flags: 1, body: new Uint8Array(0) }); state.liveStreams = []; },
      streamError: (code) => { for (const x of state.liveStreams) x.send({ kind: Kind.ERROR, streamId: x.id, body: Uint8Array.of(0, 0, 0, code) }); state.liveStreams = []; },
      sessionError: (code) => { for (const x of state.liveStreams) x.send({ kind: Kind.ERROR, streamId: 0, body: Uint8Array.of(0, 0, 0, code) }); },
      get count() { return state.liveStreams.length; },
    },
    // close every socket the way a relay would (code is what the page sees)
    dropAll: (code = 1006) => { for (const c of [...conns]) { conns.delete(c); queueMicrotask(() => c.onclose?.({ code })); } },
    revoke: () => { state.revoked = true; for (const c of conns) c.close(); },
    allowedKeys: allowed,
    conns,
  };
}
