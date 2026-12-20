#!/bin/sh
# packaging/test-packages.sh — inspect the .deb and .rpm of a release on a Linux
# host WITHOUT installing them (nothing is written outside a temp folder).
#
#   sh packaging/test-packages.sh DIR     DIR holds aiagent_<ver>_linux_<arch>.deb/.rpm
#
# Uses whichever of dpkg-deb, rpm, rpm2cpio, lintian, rpmlint and
# `aiagent verify-release` the host has, and says which it skipped. A Debian or
# Ubuntu host checks the .deb, a CentOS/RHEL/Rocky/Alma/Fedora host the .rpm;
# either can read both with the tools it has. To get a release folder, download
# the assets of a GitHub release (or the output of `release.sh --build-only`).
# The real install test (apt/dnf install, upgrade, remove) needs a disposable
# machine or container; see docs/INSTALL.md "Install a package".
set -eu

# --- unit helpers (sourced by packaging/test-test-packages.sh) ---------------
# Absolute paths named by Exec* lines of a unit (first word, prefix chars -@+!:
# removed). Specifiers (%i) and runtime paths (/run, /var, /etc/aiagent) are left out.
unit_exec_paths() { # unit file
	awk '/^Exec[A-Za-z]*=/ {
		sub(/^[^=]*=/, ""); sub(/^[-@+!:]+/, ""); p = $1
		if (p !~ /^\// || p ~ /%/ || p ~ /^\/(run|var)\// || p ~ /^\/etc\/aiagent/) next
		print p
	}' "$1"
}
# Copy of a unit with every Exec* binary replaced by a stub path, so
# systemd-analyze need not find the real files (they are not installed here).
unit_rewrite_stub() { # stub, unit file; writes to stdout
	awk -v stub="$1" '/^Exec[A-Za-z]*=/ {
		i = index($0, "="); key = substr($0, 1, i); rest = substr($0, i + 1)
		pre = ""; while (rest ~ /^[-@+!:]/) { pre = pre substr(rest, 1, 1); rest = substr(rest, 2) }
		n = index(rest, " "); args = (n ? substr(rest, n) : ""); p = (n ? substr(rest, 1, n - 1) : rest)
		if (p ~ /^\// && p !~ /%/ && p !~ /^\/(run|var)\// && p !~ /^\/etc\/aiagent/) { print key pre stub args; next }
	} { print }' "$2"
}
# Exec paths of a unit that the package does not ship. LIST holds one shipped
# absolute path per line. System tools the package depends on are not expected.
unit_missing_paths() { # shipped list, unit file
	unit_exec_paths "$2" | sort -u | while read -r p; do
		case "${p##*/}" in tmux | python3 | sh | bash | env | systemctl | loginctl | true | false) continue ;; esac
		grep -qxF "$p" "$1" || echo "$p"
	done
}
# Run systemd-analyze on a stubbed copy of one unit; only lines naming that unit count.
verify_unit_stubbed() { # unit file, scratch dir
	vd="$2/verify"
	mkdir -p "$vd"
	printf '#!/bin/sh\nexit 0\n' >"$vd/stub"
	chmod 755 "$vd/stub"
	base=$(basename "$1")
	unit_rewrite_stub "$vd/stub" "$1" >"$vd/$base"
	systemd-analyze verify "$vd/$base" 2>&1 | grep -F "$base" >"$2/sd.out" || true
	[ ! -s "$2/sd.out" ]
}
[ -z "${TEST_PACKAGES_SOURCE_ONLY:-}" ] || return 0 2>/dev/null || exit 0

dir="${1:-}"
[ -d "$dir" ] || { echo "usage: $0 DIR" >&2; exit 2; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail=0
bad() { echo "FAIL $1" >&2; fail=1; }
ok() { echo "ok   $1"; }
skip() { echo "skip $1 (not installed here)"; }
have() { command -v "$1" >/dev/null 2>&1; }
n=0

# every Exec path of every unit in DIR must be a file the package ships
check_unit_files() { # shipped list, unit dir
	for u in "$2"/*.service; do
		[ -e "$u" ] || continue
		miss=$(unit_missing_paths "$1" "$u")
		[ -z "$miss" ] && ok "$(basename "$u") Exec paths are shipped" || { echo "$miss" | sed 's/^/  not shipped: /'; bad "$(basename "$u") references files the package does not ship"; }
	done
}

# the package list, if there is one, must agree with the files
if [ -e "$dir/SHA256SUMS.packages" ]; then
	(cd "$dir" && sha256sum -c --ignore-missing SHA256SUMS.packages >/dev/null) && ok "SHA256SUMS.packages hashes" || bad "SHA256SUMS.packages hashes"
fi
if have aiagent && aiagent help 2>/dev/null | grep -q verify-release; then
	aiagent verify-release "$dir" >/dev/null 2>&1 && ok "aiagent verify-release (signature and hashes)" || bad "aiagent verify-release"
else
	skip "aiagent verify-release"
fi

for deb in "$dir"/aiagent_*_linux_*.deb; do
	[ -e "$deb" ] || continue
	n=$((n + 1))
	echo "== $(basename "$deb")"
	if have dpkg-deb; then
		dpkg-deb -I "$deb" | sed -n '1,25p'
		dpkg-deb -c "$deb" >"$work/deb.list"
		grep -q ' \./usr/bin/aiagent$' "$work/deb.list" && grep -q ' \./usr/bin/agcmd$' "$work/deb.list" && ok "has /usr/bin/aiagent and agcmd" || bad "binaries missing"
		! grep -E ' \./(etc|usr/local|home|root)/' "$work/deb.list" >/dev/null && ok "no file in /etc, /usr/local, /home, /root" || bad "files in /etc, /usr/local, /home or /root"
		! awk '{print $2}' "$work/deb.list" | grep -v '^root/root$' >/dev/null && ok "every entry root/root" || bad "an entry is not root/root"
		[ -z "$(dpkg-deb -f "$deb" Conffiles)" ] && ok "no conffiles (nothing under /etc to overwrite)" || bad "conffiles present"
		dpkg-deb -x "$deb" "$work/deb-x"
		dpkg-deb -e "$deb" "$work/deb-e"
		grep -Ev '^[[:space:]]*(echo|#)' "$work/deb-e/postinst" | grep -Eq 'curl|wget|systemctl|useradd|adduser' && bad "postinst does more than print" || ok "postinst only prints"
		awk '{print $6}' "$work/deb.list" | sed 's#^\.##' >"$work/deb.files"
		check_unit_files "$work/deb.files" "$work/deb-x/usr/lib/systemd/system"
		if have systemd-analyze; then
			verify_unit_stubbed "$work/deb-x/usr/lib/systemd/system/aiagent@.service" "$work" && ok "systemd-analyze verify aiagent@.service (stubbed binaries)" || { cat "$work/sd.out"; bad "systemd-analyze verify"; }
		else
			skip systemd-analyze
		fi
	else
		skip dpkg-deb
	fi
	if have lintian; then lintian --no-tag-display-limit "$deb" || true; else skip lintian; fi
done

for rpmf in "$dir"/aiagent_*_linux_*.rpm; do
	[ -e "$rpmf" ] || continue
	n=$((n + 1))
	echo "== $(basename "$rpmf")"
	if have rpm; then
		rpm -qpi "$rpmf" | sed -n '1,20p'
		rpm -qpl "$rpmf" >"$work/rpm.list"
		grep -qx /usr/bin/aiagent "$work/rpm.list" && grep -qx /usr/bin/agcmd "$work/rpm.list" && ok "has /usr/bin/aiagent and agcmd" || bad "binaries missing"
		! grep -E '^/(etc|usr/local|home|root)/' "$work/rpm.list" >/dev/null && ok "no file in /etc, /usr/local, /home, /root" || bad "files in /etc, /usr/local, /home or /root"
		[ -z "$(rpm -qpc "$rpmf")" ] && ok "no config files (nothing under /etc to overwrite)" || bad "config files present"
		rpm -qp --requires "$rpmf" | sed 's/^/  requires /'
		if have rpm2cpio && have cpio; then
			mkdir -p "$work/rpm-x"
			(cd "$work/rpm-x" && rpm2cpio "$rpmf" | cpio -idm --quiet 2>/dev/null)
			check_unit_files "$work/rpm.list" "$work/rpm-x/usr/lib/systemd/system"
		else
			skip "rpm2cpio/cpio"
		fi
		rpm -qp --scripts "$rpmf" | grep -Ev '^[[:space:]]*(echo|#)' | grep -Eq 'curl|wget|systemctl|useradd|adduser' && bad "scriptlet does more than print" || ok "scriptlet only prints"
	else
		skip rpm
	fi
	if have rpmlint; then rpmlint "$rpmf" || true; else skip rpmlint; fi
done

[ "$n" -gt 0 ] || bad "no package in $dir"
[ "$fail" = 0 ] && echo "package checks passed" || { echo "FAILED" >&2; exit 1; }
