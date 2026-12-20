// Headless Chrome check: X25519 in WebCrypto (non-extractable, IndexedDB), the V2 vectors in the browser
// for both candidates, timings, and the CSP effect (W-A needs 'wasm-unsafe-eval'). Nothing leaves the
// machine: a local static server and a local Chrome. Needs `npm run build:wa` and `npm run size` first.
//   CHROME=/path/to/chrome node bench/chrome.mjs
import { createServer } from 'node:http';
import { readFile, mkdtemp } from 'node:fs/promises';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { spawn } from 'node:child_process';
import { tmpdir } from 'node:os';
import { join, extname, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';

const spike = fileURLToPath(new URL('..', import.meta.url));
const vectorsPath = join(spike, '../../internal/relaycrypto/testdata/vectors.json');
const CSP = {
  strict: "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'",
  wasm: "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; object-src 'none'; base-uri 'none'",
};
const types = { '.html': 'text/html', '.mjs': 'text/javascript', '.js': 'text/javascript', '.wasm': 'application/wasm', '.json': 'application/json' };

const server = createServer(async (req, res) => {
  const url = new URL(req.url, 'http://x');
  const csp = CSP[url.searchParams.get('csp')] ?? CSP.strict;
  let file = url.pathname === '/vectors.json' ? vectorsPath : normalize(join(spike, url.pathname));
  if (!file.startsWith(spike) && file !== vectorsPath) { res.writeHead(403).end(); return; }
  try {
    const body = await readFile(file);
    res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream', 'content-security-policy': csp, 'cache-control': 'no-store' });
    res.end(body);
  } catch { res.writeHead(404).end(); }
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const origin = `http://127.0.0.1:${server.address().port}`;

const chrome = process.env.CHROME || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/Applications/Chromium.app/Contents/MacOS/Chromium'].find(existsSync);
if (!chrome) { console.error('no Chrome found; set CHROME'); process.exit(2); }
const profile = await mkdtemp(join(tmpdir(), 'relay-spike-chrome-'));
const proc = spawn(chrome, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--no-first-run', '--no-default-browser-check',
  '--disable-background-networking', '--disable-component-update', '--disable-sync', '--disable-extensions', 'about:blank'], { stdio: 'ignore' });
let port;
for (let i = 0; i < 150 && !port; i++) {
  try { port = readFileSync(join(profile, 'DevToolsActivePort'), 'utf8').split('\n')[0]; } catch { await new Promise((r) => setTimeout(r, 100)); }
}
const version = await (await fetch(`http://127.0.0.1:${port}/json/version`)).json();
const page = (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((t) => t.type === 'page');
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((r) => (ws.onopen = r));
let seq = 0;
const pending = new Map();
const console_ = [];
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
  if (m.method === 'Runtime.consoleAPICalled') console_.push(m.params.args.map((a) => a.value ?? a.description).join(' '));
  if (m.method === 'Runtime.exceptionThrown') console_.push('exception: ' + m.params.exceptionDetails.exception?.description);
  if (m.method === 'Log.entryAdded') console_.push(`log ${m.params.entry.level}: ${m.params.entry.text}`);
};
const send = (method, params = {}) => new Promise((r) => { const id = ++seq; pending.set(id, r); ws.send(JSON.stringify({ id, method, params })); });
await send('Runtime.enable');
await send('Log.enable');

const results = { chrome: version.Browser, results: {} };
for (const csp of ['strict', 'wasm']) {
  console_.length = 0;
  await send('Page.navigate', { url: `${origin}/chrome/page.html?csp=${csp}` });
  let r;
  for (let i = 0; i < 600 && !r; i++) {
    await new Promise((x) => setTimeout(x, 100));
    const e = await send('Runtime.evaluate', { expression: 'JSON.stringify(window.__result ?? null)', returnByValue: true });
    r = JSON.parse(e.result?.result?.value ?? 'null');
  }
  results.results[csp] = r ?? { error: 'no result in 60 s', console: console_.slice() };
  if (r) results.results[csp].console = console_.filter((l) => /wasm|Content Security|CSP|exception/i.test(l)).slice(0, 4);
}
ws.close();
proc.kill();
server.close();
writeFileSync(join(spike, 'bench/out/chrome.json'), JSON.stringify(results, null, 1));
console.log(JSON.stringify(results, null, 1));
