import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { parsePairLink } from '../src/link.mjs';
import { createFakeRelay } from './fakerelay.mjs';
import { bundle } from '../build.mjs';

const fake = createFakeRelay();
const good = (o) => fake.link(o);

test('a good link parses and keeps the ticket as 32 bytes', () => {
  const l = parsePairLink(good());
  assert.equal(l.serverId, fake.serverId);
  assert.equal(l.secret.length, 32);
  assert.equal(l.serverPublic.length + l.serverSigningPublic.length, 64);
  assert.equal(l.relayUrl, 'ws://127.0.0.1:9');
  assert.equal(parsePairLink(good().slice(good().indexOf('#'))).serverId, fake.serverId); // fragment only
});

test('bad links are refused and the error repeats no part of the link', () => {
  const g = good();
  const ticket = g.match(/t=(pair_[^&]+)/)[1];
  const cases = [
    g.replace('v=1', 'v=2'), g.replace(/s=[a-z2-7]+/, 's=short'), g.replace(/t=pair_[^&]+/, 't=pair_short'),
    g.replace(/k=[^&]+/, 'k=AAAA'), g.replace('ws://127.0.0.1:9', 'ws://evil.example'),
    g.replace('ws://127.0.0.1:9', 'https://relay.example'),
    g.replace('ws://127.0.0.1:9', 'wss://relay.example/x?y=1'), '', 'x'.repeat(5000),
  ];
  for (const c of cases) {
    assert.throws(() => parsePairLink(c), (e) => e.class === 'bad_link' && !e.message.includes(ticket) && !e.message.includes(fake.serverId));
  }
  assert.equal(parsePairLink(good({ relay: 'wss://relay.example' })).relayUrl, 'wss://relay.example');
});

const bundlePath = fileURLToPath(new URL('../relay-client.js', import.meta.url));

test('the committed relay-client.js is exactly what build.mjs makes from src/', async () => {
  assert.equal(readFileSync(bundlePath, 'utf8'), await bundle(), 'run `cd web/relay && npm ci --ignore-scripts && npm run build` and commit relay-client.js');
});

test('the shipped bundle has no test hooks and no server role, and exposes only the client API', () => {
  const text = readFileSync(bundlePath, 'utf8');
  for (const bad of ['testEphemeral', 'responderIK', 'makeResponder', 'createTestServer', 'sendToken']) assert.ok(!text.includes(bad), bad);
  assert.ok(!/eval\(|new Function|innerHTML|document\.write/.test(text));
  const ctx = vm.createContext({ globalThis: null, console, TextEncoder, TextDecoder, crypto: globalThis.crypto, atob, btoa, setTimeout, clearTimeout, queueMicrotask, URL, URLSearchParams, WebSocket: undefined, indexedDB: undefined });
  ctx.globalThis = ctx;
  vm.runInContext(text, ctx);
  assert.deepEqual(Object.keys(ctx.AiagentRelay).sort(), ['browserStore', 'createRelayClient', 'parsePairLink', 'previewPairLink', 'requireX25519']);
  assert.ok(Object.isFrozen(ctx.AiagentRelay));
});

test('the sources never touch localStorage, sessionStorage, cookies or console', () => {
  for (const f of ['client', 'store', 'channel', 'muxclient', 'link', 'index']) {
    const t = readFileSync(fileURLToPath(new URL(`../src/${f}.mjs`, import.meta.url)), 'utf8');
    assert.ok(!/localStorage|sessionStorage|document\.cookie|console\.|location\.(href|assign)/.test(t), f);
  }
});
