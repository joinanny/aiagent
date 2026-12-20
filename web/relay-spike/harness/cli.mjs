// node harness/cli.mjs [w-a|w-b ...]: replay the vectors and print every failing vector by name.
// Exit status 1 when any vector differs.
import { runVectors, report } from './vectors.mjs';
import { loadVectors } from './node.mjs';

const which = process.argv.slice(2).length ? process.argv.slice(2) : ['w-b', 'w-a'];
const mods = { 'w-a': () => import('../w-a/relay.mjs'), 'w-b': () => import('../w-b/candidate.mjs') };
let bad = 0;
for (const w of which) {
  if (!mods[w]) throw new Error(`unknown candidate ${w}`);
  const r = await runVectors(await (await mods[w]()).load({ testRole: true }), loadVectors());
  console.log(report(r));
  bad += r.failed;
}
process.exitCode = bad ? 1 : 0;
