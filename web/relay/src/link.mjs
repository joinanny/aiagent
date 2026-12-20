// The pairing link. Layout (W2 assumption: phase 0 owns the final one, docs/V6_RELAY_W2_NOTES.md):
//   https://www.joinanny.com/pair#v=1&s=<serverId>&k=<base64url, 64 bytes: X25519 public || Ed25519 public>&t=<pair_ ticket>&r=<relay URL>
// Everything is in the fragment, which a browser never sends to a server. The ticket is the IKpsk2
// pre-shared key and the only secret in it. Errors never repeat any part of the link.
import { RelayError, serverId as relayServerId } from './relay.mjs';

const bad = (why) => {
  throw new RelayError('bad_link', `This pairing link is not valid (${why}).`);
};

const B64URL = /^[A-Za-z0-9_-]+$/;
const ALPHA = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';

// unb64url decodes canonical unpadded base64url of exactly n bytes: the unused trailing bits must be zero, so
// one secret has one spelling.
function unb64url(s, n) {
  if (!B64URL.test(s) || s.length !== Math.ceil((n * 8) / 6)) bad('encoding');
  const out = new Uint8Array(n);
  let acc = 0;
  let bits = 0;
  let o = 0;
  for (const ch of s) {
    acc = (acc << 6) | ALPHA.indexOf(ch);
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out[o++] = (acc >> bits) & 255;
      acc &= (1 << bits) - 1;
    }
  }
  if (acc !== 0) bad('encoding');
  return out;
}

// relayOrigin takes the origin of the link in ONE canonical spelling and nothing else (the same rules as Go's
// PairLinkRelayOrigin, shared vectors in internal/relaycrypto/testdata/pairlink.json):
//   wss://<lower-case DNS name>[:port]  (2+ labels, last label starts with a letter, no xn-- label, no IP literal,
//                                        no trailing dot, port 1..65535 without a leading zero and not 443)
//   ws://localhost:<port>, ws://127.0.0.1:<port>, ws://[::1]:<port>  (a local test Worker; port written, not 80)
// No path (not even '/'), query, credentials, '%', '+', space, control or non-ASCII character. It is parsed by
// hand: the URL class would silently repair spellings (0x7f.1, uppercase, tabs, %2e) into a different host.
function relayOrigin(raw) {
  const m = /^(wss|ws):\/\/(\[::1\]|[a-z0-9.-]+)(?::([0-9]{1,5}))?$/.exec(raw);
  if (!m) bad('relay address');
  const [, scheme, host, port] = m;
  if (port !== undefined && (port[0] === '0' || Number(port) > 65535)) bad('relay address');
  if (scheme === 'ws') {
    if (port === undefined || port === '80' || !['localhost', '127.0.0.1', '[::1]'].includes(host)) bad('relay address');
    return raw;
  }
  if (port === '443' || !dnsName(host)) bad('relay address');
  return raw;
}

function dnsName(h) {
  if (h.length > 253) return false;
  const labels = h.split('.');
  if (labels.length < 2) return false;
  for (const l of labels) {
    if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(l) || l.startsWith('xn--')) return false;
  }
  return /^[a-z]/.test(labels[labels.length - 1]);
}

// A link in its only spelling: [prefix#]v=1&s=..&k=..&t=..&r=.. in this order, no other field, nothing percent
// encoded. The prefix, when there is one, is an origin (https, or http to a loopback host) with an optional
// path of '/' or '/pair'; nothing in it matters except that it is not a way to smuggle anything.
const FIELDS = /^v=1&s=([a-z2-7]{26})&k=([A-Za-z0-9_-]{86})&t=(pair_[A-Za-z0-9_-]{43})&r=([^&#]+)$/;
const PREFIX = /^(?:https:\/\/[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?|http:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::[0-9]{1,5})?)(?:\/|\/pair)?$/;

function fields(input) {
  if (typeof input !== 'string') bad('size');
  const text = input.trim();
  if (text.length > 2048) bad('size');
  if (/[\u0000-\u0020\u007f-\uffff%+\\]/.test(text)) bad('characters');
  const at = text.indexOf('#');
  const prefix = at >= 0 ? text.slice(0, at) : '';
  if (prefix && !PREFIX.test(prefix)) bad('address');
  const m = FIELDS.exec(at >= 0 ? text.slice(at + 1) : text);
  if (!m) bad('fields');
  return m;
}

// parsePairLink takes the whole link, or only its fragment. {expectServerId}: the page's own server id (GET
// /me); a link made for another server is refused, because the relay accepts the first key set to claim a
// server id and nothing else ties the keys in a link to the server that served the page.
export function parsePairLink(input, opts) {
  const m = fields(input);
  const serverId = m[1];
  const keys = unb64url(m[2], 64);
  const serverPublic = keys.slice(0, 32);
  const serverSigningPublic = keys.slice(32);
  if (relayServerId(serverPublic, serverSigningPublic) !== serverId) bad('server id');
  if (opts && 'expectServerId' in opts && opts.expectServerId !== serverId) {
    throw new RelayError('wrong_server', 'This pairing link is for another server.');
  }
  return {
    serverId,
    serverPublic,
    serverSigningPublic,
    secret: unb64url(m[3].slice(5), 32),
    relayUrl: relayOrigin(m[4]),
  };
}

// previewPairLink is what the person is shown before anything is sent: the server id and the relay host. The
// ticket and keys are parsed (to validate the link) and dropped.
export function previewPairLink(input, opts) {
  const l = parsePairLink(input, opts);
  l.secret.fill(0);
  return { serverId: l.serverId, relayHost: l.relayUrl.replace(/^wss?:\/\//, '') };
}
