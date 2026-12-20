import test from 'node:test';
import assert from 'node:assert/strict';
import { parsePairLink, previewPairLink } from '../src/link.mjs';
const K='AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyAhIiMkJSYnKCkqKywtLi8wMTIzNDU2Nzg5Ojs8PT4_QA';
// build from the first valid vector
import { readFileSync } from 'node:fs';
const v = JSON.parse(readFileSync(new URL('../../../internal/relaycrypto/testdata/pairlink.json', import.meta.url)));
const base = v.valid[0].fragment;
const ok = (f) => { try { return parsePairLink(f); } catch (e) { return null; } };
test('PL-1 percent-encoded spelling of the canonical fragment is refused (one secret, one spelling)', () => {
  const pe = base.replace('&t=pair_', '&t=pair%5F').replace('&r=wss', '&r=%77ss');
  assert.equal(ok(pe), null, 'parser accepted a percent-encoded spelling the Go encoder never emits');
});
test('PL-2 uppercase/dotted/default-port relay spellings are refused (canonical only)', () => {
  for (const r of ['wss://RELAY.example.com', 'wss://relay.example.com:443', 'wss://relay.example.com.', 'wss://relay.example.com/', 'wss://relay.example.com\\']) {
    const f = base.replace(/&r=.*$/, '&r=' + r);
    assert.equal(ok(f), null, 'accepted ' + r);
  }
});
test('PL-3 homograph/IDN host is refused', () => {
  for (const r of ['wss://rеlay.example.com', 'wss://münchen.example', 'wss://relay.example.com%2eevil.com']) {
    const f = base.replace(/&r=.*$/, '&r=' + r);
    assert.equal(ok(f), null, 'accepted ' + r);
  }
});
test('PL-4 plus sign / space / newline / NUL in values refused', () => {
  for (const x of ['&t=pair_AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8+', '&x= 1', '&\n', '\u0000']) {
    assert.equal(ok(base + x), null, JSON.stringify(x));
  }
});
test('PL-5 unknown extra parameter is refused', () => {
  assert.equal(ok(base + '&z=1'), null);
});
test('PL-6 fixed order enforced', () => {
  const parts = base.split('&'); const sw = [parts[0], parts[2], parts[1], ...parts.slice(3)].join('&');
  assert.equal(ok(sw), null);
});
test('PL-7 prefix: http/odd prefix with fragment is used for anything before #', () => {
  assert.equal(ok('https://evil.example/path?x=1#' + base) !== null, false, 'arbitrary https host/path prefix accepted');
});
