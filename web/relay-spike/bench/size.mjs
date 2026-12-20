// Bundle sizes for both candidates: raw, gzip -9 and brotli (max). Also builds the browser bundles that
// bench/chrome.mjs loads. Uses esbuild from ESBUILD or <repo>/relay/node_modules/.bin/esbuild (no install).
//   node bench/size.mjs   -> prints a JSON table, writes bench/out/size.json
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync, mkdirSync, existsSync } from 'node:fs';
import { gzipSync, brotliCompressSync, constants as z } from 'node:zlib';
import { fileURLToPath } from 'node:url';
import { join } from 'node:path';

const spike = fileURLToPath(new URL('..', import.meta.url));
const out = join(spike, 'bench', 'out');
mkdirSync(out, { recursive: true });
const esbuild = process.env.ESBUILD || join(spike, '..', '..', 'relay', 'node_modules', '.bin', 'esbuild');
if (!existsSync(esbuild)) throw new Error(`no esbuild at ${esbuild}: set ESBUILD`);
const bundle = (entry, file, minify = true) =>
  execFileSync(esbuild, [entry, '--bundle', '--format=esm', '--platform=browser', '--target=es2022', ...(minify ? ['--minify'] : []), `--outfile=${join(out, file)}`, '--log-level=warning'], { cwd: spike, stdio: 'inherit' });
bundle('w-b/device-entry.mjs', 'wb-device.min.js');
bundle('w-b/candidate-entry.mjs', 'wb-candidate.js');
bundle('harness/vectors.mjs', 'harness.js', false);

const measure = (files) => {
  const b = Buffer.concat(files.map((f) => readFileSync(join(spike, f))));
  return {
    files,
    raw: b.length,
    gzip: gzipSync(b, { level: 9 }).length,
    brotli: brotliCompressSync(b, { params: { [z.BROTLI_PARAM_QUALITY]: 11, [z.BROTLI_PARAM_SIZE_HINT]: b.length } }).length,
  };
};
const rows = {
  'W-A device (relay.wasm + wasm_exec.js)': measure(['w-a/dist/relay.wasm', 'w-a/dist/wasm_exec.js']),
  'W-A relay.wasm only': measure(['w-a/dist/relay.wasm']),
  'W-A with test server role (relay-test.wasm)': measure(['w-a/dist/relay-test.wasm']),
  'W-B device (esbuild --minify, ESM)': measure(['bench/out/wb-device.min.js']),
};
if (existsSync(join(spike, 'w-a/dist/relay-tinygo.wasm'))) rows['W-A TinyGo'] = measure(['w-a/dist/relay-tinygo.wasm']);
const lines = (f) => readFileSync(join(spike, f), 'utf8').split('\n').filter((l) => l.trim() && !/^\s*\/\//.test(l)).length;
const code = {
  'W-A hand-written (main.go + relay.mjs; testrole.go is test only)': lines('w-a/main.go') + lines('w-a/relay.mjs'),
  'W-B hand-written (noise.mjs + relay.mjs + webcrypto.mjs; testserver.mjs is test only)': lines('w-b/noise.mjs') + lines('w-b/relay.mjs') + lines('w-b/webcrypto.mjs'),
  'W-B of which the Noise state machine (noise.mjs)': lines('w-b/noise.mjs'),
};
const result = { size: rows, nonCommentCodeLines: code };
writeFileSync(join(out, 'size.json'), JSON.stringify(result, null, 1));
console.log(JSON.stringify(result, null, 1));
