#!/bin/bash
# Mutation check of the JS Noise code (review aid, not run by CI). Applies one perl substitution to a COPY of
# web/relay, then runs the vector harness and the JS<->Go cross-check against the copy. "caught" means a vector or
# a cross-check test fails.
#   usage: web/relay/xcheck/mutate.sh name 'perl-expr' [file under web/relay, default src/noise.mjs]
#   e.g.   web/relay/xcheck/mutate.sh drop_psk 's/if \(psk\) ss\.mixKeyAndHash\(psk\);//'
set -u
here=$(cd "$(dirname "$0")" && pwd)   # web/relay/xcheck
rel=$(dirname "$here")                # web/relay
repo=$(cd "$rel/../.." && pwd)
name=$1; expr=$2; file=${3:-src/noise.mjs}
tmp=$(mktemp -d)
D=$tmp/web/relay                      # the vectors file is found at ../../../internal/relaycrypto/testdata from test/
mkdir -p "$D" "$tmp/internal/relaycrypto/testdata"
cp "$repo/internal/relaycrypto/testdata/vectors.json" "$tmp/internal/relaycrypto/testdata/"
cp -R "$rel/src" "$rel/test" "$rel/xcheck" "$rel/build.mjs" "$rel/package.json" "$rel/vectors.test.mjs" "$rel/relay-client.js" "$D/"
ln -s "$rel/node_modules" "$D/node_modules"
perl -0pi -e "$expr" "$D/$file"
if cmp -s "$D/$file" "$rel/$file"; then echo "$name: MUTATION DID NOT APPLY"; exit 1; fi
vf=$(cd "$D" && node --test --test-timeout=60000 vectors.test.mjs 2>&1 | grep -oE "[0-9]+/[0-9]+ vectors pass, [0-9]+ fail" | head -1)
x=$(cd "$repo" && AIAGENT_REQUIRE_WRANGLER=1 XC_JS_DIR="$D" go test ./internal/relaycrypto -run 'TestXcheck' -count=1 2>&1 | grep -E "^(--- FAIL|ok|FAIL)" | tr '\n' ' ' | cut -c1-200)
echo "$name | vectors: ${vf:-no result} | xcheck: $x"
