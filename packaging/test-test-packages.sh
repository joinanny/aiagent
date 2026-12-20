#!/bin/sh
# packaging/test-test-packages.sh — tests the unit helpers of test-packages.sh
# (Exec path extraction, stub rewrite, shipped-path check) on sample unit text.
# It cannot run systemd-analyze; that part needs a Linux host.
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1" >&2; fail=1; }
TEST_PACKAGES_SOURCE_ONLY=1
. "$here/test-packages.sh"

cat >"$work/good.service" <<'U'
[Service]
ExecStartPre=-/usr/lib/aiagent/osuser.sh %i
ExecStart=/usr/bin/aiagent serve --listen 127.0.0.1:8890
ExecStop=/usr/bin/tmux kill-session
ExecStopPost=/usr/bin/agcmd stop
ReadWritePaths=/var/lib/aiagent
ExecReload=/etc/aiagent/hook.sh
U
sed 's#/usr/bin/agcmd#/usr/bin/missing#' "$work/good.service" >"$work/bad.service"
printf '%s\n' /usr/bin/aiagent /usr/bin/agcmd /usr/lib/aiagent/osuser.sh >"$work/shipped"

[ "$(unit_exec_paths "$work/good.service" | tr '\n' ' ')" = "/usr/lib/aiagent/osuser.sh /usr/bin/aiagent /usr/bin/tmux /usr/bin/agcmd " ] && ok "exec paths extracted, runtime paths skipped" || bad "exec paths: $(unit_exec_paths "$work/good.service" | tr '\n' ' ')"
[ -z "$(unit_missing_paths "$work/shipped" "$work/good.service")" ] && ok "good unit: all paths shipped" || bad "good unit reported missing"
[ "$(unit_missing_paths "$work/shipped" "$work/bad.service")" = /usr/bin/missing ] && ok "broken unit: /usr/bin/missing reported" || bad "broken unit not detected"
unit_rewrite_stub /t/stub "$work/good.service" >"$work/out.service"
grep -qx 'ExecStartPre=-/t/stub %i' "$work/out.service" && grep -qx 'ExecStart=/t/stub serve --listen 127.0.0.1:8890' "$work/out.service" && grep -qx 'ReadWritePaths=/var/lib/aiagent' "$work/out.service" && grep -qx 'ExecReload=/etc/aiagent/hook.sh' "$work/out.service" && ok "rewrite keeps prefix, args and runtime paths" || bad "rewrite output wrong: $(cat "$work/out.service")"
[ "$(grep -c '/usr/' "$work/out.service")" = 0 ] && ok "no real binary path left after rewrite" || bad "real path left after rewrite"
[ "$fail" = 0 ] && echo "test-test-packages passed" || { echo FAILED >&2; exit 1; }
