#!/bin/sh
# packaging/test-release-build.sh — checks what `release.sh --build-only` makes,
# on the machine that releases (no signing, no tag, no upload, no network beyond
# the Go module cache). Takes a minute or two: it builds linux/amd64 and
# linux/arm64 and the four packages.
#
#   sh packaging/test-release-build.sh
#
# What it proves: the tarballs are still exactly aiagent+agcmd; SHA256SUMS lists
# only the tarballs (an aiagent from before packages existed refuses any other
# line); SHA256SUMS.packages lists every .deb and .rpm, with the right hashes;
# --no-packages makes none; two builds of the same commit are byte-identical.
# What needs a real Ubuntu or CentOS host: packaging/test-packages.sh.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1" >&2; fail=1; }
check() { # description, command...
	d="$1"
	shift
	if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi
}
export AIAGENT_BUILD_PLATFORMS="linux/amd64 linux/arm64"
export SOURCE_DATE_EPOCH=1700000000
ver=9.9.9

sh "$root/packaging/release.sh" --build-only --out "$work/a" "$ver" >"$work/a.log" 2>&1 || { cat "$work/a.log" >&2; echo "FAIL release.sh --build-only" >&2; exit 1; }
a="$work/a"
for arch in amd64 arm64; do
	for ext in tar.gz deb rpm; do
		check "asset aiagent_${ver}_linux_$arch.$ext" test -s "$a/aiagent_${ver}_linux_$arch.$ext"
	done
	got=$(tar -tzf "$a/aiagent_${ver}_linux_$arch.tar.gz" | sort | tr '\n' ' ')
	[ "$got" = "agcmd aiagent " ] && ok "tarball $arch holds exactly agcmd and aiagent" || bad "tarball $arch holds: $got"
done
[ ! -e "$a/SHA256SUMS.sig" ] && [ ! -e "$a/SHA256SUMS.packages.sig" ] && ok "build-only signs nothing" || bad "build-only signed something"
[ "$(awk '{print $2}' "$a/SHA256SUMS" | sort | tr '\n' ' ')" = "aiagent_${ver}_linux_amd64.tar.gz aiagent_${ver}_linux_arm64.tar.gz " ] && ok "SHA256SUMS lists only the tarballs" || bad "SHA256SUMS lists: $(awk '{print $2}' "$a/SHA256SUMS" | tr '\n' ' ')"
[ "$(awk '{print $2}' "$a/SHA256SUMS.packages" | sort | tr '\n' ' ')" = "aiagent_${ver}_linux_amd64.deb aiagent_${ver}_linux_amd64.rpm aiagent_${ver}_linux_arm64.deb aiagent_${ver}_linux_arm64.rpm " ] && ok "SHA256SUMS.packages lists every .deb and .rpm" || bad "SHA256SUMS.packages lists: $(awk '{print $2}' "$a/SHA256SUMS.packages" | tr '\n' ' ')"
check "SHA256SUMS hashes match" sh -c "cd '$a' && shasum -a 256 -c SHA256SUMS"
check "SHA256SUMS.packages hashes match" sh -c "cd '$a' && shasum -a 256 -c SHA256SUMS.packages"
# nothing else in the folder that a release would upload by accident
extra=$(ls "$a" | grep -Ev '^(aiagent_.*\.(tar\.gz|deb|rpm)|SHA256SUMS(\.packages)?)$' || true)
[ -z "$extra" ] && ok "no stray files in the output" || bad "stray files: $extra"

# the .deb, unpacked with ar and tar only
d="$work/deb"
mkdir -p "$d"
(cd "$d" && ar x "$a/aiagent_${ver}_linux_amd64.deb")
[ "$(ar t "$a/aiagent_${ver}_linux_amd64.deb" | head -1)" = debian-binary ] && ok "deb starts with debian-binary" || bad "deb member order"
tar -tvzf "$d"/data.tar.gz >"$work/deb.list"
grep -q ' \./usr/bin/aiagent$' "$work/deb.list" && grep -q ' \./usr/bin/agcmd$' "$work/deb.list" && ok "deb has /usr/bin/aiagent and agcmd" || bad "deb binaries"
grep -q 'usr/lib/systemd/system/aiagent@.service' "$work/deb.list" && ok "deb has the systemd unit" || bad "deb unit"
! grep -E ' \./(etc|usr/local|home|root)' "$work/deb.list" >/dev/null && ok "deb touches no /etc, /usr/local, /home" || bad "deb touches /etc, /usr/local or /home"
! awk '{print $3 "/" $4}' "$work/deb.list" | grep -v '^root/root$' >/dev/null && ok "deb entries are all root/root" || bad "deb owner is not root/root"
tar -xzf "$d"/data.tar.gz -C "$d" ./usr/lib/systemd/system ./usr/lib/aiagent
! grep -rEq '/usr/local/(lib|share)/aiagent|/usr/local/bin/aiagent' "$d/usr/lib/systemd/system" "$d/usr/lib/aiagent" && ok "packaged units and helpers have no /usr/local/.../aiagent path" || bad "a /usr/local path is left in the units or helpers"
tar -xzf "$d"/control.tar.gz -C "$d"
! grep -Ev '^[[:space:]]*(echo|#)' "$d"/postinst | grep -Eq 'curl|wget|systemctl|useradd|adduser' && ok "postinst does no network, systemctl or user creation" || bad "postinst does more than print"

# the .rpm, listed by libarchive (bsdtar reads rpm); a real rpm host checks the rest
if command -v bsdtar >/dev/null 2>&1; then
	bsdtar -tvf "$a/aiagent_${ver}_linux_amd64.rpm" >"$work/rpm.list" 2>&1 || true
	grep -q 'usr/bin/aiagent$' "$work/rpm.list" && grep -q 'usr/lib/systemd/system/aiagent@.service' "$work/rpm.list" && ok "rpm has the binaries and the unit" || bad "rpm contents"
fi

# reproducible: the same commit and SOURCE_DATE_EPOCH, byte-identical packages
sh "$root/packaging/release.sh" --build-only --out "$work/b" "$ver" >"$work/b.log" 2>&1 || bad "second build"
for f in aiagent_${ver}_linux_amd64.deb aiagent_${ver}_linux_amd64.rpm aiagent_${ver}_linux_arm64.deb aiagent_${ver}_linux_arm64.rpm; do
	cmp -s "$a/$f" "$work/b/$f" && ok "reproducible $f" || bad "not reproducible: $f"
done

# --no-packages: the old output, exactly
sh "$root/packaging/release.sh" --build-only --no-packages --out "$work/c" "$ver" >"$work/c.log" 2>&1 || bad "no-packages build"
[ -z "$(ls "$work/c" | grep -E '\.(deb|rpm)$|packages' || true)" ] && ok "--no-packages makes no package and no package list" || bad "--no-packages left package files"
[ "$(awk '{print $2}' "$a/SHA256SUMS")" = "$(awk '{print $2}' "$work/c/SHA256SUMS")" ] && ok "SHA256SUMS lists the same files with or without packages" || bad "SHA256SUMS differs with --no-packages"

[ "$fail" = 0 ] && echo "all checks passed" || { echo "FAILED" >&2; exit 1; }
