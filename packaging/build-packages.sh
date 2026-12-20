#!/bin/sh
# packaging/build-packages.sh — make the .deb and .rpm of a release (called by
# release.sh; run by hand to try it).
#
#   sh packaging/build-packages.sh VER BUILD_DIR OUT_DIR ARCH...
#
# BUILD_DIR/linux-<arch>/{aiagent,agcmd} are the binaries release.sh built;
# OUT_DIR gets aiagent_<VER>_linux_<arch>.deb and .rpm for each ARCH (amd64,
# arm64). The packages are made by nfpm, built from the version pinned in
# packaging/nfpm/go.mod and the hashes in packaging/nfpm/go.sum (a separate
# module, so it adds nothing to aiagent's own go.mod). If nfpm cannot be built
# and verified, this stops: it never skips a package.
#
# What a package holds: the two binaries in /usr/bin; the systemd units, helper
# scripts, hooks and completions that `install.sh --with-service` installs
# without --os-users, their /usr/local paths rewritten to /usr; the docs and the
# licence. Rooms with their own OS users (--os-users) are not in the packages:
# the code looks for their helpers under /usr/local, so that stays
# `sudo packaging/setup.sh` from a checkout (docs/INSTALL.md).
# Not in a package: any file under /etc, a user, a started service.
#
# Reproducible: the same commit and binaries give the same bytes. Times come
# from SOURCE_DATE_EPOCH (default: the commit's time), entries are sorted and
# owned by root:root.
set -eu
[ $# -ge 4 ] || { echo "usage: $0 VER BUILD_DIR OUT_DIR ARCH..." >&2; exit 2; }
ver=$1
build=$2
out=$3
shift 3
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
pk="$root/packaging"
: "${SOURCE_DATE_EPOCH:=$(git -C "$root" log -1 --format=%ct)}"
export SOURCE_DATE_EPOCH
maintainer='hotkhwan <hotkhwan@users.noreply.github.com>'

# the pinned tool: built from packaging/nfpm/go.mod + go.sum, never resolved anew
nfpm_dir="$pk/nfpm"
export GOFLAGS=-mod=readonly GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
echo "building deb/rpm with nfpm $(go -C "$nfpm_dir" list -m -f '{{.Version}}' github.com/goreleaser/nfpm/v2)"
nfpm="$(mktemp -d)/nfpm"
go -C "$nfpm_dir" build -o "$nfpm" github.com/goreleaser/nfpm/v2/cmd/nfpm ||
	{ echo "cannot build the pinned nfpm (packaging/nfpm); not making packages. Use --no-packages to release without them." >&2; exit 1; }
"$nfpm" --version >/dev/null || { echo "the built nfpm does not run" >&2; exit 1; }

mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work" "$(dirname "$nfpm")"' EXIT

# the payload, one tree for every arch except the binaries
pay="$work/pay"
mkdir -p "$pay/lib" "$pay/units" "$pay/doc" "$pay/comp"
rewrite() { sed -e 's|/usr/local/lib/aiagent|/usr/lib/aiagent|g' -e 's|/usr/local/bin/aiagent|/usr/bin/aiagent|g' -e 's|/usr/local/share/aiagent|/usr/share/aiagent|g' "$1" > "$2"; }
helpers="host-menu.py agent-box.sh agents-up.sh claude-keep.py ai-quota.py"
units="aiagent@.service aiagent-tmux@.service aiagent-agents@.service aiagent-keep@.service aiagent-keep@.timer aiagent-quota@.service aiagent-quota@.timer"
for f in $helpers; do rewrite "$pk/$f" "$pay/lib/$f"; done
for u in $units; do rewrite "$pk/$u" "$pay/units/$u"; done
cp "$root/README.md" "$root/docs/INSTALL.md" "$root/CHANGELOG.md" "$pay/doc/"
cp "$root/LICENSE" "$pay/doc/copyright"
cp "$pk/completions/_agcmd" "$pay/comp/_agcmd"
cp "$pk/completions/agcmd.bash" "$pay/comp/agcmd"
cp "$pk/pkg-postinst.sh" "$work/postinst"

for arch in "$@"; do
	case "$arch" in amd64 | arm64) ;; *) echo "unknown arch $arch" >&2; exit 2 ;; esac
	for b in aiagent agcmd; do [ -s "$build/linux-$arch/$b" ] || { echo "missing $build/linux-$arch/$b" >&2; exit 1; }; done
	cfg="$work/nfpm-$arch.yaml"
	{
		cat <<EOF_HEAD
name: aiagent
arch: $arch
platform: linux
version: $ver
section: utils
priority: optional
maintainer: "$maintainer"
vendor: hotkhwan
homepage: https://github.com/hotkhwan/aiagent
license: Apache-2.0
description: |
  monitor Claude Code, Codex and Antigravity sessions in tmux
  AI Agent World watches the coding agents running in tmux on this machine and
  serves a web page for them (a village, a tasks board, review pages).
  .
  This package installs the aiagent and agcmd binaries and the systemd unit
  templates. It starts nothing and creates no user; see
  /usr/share/doc/aiagent/INSTALL.md.
depends:
  - tmux
  - python3
scripts:
  postinstall: $work/postinst
deb:
  compression: gzip
rpm:
  compression: gzip
  group: Development/Tools
contents:
  - src: $build/linux-$arch/agcmd
    dst: /usr/bin/agcmd
    file_info: {mode: 0755, owner: root, group: root}
  - src: $build/linux-$arch/aiagent
    dst: /usr/bin/aiagent
    file_info: {mode: 0755, owner: root, group: root}
  - dst: /usr/lib/aiagent
    type: dir
    file_info: {mode: 0755, owner: root, group: root}
  - dst: /usr/share/doc/aiagent
    type: dir
    file_info: {mode: 0755, owner: root, group: root}
EOF_HEAD
		for f in $(printf '%s\n' $helpers | sort); do
			printf '  - src: %s\n    dst: /usr/lib/aiagent/%s\n    file_info: {mode: 0755, owner: root, group: root}\n' "$pay/lib/$f" "$f"
		done
		for u in $(printf '%s\n' $units | sort); do
			printf '  - src: %s\n    dst: /usr/lib/systemd/system/%s\n    file_info: {mode: 0644, owner: root, group: root}\n' "$pay/units/$u" "$u"
		done
		cat <<EOF_TAIL
  - src: $pay/comp/agcmd
    dst: /usr/share/bash-completion/completions/agcmd
    file_info: {mode: 0644, owner: root, group: root}
  - src: $pay/comp/_agcmd
    dst: /usr/share/zsh/site-functions/_agcmd
    file_info: {mode: 0644, owner: root, group: root}
  - src: $pay/doc/CHANGELOG.md
    dst: /usr/share/doc/aiagent/CHANGELOG.md
    file_info: {mode: 0644, owner: root, group: root}
  - src: $pay/doc/INSTALL.md
    dst: /usr/share/doc/aiagent/INSTALL.md
    file_info: {mode: 0644, owner: root, group: root}
  - src: $pay/doc/README.md
    dst: /usr/share/doc/aiagent/README.md
    file_info: {mode: 0644, owner: root, group: root}
  - src: $pay/doc/copyright
    dst: /usr/share/doc/aiagent/copyright
    file_info: {mode: 0644, owner: root, group: root}
EOF_TAIL
	} > "$cfg"
	for fmt in deb rpm; do
		echo "building $fmt for linux/$arch"
		"$nfpm" package --config "$cfg" --packager "$fmt" --target "$out/aiagent_${ver}_linux_${arch}.$fmt" >/dev/null
		[ -s "$out/aiagent_${ver}_linux_${arch}.$fmt" ] || { echo "nfpm made no $fmt for $arch" >&2; exit 1; }
	done
done
