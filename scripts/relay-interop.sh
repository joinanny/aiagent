#!/usr/bin/env bash
# V6 relay slice X1: the interop matrix. One local stack (`wrangler dev --local` running the relay Worker, and
# `aiagent serve --relay-noise` joined to it), then each client in turn against that same stack:
#
#   go    internal/relayclient TestInteropLiveGoClient   (a Go device, the same public routes a phone uses)
#   node  scripts/relay-interop-node.mjs                  (the shipped web client web/relay/src)
#   dart  the app's own client, test/relay_live_test.dart (only with AIAGENT_MOBILE_DIR; otherwise SKIPPED)
#
# and prints a matrix (client x scenario: pair, sas, ik, me, snapshot, events, revoke). Exit 0 only when no
# cell failed. A SKIPPED row is not green: it is reported as skipped, and AIAGENT_INTEROP_REQUIRE_DART=1 makes
# it a failure. Test payloads only; throw-away state dir and HOME; nothing touches a production Worker or Cloudflare.
#
# Needs: go, node (22+), `cd relay && npm ci`, `cd web/relay && npm ci --ignore-scripts`.
# Env:
#   AIAGENT_MOBILE_DIR           a checkout of aiagentMobile; with `flutter` (or AIAGENT_FLUTTER) the Dart row runs
#   AIAGENT_INTEROP_ONLY         comma list of rows to run (go,node,dart); default all
#   AIAGENT_INTEROP_MUTATE       "node-revoke": run the Node row with a client that ignores a revoke (the matrix must go red)
#   AIAGENT_INTEROP_REQUIRE_DART 1: a skipped Dart row fails the run
#   AIAGENT_INTEROP_KEEP         1: keep the work dir (logs) after the run
set -u
set -m

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SCENARIOS="pair sas ik me snapshot events revoke"
ONLY=${AIAGENT_INTEROP_ONLY:-go,node,dart}
WORK=$(mktemp -d "${TMPDIR:-/tmp}/relay-interop.XXXXXX")
MUTANT=""
pids=()
cleanup() {
  exec 2>/dev/null # the shell's "Terminated" job notices
  for p in "${pids[@]+"${pids[@]}"}"; do kill -TERM -- "-$p" 2>/dev/null || kill "$p" 2>/dev/null; done
  sleep 1
  for p in "${pids[@]+"${pids[@]}"}"; do kill -KILL -- "-$p" 2>/dev/null || true; done
  { wait; } 2>/dev/null
  [ -n "$MUTANT" ] && rm -rf "$MUTANT"
  if [ "${AIAGENT_INTEROP_KEEP:-}" = 1 ]; then echo "logs kept in $WORK"; else rm -rf "$WORK"; fi
}
trap cleanup EXIT
die() { echo "relay-interop: $*" >&2; exit 2; }
want() { case ",$ONLY," in *",$1,"*) return 0 ;; esac; return 1; }
freeport() { python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }

command -v go >/dev/null || die "go is not installed"
command -v node >/dev/null || die "node is not installed"
command -v curl >/dev/null || die "curl is not installed"
command -v python3 >/dev/null || die "python3 is not installed (used to pick free ports)"
WRANGLER="$ROOT/relay/node_modules/.bin/wrangler"
[ -x "$WRANGLER" ] || die "relay/node_modules/.bin/wrangler is missing: run 'cd relay && npm ci'"
[ -d "$ROOT/web/relay/node_modules/@noble" ] || die "web/relay/node_modules is missing: run 'cd web/relay && npm ci --ignore-scripts'"

mkdir -p "$WORK/res" "$WORK/home"

# 1. the binary (built before HOME changes, so the Go module cache is the usual one)
echo "building aiagent ..."
( cd "$ROOT" && go build -o "$WORK/aiagent" ./cmd/aiagent ) || die "go build failed"

# 2. the Worker: the real relay/ config with an absolute main and a per-IP limit a multi-client run does not hit
WPORT=$(freeport); SPORT=$(freeport)
sed -e "s|main = \"src/index.ts\"|main = \"$ROOT/relay/src/index.ts\"|" -e 's/limit = 20,/limit = 100000,/' \
  "$ROOT/relay/wrangler.toml" > "$WORK/wrangler.toml"
grep -q 'limit = 100000,' "$WORK/wrangler.toml" && grep -q "main = \"$ROOT/relay/src/index.ts\"" "$WORK/wrangler.toml" \
  || die "relay/wrangler.toml changed shape: update this script"
( cd "$ROOT/relay" && exec env CI=1 WRANGLER_SEND_METRICS=false WRANGLER_LOG_PATH="$WORK/wlogs" CLOUDFLARE_API_TOKEN= CLOUDFLARE_ACCOUNT_ID= \
    "$WRANGLER" dev --local -c "$WORK/wrangler.toml" --ip 127.0.0.1 --port "$WPORT" --persist-to "$WORK/wstate" ) > "$WORK/wrangler.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 90); do curl -s -o /dev/null "http://127.0.0.1:$WPORT/v0/server/aaaaaaaaaaaaaaaaaaaaaaaaaa" && break; sleep 1; done
curl -s -o /dev/null "http://127.0.0.1:$WPORT/v0/server/aaaaaaaaaaaaaaaaaaaaaaaaaa" || { tail -20 "$WORK/wrangler.log"; die "the relay Worker did not start"; }
echo "relay Worker up on 127.0.0.1:$WPORT"

# 3. the server, in a throw-away state dir and HOME
export HOME="$WORK/home"
TOKEN=$("$WORK/aiagent" enable --state-dir "$WORK/state" 2>&1 | grep -Eo '[A-Za-z0-9_-]{24,}' | head -1)
[ -n "$TOKEN" ] || die "no admin token printed by 'aiagent enable'"
( exec "$WORK/aiagent" serve --state-dir "$WORK/state" --listen "127.0.0.1:$SPORT" --relay-url "ws://127.0.0.1:$WPORT" \
    --relay-noise --push-relay off --homes "$WORK/home" ) > "$WORK/serve.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 30); do curl -s -o /dev/null "http://127.0.0.1:$SPORT/" && break; sleep 1; done
curl -s -o /dev/null "http://127.0.0.1:$SPORT/" || { tail -20 "$WORK/serve.log"; die "aiagent serve did not start"; }
# the host uses the relay only once its admin turns it on (off by default)
curl -sf -o /dev/null -X POST -H "X-Aiagent-Token: $TOKEN" -H 'Content-Type: application/json' -d '{"enabled":true}' \
  "http://127.0.0.1:$SPORT/aiagent/api/relay/enable" || die "the relay could not be turned on"
# the relay client dials out after that, and the Worker needs its allow list
sleep 3
echo "aiagent serve --relay-noise up on 127.0.0.1:$SPORT"

SERVER="http://127.0.0.1:$SPORT"
export AIAGENT_INTEROP_SERVER="$SERVER" AIAGENT_INTEROP_TOKEN="$TOKEN"

# 4. the rows. Each writes $WORK/res/<client>.txt with RESULT|client|scenario|PASS|FAIL|detail lines.
run_go() {
  # the real HOME for the Go toolchain's caches
  ( cd "$ROOT" && HOME="$REAL_HOME" go test -count=1 -run TestInteropLiveGoClient -v ./internal/relayclient ) > "$WORK/go.log" 2>&1
  grep '^RESULT|go|' "$WORK/go.log" > "$WORK/res/go.txt" || true
}
run_node() {
  local srcdir=""
  if [ "${AIAGENT_INTEROP_MUTATE:-}" = node-revoke ]; then
    # a client that does not honour a revoke: it drops the revoked marker. Placed inside web/relay so noble resolves.
    MUTANT="$ROOT/web/relay/.interop-mutant.$$"
    rm -rf "$MUTANT"; mkdir -p "$MUTANT"; cp -R "$ROOT/web/relay/src" "$MUTANT/src"
    python3 "$ROOT/scripts/relay-interop-mutate.py" "$MUTANT/src" || die "the mutation did not apply: update scripts/relay-interop-mutate.py"
    srcdir="$MUTANT/src"
    echo "NOTE: the Node row runs a deliberately mutated client (revoke not honoured)"
  fi
  AIAGENT_INTEROP_CLIENT_SRC="$srcdir" node "$ROOT/scripts/relay-interop-node.mjs" > "$WORK/node.log" 2>&1
  grep '^RESULT|node|' "$WORK/node.log" > "$WORK/res/node.txt" || true
}
DART_SKIP_REASON=""
run_dart() {
  local fl=${AIAGENT_FLUTTER:-flutter}
  if [ -z "${AIAGENT_MOBILE_DIR:-}" ]; then DART_SKIP_REASON="AIAGENT_MOBILE_DIR is not set"; return; fi
  [ -f "$AIAGENT_MOBILE_DIR/test/relay_live_test.dart" ] || { DART_SKIP_REASON="$AIAGENT_MOBILE_DIR has no test/relay_live_test.dart"; return; }
  command -v "$fl" >/dev/null 2>&1 || { DART_SKIP_REASON="no flutter binary (the Dart client's test needs flutter_test)"; return; }
  # the test is one flow (link, pair, SAS, /me, /snapshot, events, revoke); it cannot say which step failed, so the row is all or nothing
  if ( cd "$AIAGENT_MOBILE_DIR" && HOME="$REAL_HOME" LIVE_SERVER="$SERVER" LIVE_ADMIN_TOKEN="$TOKEN" "$fl" test --tags relay_live test/relay_live_test.dart ) > "$WORK/dart.log" 2>&1 \
     && grep -q 'All tests passed' "$WORK/dart.log"; then
    for s in $SCENARIOS; do echo "RESULT|dart|$s|PASS|"; done > "$WORK/res/dart.txt"
  else
    for s in $SCENARIOS; do echo "RESULT|dart|$s|FAIL|the Dart live test failed (one flow: see dart.log)"; done > "$WORK/res/dart.txt"
  fi
}
REAL_HOME=$(eval echo "~$(id -un)")

ran=""
if want go; then echo "--- go client"; run_go; ran="$ran go"; fi
if want node; then echo "--- node client"; run_node; ran="$ran node"; fi
dart_ran=0
if want dart; then echo "--- dart client"; run_dart; [ -z "$DART_SKIP_REASON" ] && { dart_ran=1; ran="$ran dart"; }; fi

# 5. the matrix
fails=0
cell() { # client scenario -> PASS | FAIL
  local line
  line=$(grep "^RESULT|$1|$2|" "$WORK/res/$1.txt" 2>/dev/null | head -1)
  case "$line" in
    *"|PASS|"*) echo PASS ;;
    *) echo FAIL ;;
  esac
}
detail() { grep "^RESULT|$1|$2|FAIL|" "$WORK/res/$1.txt" 2>/dev/null | head -1 | cut -d'|' -f5-; }
echo
echo "Relay interop matrix (server: aiagent serve --relay-noise, relay: wrangler dev --local)"
printf '%-6s' client; for s in $SCENARIOS; do printf ' %-8s' "$s"; done; echo
for c in go node dart; do
  want "$c" || continue
  printf '%-6s' "$c"
  if [ "$c" = dart ] && [ "$dart_ran" = 0 ]; then
    for s in $SCENARIOS; do printf ' %-8s' SKIPPED; done; echo
    continue
  fi
  for s in $SCENARIOS; do
    r=$(cell "$c" "$s"); printf ' %-8s' "$r"
    [ "$r" = PASS ] || fails=$((fails + 1))
  done
  echo
done
for c in go node dart; do
  want "$c" || continue
  [ "$c" = dart ] && [ "$dart_ran" = 0 ] && continue
  for s in $SCENARIOS; do
    [ "$(cell "$c" "$s")" = PASS ] || echo "  FAIL $c/$s: $(detail "$c" "$s")"
  done
done
if want dart && [ "$dart_ran" = 0 ]; then
  echo "  SKIPPED dart: $DART_SKIP_REASON (not green: it did not run)"
  [ "${AIAGENT_INTEROP_REQUIRE_DART:-}" = 1 ] && fails=$((fails + 1))
fi
echo
if [ "$fails" -gt 0 ]; then
  echo "relay-interop: RED ($fails failed cell(s))"
  AIAGENT_INTEROP_KEEP=1
  echo "--- serve.log (tail)"; tail -8 "$WORK/serve.log"
  exit 1
fi
echo "relay-interop: GREEN for:$ran$( [ "$dart_ran" = 0 ] && want dart && echo '; dart SKIPPED' )"
exit 0
