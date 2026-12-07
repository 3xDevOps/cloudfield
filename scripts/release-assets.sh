#!/bin/sh
# Turns the files the release jobs built for COMMIT into exactly the files
# the release publishes, in DIST. Main's workflow builds every commit it
# releases, including one from before the rename that still builds
# aether-* files, so either name is accepted from the build:
#
# - The ten Go binaries go out under both names: installed updaters fetch
#   the aether-* one by its compiled name. A hard link adds the other name.
# - The desktop zips and the guest kernel are read only by the release's
#   own binaries, so each goes out under the one name the commit built.
# - The Android bundle is cloudfield-android.aab whatever the commit built.
#
# Anything else in DIST, a missing file or a file under both names fails.
#
#     sh scripts/release-assets.sh <dist> <commit>
set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: release-assets.sh <dist> <commit>" >&2
	exit 2
fi
commit="$2"
cd "$1"

fail() {
	echo "::error::$1"
	exit 1
}

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT HUP INT TERM

# the STEM sets built to the one of cloudfield-STEM and aether-STEM the
# build wrote.
the() {
	if [ -e "cloudfield-$1" ] && [ -e "aether-$1" ]; then
		fail "the build wrote both cloudfield-$1 and aether-$1"
	elif [ -e "cloudfield-$1" ]; then
		built="cloudfield-$1"
	elif [ -e "aether-$1" ]; then
		built="aether-$1"
	else
		fail "the build wrote neither cloudfield-$1 nor aether-$1"
	fi
}

binaries=""
for stem in server-linux-amd64 server-linux-arm64 edge-linux-amd64 edge-linux-arm64 \
	linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64.exe windows-arm64.exe; do
	the "$stem"
	case $built in
	cloudfield-*) ln "$built" "aether-$stem" ;;
	*) ln "$built" "cloudfield-$stem" ;;
	esac
	binaries="$binaries cloudfield-$stem aether-$stem"
done
the android.aab
[ "$built" = cloudfield-android.aab ] || mv "$built" cloudfield-android.aab
assets="$binaries cloudfield-android.aab aether-android.apk cloudfield-android.apk"
for stem in desktop-windows-amd64.zip desktop-windows-arm64.zip vmlinux-x86_64; do
	the "$stem"
	assets="$assets $built"
done

# Unsigned Android names, other files and directories are refused rather
# than published.
# Word splitting on purpose: asset names contain no spaces.
# shellcheck disable=SC2086
printf '%s\n' $assets | sort >"$tmp"
find . -mindepth 1 -maxdepth 1 | sed 's|^\./||' | sort | diff -u "$tmp" - ||
	fail "the release files are not exactly the ones above"
for asset in $assets; do
	if [ ! -f "$asset" ] || [ ! -s "$asset" ] || [ -L "$asset" ]; then
		fail "$asset is not a non-empty regular file"
	fi
	size=$(wc -c <"$asset" | tr -d ' ')
	if [ "$size" -gt 536870912 ]; then
		fail "$asset is $size bytes, above the 512 MiB any release asset may be"
	fi
done
# go version -m reads the build info; it does not run the binary.
for asset in $binaries; do
	revision=$(go version -m "$asset" | awk '$1 == "build" && $2 ~ /^vcs\.revision=/ { sub(/^vcs\.revision=/, "", $2); print $2 }')
	if [ "$revision" != "$commit" ]; then
		fail "$asset was built from ${revision:-an unknown commit}, not $commit"
	fi
done
