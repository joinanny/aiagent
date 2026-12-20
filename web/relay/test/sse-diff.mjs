// Differential test: web/relay/src/sse.mjs against the real EventSource of Chrome (headless).
// usage: AIAGENT_CHROME=<path to Chrome> node sse-diff.mjs  (binds 127.0.0.1 only; run by the browser suite:
// go test -tags browser -run SSEMatchesChrome ./internal/relayclient). Exit 1 on any difference other than the
// four size caps, which are fatal here by design while Chrome delivers the event. `retry:` is not observable
// through EventSource, so it is not compared.
import http from 'node:http';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createSSEParser } from '../src/sse.mjs';

const B = (...p) => Buffer.concat(p.map((x) => (typeof x === 'string' ? Buffer.from(x, 'utf8') : Buffer.from(x))));
const bom = [0xef, 0xbb, 0xbf];
const cases = [
  ['plain', ['data: a\n\n']],
  ['no-space', ['data:a\n\n']],
  ['two-spaces', ['data:  a\n\n']],
  ['tab-after-colon', ['data:\ta\n\n']],
  ['space-before-colon', ['data : a\n\n']],
  ['no-colon-field', ['data\n\n']],
  ['empty-data', ['data:\n\n']],
  ['multi-data', ['data: a\ndata: b\ndata:\ndata: c\n\n']],
  ['crlf', ['event: x\r\ndata: a\r\n\r\n']],
  ['cr-only', ['event: x\rdata: a\r\r']],
  ['cr-in-value', ['data: a\rb\n\n']],
  ['cr-then-lf-split', ['data: a\r', '\ndata: b\r\n', '\r\n']],
  ['cr-cr-lf', ['data: a\r\r\ndata: b\n\n']],
  ['lf-cr-lf-mix', ['data: a\n\r\ndata: b\n\n']],
  ['bom', [B(bom, 'data: a\n\n')]],
  ['bom-split', [B(bom.slice(0, 1)), B(bom.slice(1), 'data: a\n\n')]],
  ['double-bom', [B(bom, bom, 'data: a\n\n')]],
  ['double-bom-split', [B(bom), B(bom), 'data: a\n\n']],
  ['triple-bom', [B(bom, bom, bom, 'data: a\n\n')]],
  ['bom-midstream', [B('data: a\n\n', bom, 'data: b\n\n')]],
  ['bom-before-second-field', [B(bom, 'event: x\n', bom, 'data: a\n\n')]],
  ['bom-only-then-data-chunk', [B(bom), 'data: a\n\n']],
  ['comment-only', [': ping\n\n']],
  ['comment-between', ['data: a\n: c\ndata: b\n\n']],
  ['colon-only-line', [':\ndata: a\n\n']],
  ['no-blank-line-eof', ['data: a\n']],
  ['no-blank-line-eof2', ['data: a\n\ndata: b']],
  ['event-no-data', ['event: x\n\ndata: a\n\n']],
  ['event-name-then-data', ['event: x\ndata: a\n\n']],
  ['event-empty-name', ['event:\ndata: a\n\n']],
  ['event-name-twice', ['event: x\nevent: y\ndata: a\n\n']],
  ['id-basic', ['id: 7\ndata: a\n\ndata: b\n\n']],
  ['id-nul', ['id: 7\ndata: a\n\nid: 8\u0000\ndata: b\n\n']],
  ['id-empty-resets', ['id: 7\ndata: a\n\nid:\ndata: b\n\n']],
  ['id-no-colon', ['id: 7\ndata: a\n\nid\ndata: b\n\n']],
  ['id-without-data-event', ['id: 9\n\ndata: a\n\n']],
  ['id-space-leading-two', ['id:  7\ndata: a\n\n']],
  ['retry-digits', ['retry: 1000\ndata: a\n\n']],
  ['retry-garbage', ['retry: 10x\ndata: a\n\n']],
  ['unknown-field', ['foo: bar\ndata: a\n\n']],
  ['field-case', ['DATA: a\nData: b\ndata: c\n\n']],
  ['nul-in-data', ['data: a\u0000b\n\n']],
  ['nul-in-event', ['event: x\u0000y\ndata: a\n\n']],
  ['invalid-utf8', [B('data: ', [0xff, 0xfe], ' z\n\n')]],
  ['truncated-utf8-then-lf', [B('data: ', [0xe2, 0x82], '\n\n')]],
  ['utf8-split-3', [B('data: ', [0xe2]), B([0x82]), B([0xac], '\n\n')]],
  ['utf8-split-4', [B('data: ', [0xf0, 0x9f]), B([0x98], ''), B([0x80], '\n\n')]],
  ['utf8-overlong', [B('data: ', [0xc0, 0xaf], '\n\n')]],
  ['utf8-surrogate-enc', [B('data: ', [0xed, 0xa0, 0x80], '\n\n')]],
  ['u2028-not-newline', ['data: a b\n\n']],
  ['nel-0x85-not-newline', ['data: a\u0085b\n\n']],
  ['ff-vt-not-newline', ['data: a\fb\u000bc\n\n']],
  ['value-with-colon', ['data: a:b:c\n\n']],
  ['data-then-event-order', ['data: a\nevent: x\n\n']],
  ['two-events-one-chunk', ['event: a\ndata: 1\n\nevent: b\ndata: 2\n\n']],
  ['byte-by-byte', 'data: héllo\r\nevent: x\rid: 3\ndata: 2\n\n'.split('').map((c) => c)], // chunk per char
  ['blank-lines-only', ['\n\n\n\r\n\r\r']],
  ['leading-blank-then-data', ['\n\ndata: a\n\n']],
  ['long-line-20k', ['data: ' + 'x'.repeat(20000) + '\n\n']],
  ['event-33k', ['data: ' + 'y'.repeat(20000) + '\ndata: ' + 'z'.repeat(20000) + '\n\n']],
  ['name-70', ['event: ' + 'n'.repeat(70) + '\ndata: a\n\n']],
  ['id-300', ['id: ' + 'i'.repeat(300) + '\ndata: a\n\n']],
];
const names = ['message', 'x', 'y', 'a', 'b', 'xy', 'x\u0000y', 'n'.repeat(70), 'foo'];

const page = `<!doctype html><meta charset=utf-8><script>
const names = ${JSON.stringify(names)};
const out = {};
function run(i) { return new Promise((res) => {
  const ev = []; const es = new EventSource('/s/' + i);
  for (const n of names) es.addEventListener(n, (e) => ev.push({ type: e.type, data: e.data, id: e.lastEventId }));
  let done = false;
  const fin = (why) => { if (done) return; done = true; es.close(); out[i] = { ev, end: why }; res(); };
  es.onerror = () => fin('error');
  setTimeout(() => fin('timeout'), 4000);
}); }
(async () => { for (let i = 0; i < ${cases.length}; i++) await run(i);
  await fetch('/result', { method: 'POST', body: JSON.stringify(out) }); })();
</script>`;

let resolveResult;
const result = new Promise((r) => { resolveResult = r; });
const srv = http.createServer(async (req, res) => {
  if (req.url === '/page') { res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }); res.end(page); return; }
  if (req.url === '/result') { let b = ''; req.on('data', (d) => (b += d)); req.on('end', () => { res.end('ok'); resolveResult(JSON.parse(b)); }); return; }
  const m = /^\/s\/(\d+)/.exec(req.url);
  if (m) {
    const chunks = cases[+m[1]][1];
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-store' });
    for (const c of chunks) { res.write(typeof c === 'string' ? Buffer.from(c, 'utf8') : c); await new Promise((r) => setTimeout(r, 15)); }
    res.end();
    return;
  }
  res.writeHead(404); res.end();
});
await new Promise((r) => srv.listen(0, '127.0.0.1', r));
const port = srv.address().port;
const prof = mkdtempSync(path.join(tmpdir(), 'ssediff-'));
const chrome = spawn(process.env.AIAGENT_CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', ['--headless=new', '--user-data-dir=' + prof, '--no-first-run', '--disable-extensions', '--disable-sync', `http://127.0.0.1:${port}/page`], { stdio: 'ignore' });
const got = await Promise.race([result, new Promise((_, j) => setTimeout(() => j(new Error('chrome timeout')), 120000))]);
chrome.kill(); srv.close(); try { rmSync(prof, { recursive: true, force: true }); } catch {}

const mine = (chunks) => {
  const ev = []; let err = null; const retries = [];
  const p = createSSEParser({ onEvent: (e) => ev.push({ type: e.name, data: e.data, id: e.id }), onRetry: (n) => retries.push(n) });
  try { for (const c of chunks) p.feed(typeof c === 'string' ? Buffer.from(c, 'utf8') : c); } catch (e) { err = e.class || String(e); }
  return { ev, err, retries };
};
let diff = 0;
const report = [];
cases.forEach(([name, chunks], i) => {
  const c = got[i]; const m = mine(chunks);
  const same = JSON.stringify(c.ev) === JSON.stringify(m.ev);
  if (!same) diff++;
  report.push({ name, same, chrome: c.ev, mine: m.ev, err: m.err, chromeEnd: c.end, retries: m.retries });
});
console.log(JSON.stringify({ total: cases.length, differ: diff, chromeVersion: process.env.CV || '' }));
for (const r of report) console.log((r.same ? 'SAME ' : 'DIFF ') + r.name + (r.same ? '' : '\n   chrome=' + JSON.stringify(r.chrome) + '\n   mine  =' + JSON.stringify(r.mine) + ' err=' + r.err) + (r.err && r.same ? ' (err=' + r.err + ')' : ''));

// the only allowed differences: our size caps (fatal, by design)
const CAPS = new Set(['long-line-20k', 'event-33k', 'name-70', 'id-300']);
const bad = report.filter((r) => (CAPS.has(r.name) ? r.same || !r.err : !r.same));
if (bad.length) { console.log('UNEXPECTED: ' + bad.map((r) => r.name).join(', ')); process.exit(1); }
console.log('OK: every case matches Chrome except the four size caps');
