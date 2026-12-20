// Bundles src/index.mjs into relay-client.js (one classic script, no module loading, strict CSP friendly).
// Run `npm ci --ignore-scripts && npm run build` after any change under src/; the Go test and CI fail when the committed
// bundle is not what this produces.
import { build } from 'esbuild';
import { fileURLToPath } from 'node:url';

export async function bundle() {
  const r = await build({
    entryPoints: [fileURLToPath(new URL('./src/index.mjs', import.meta.url))],
    bundle: true, format: 'iife', minify: true, target: 'es2022', legalComments: 'none', write: false,
    banner: { js: '/* aiagent relay web client (test path). Built from web/relay/src by build.mjs: do not edit. @noble 2.4.0 (MIT). AI-assisted, not an independent cryptographic audit. */' },
  });
  return r.outputFiles[0].text;
}
if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const { writeFileSync } = await import('node:fs');
  const text = await bundle();
  writeFileSync(fileURLToPath(new URL('./relay-client.js', import.meta.url)), text);
  console.log(`relay-client.js ${text.length} bytes`);
}
