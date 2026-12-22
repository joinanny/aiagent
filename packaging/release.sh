#!/bin/sh
# packaging/release.sh — cut an aiagent release (the owner, on the release Mac).
#
#   ./packaging/release.sh 0.36.0
#
# Refuses unless the tree is clean, on main, and 0.36.0 is the Version in
# internal/world/version.go. Builds aiagent and agcmd for darwin/arm64,
# darwin/amd64, linux/amd64 and linux/arm64 into
# dist/aiagent_<ver>_<os>_<arch>.tar.gz, writes SHA256SUMS over the archives and
# SHA256SUMS.sig (ed25519, base64) with the release key, checks every archive
# the way an installed aiagent will, then tags v<ver>, pushes the tag, publishes
# the GitHub release with the commits since the previous tag as notes, and
# prunes older GitHub releases beyond $AIAGENT_KEEP_RELEASES (default 5) so
# build archives do not accumulate (git tags and CHANGELOG.md are preserved).
#
# Packages: with the archives it also builds aiagent_<ver>_linux_<arch>.deb and
# .rpm for amd64 and arm64 (packaging/build-packages.sh, nfpm pinned in
# packaging/nfpm) and lists them in SHA256SUMS.packages, signed to
# SHA256SUMS.packages.sig. SHA256SUMS itself still lists only the archives: an
# aiagent installed before packages existed refuses any other line there.
#   --no-packages     release the archives only, as before
#   --build-only      build into --out DIR (default: a new temp folder), signing,
#                     tagging and publishing nothing, and checking no key or
#                     branch; this is what packaging/test-release-build.sh runs
#   --out DIR         where --build-only puts the files
# AIAGENT_BUILD_PLATFORMS ("linux/amd64 linux/arm64") limits the platforms; for
# tests only, a real release always builds all four.
#
# The private key: $AIAGENT_RELEASE_KEY, default
# ~/.aiagent-keys/aiagent-release-ed25519.pem. Its public half is compiled into
# aiagent (internal/world/release_pubkey.go); a release signed with any other key
# is refused by every installed machine, and by this script before publishing.
set -eu

usage="usage: $0 [--no-packages] [--build-only [--out DIR]] MAJOR.MINOR.PATCH"
packages=yes
build_only=no
out=""
ver=""
while [ $# -gt 0 ]; do
	case "$1" in
	--no-packages) packages=no ;;
	--build-only) build_only=yes ;;
	--out)
		[ $# -gt 1 ] || { echo "$usage" >&2; exit 2; }
		out="$2"
		shift
		;;
	-*) echo "$usage" >&2; exit 2 ;;
	*)
		[ -z "$ver" ] || { echo "$usage" >&2; exit 2; }
		ver="${1#v}"
		;;
	esac
	shift
done
echo "$ver" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || { echo "$usage" >&2; exit 2; }
[ -z "$out" ] || [ "$build_only" = yes ] || { echo "--out is only for --build-only" >&2; exit 2; }

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
key="${AIAGENT_RELEASE_KEY:-$HOME/.aiagent-keys/aiagent-release-ed25519.pem}"
tag="v$ver"

if [ "$build_only" = no ]; then
	# a checkout that carries a PRIVATE_BUILD marker holds code that is not published: this
	# script tags and publishes to the PUBLIC repository, so it must never run there
	[ ! -e "$root/PRIVATE_BUILD" ] || { echo "PRIVATE_BUILD is present: this tree holds unpublished code; releases are cut from the public repository only" >&2; exit 1; }
	[ "$(git -C "$root" rev-parse --abbrev-ref HEAD)" = main ] || { echo "not on main" >&2; exit 1; }
	# tracked files must be committed; untracked files only matter if the build
	# would pick them up (Go sources, go.mod/go.sum, embedded web files)
	[ -z "$(git -C "$root" status --porcelain --untracked-files=no)" ] || { echo "the tree is not clean" >&2; exit 1; }
	[ -z "$(git -C "$root" ls-files --others --exclude-standard -- '*.go' go.mod go.sum 'web/*')" ] || { echo "untracked files would go into the build" >&2; exit 1; }
	code_ver=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' "$root/internal/world/version.go")
	[ "$code_ver" = "$ver" ] || { echo "internal/world/version.go says $code_ver, not $ver" >&2; exit 1; }
	if git -C "$root" rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
		echo "tag $tag already exists" >&2
		exit 1
	fi
	command -v gh >/dev/null 2>&1 || { echo "gh (GitHub CLI) is needed" >&2; exit 1; }

	if [ ! -e "$key" ]; then
		mkdir -p "$(dirname "$key")"
		go -C "$root" run ./tools/releasesign keygen -key "$key"
		chmod 600 "$key"
		echo "made a NEW release key at $key. Its public half:" >&2
		go -C "$root" run ./tools/releasesign pubkey -key "$key" >&2
		echo "put it in internal/world/release_pubkey.go (and packaging/release-pubkey.pem), release that by building, then run this again" >&2
		exit 1
	fi
	[ "$(stat -f %Lp "$key" 2>/dev/null || stat -c %a "$key")" = 600 ] || { echo "$key must be mode 600" >&2; exit 1; }
fi

if [ "$build_only" = yes ]; then
	dist="${out:-$(mktemp -d)}"
	# never empty a folder the caller named: it must be new or empty
	[ ! -d "$dist" ] || [ -z "$(ls -A "$dist")" ] || { echo "--out $dist is not empty" >&2; exit 1; }
	echo "build only: nothing is signed, tagged or published; files go to $dist"
else
	dist="$root/dist"
	rm -rf "$dist"
fi
mkdir -p "$dist"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

for p in ${AIAGENT_BUILD_PLATFORMS:-darwin/arm64 darwin/amd64 linux/amd64 linux/arm64}; do
	os=${p%/*}
	arch=${p#*/}
	d="$stage/$os-$arch"
	mkdir -p "$d"
	echo "building $os/$arch"
	for b in aiagent agcmd; do
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go -C "$root" build -trimpath -ldflags "-s -w" -o "$d/$b" "./cmd/$b"
	done
	# exactly two plain files: no AppleDouble ._ entries, no extended attributes
	COPYFILE_DISABLE=1 tar --format ustar --no-xattrs --no-mac-metadata -czf "$dist/aiagent_${ver}_${os}_${arch}.tar.gz" -C "$d" aiagent agcmd
done

if [ "$packages" = yes ]; then
	archs=""
	for p in ${AIAGENT_BUILD_PLATFORMS:-darwin/arm64 darwin/amd64 linux/amd64 linux/arm64}; do
		case "$p" in linux/*) archs="$archs ${p#*/}" ;; esac
	done
	echo "building deb/rpm packages for$archs"
	# no `|| true`: if nfpm cannot be built and verified, the release stops here
	sh "$root/packaging/build-packages.sh" "$ver" "$stage" "$dist" $archs
fi

(cd "$dist" && shasum -a 256 aiagent_*.tar.gz > SHA256SUMS)
if [ "$packages" = yes ]; then
	(cd "$dist" && shasum -a 256 aiagent_*.deb aiagent_*.rpm > SHA256SUMS.packages)
fi
if [ "$build_only" = yes ]; then
	cat "$dist"/SHA256SUMS
	[ ! -e "$dist/SHA256SUMS.packages" ] || cat "$dist/SHA256SUMS.packages"
	echo "build only: done ($dist)"
	exit 0
fi
go -C "$root" run ./tools/releasesign sign -key "$key" -in "$dist/SHA256SUMS" -out "$dist/SHA256SUMS.sig"
if [ "$packages" = yes ]; then
	go -C "$root" run ./tools/releasesign sign -key "$key" -in "$dist/SHA256SUMS.packages" -out "$dist/SHA256SUMS.packages.sig"
fi
go -C "$root" run ./tools/releasesign check -in "$dist"
cat "$dist/SHA256SUMS"

prev=$(git -C "$root" describe --tags --abbrev=0 2>/dev/null || true)
notes="$stage/notes.md"
if [ -n "$prev" ]; then
	git -C "$root" log --no-merges --format='- %s' "$prev..HEAD" > "$notes"
else
	git -C "$root" log --no-merges --format='- %s' -n 30 > "$notes"
fi
cat >> "$notes" <<'EOF_NOTES'

Installed machines update from the 🔔 on the page; it verifies the signature itself.
To check a download by hand, see "Install from a release" in the README.
EOF_NOTES

git -C "$root" tag -a "$tag" -m "aiagent $ver"
git -C "$root" push origin "$tag"
assets="$dist/SHA256SUMS $dist/SHA256SUMS.sig"
for f in "$dist"/aiagent_*.tar.gz "$dist"/aiagent_*.deb "$dist"/aiagent_*.rpm "$dist/SHA256SUMS.packages" "$dist/SHA256SUMS.packages.sig"; do
	[ -e "$f" ] && assets="$assets $f"
done
# shellcheck disable=SC2086
gh release create "$tag" --repo joinanny/aiagent --title "aiagent $ver" --notes-file "$notes" $assets
echo "released $tag"

keep="${AIAGENT_KEEP_RELEASES:-5}"
old_tags=$(gh release list --repo joinanny/aiagent --limit 100 --json tagName --jq '.[].tagName' | awk -v k="$keep" 'NR > k')
if [ -n "$old_tags" ]; then
	for old in $old_tags; do
		gh release delete "$old" --repo joinanny/aiagent --yes
		echo "pruned old release $old (kept newest $keep; git tag & CHANGELOG.md preserved)"
	done
fi
