import test from 'node:test';
import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { parsePairLink, previewPairLink } from '../src/link.mjs';
import { serverId } from '../src/relay.mjs';

// PL-M1: a link built by anyone, naming the genuine shared relay but the attacker's own server keys, must not be
// accepted by a page whose own server id (GET /me relayServerId) is another one. The relay's first-key-wins rule
// for a free server id does not protect the page; this check does.
const b64 = (u) => Buffer.from(u).toString('base64url');
function link(x, e, sid = serverId(x, e)) {
  return `v=1&s=${sid}&k=${b64(Buffer.concat([x, e]))}&t=pair_${b64(randomBytes(32))}&r=wss://relay.joinanny.example`;
}

test('PL-M1 a link for another server is refused when the page knows its own server id', () => {
  const own = serverId(randomBytes(32), randomBytes(32));
  const attacker = link(randomBytes(32), randomBytes(32));
  for (const f of [parsePairLink, previewPairLink]) {
    assert.throws(() => f(attacker, { expectServerId: own }), (e) => e.class === 'wrong_server' && !e.message.includes(own));
  }
  // a page that has no relay server id (the server runs no relay) accepts no link at all
  assert.throws(() => parsePairLink(attacker, { expectServerId: '' }), (e) => e.class === 'wrong_server');
});

test('PL-M1 the page\'s own server accepts its link, and the preview names the id and the relay host', () => {
  const x = randomBytes(32), e = randomBytes(32);
  const own = serverId(x, e);
  const p = previewPairLink(link(x, e), { expectServerId: own });
  assert.equal(p.serverId, own);
  assert.equal(p.relayHost, 'relay.joinanny.example');
});

test('PL-M1 a link whose s does not match its own k is refused even with no expectation', () => {
  const x = randomBytes(32), e = randomBytes(32);
  const other = serverId(randomBytes(32), randomBytes(32));
  assert.throws(() => parsePairLink(link(x, e, other)), (err) => err.class === 'bad_link');
});
