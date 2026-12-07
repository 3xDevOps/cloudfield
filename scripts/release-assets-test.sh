#!/bin/sh
set -eu

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

dist="$tmp/dist"
bin="$tmp/bin"
commit=1111111111111111111111111111111111111111
mkdir -p "$bin"
# go version -m names the revision a stub binary holds as its bytes.
cat >"$bin/go" <<'EOF'
#!/bin/sh
printf '%s: go1.26.0\n\tbuild\tvcs.revision=%s\n' "$3" "$(cat "$3")"
EOF
chmod 0755 "$bin/go"
export PATH="$bin:$PATH"

stems="server-linux-amd64 server-linux-arm64 edge-linux-amd64 edge-linux-arm64
linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64.exe windows-arm64.exe"

# build PREFIX writes what the release jobs of a commit that names its
# files PREFIX-* upload: the Go binaries, the bundle, the desktop zips and
# the kernel, beside the two APKs every commit builds.
build() {
	rm -rf "$dist"
	mkdir "$dist"
	for stem in $stems; do
		echo "$commit" >"$dist/$1-$stem"
	done
	for name in aether-android.apk cloudfield-android.apk "$1-android.aab" \
		"$1-desktop-windows-amd64.zip" "$1-desktop-windows-arm64.zip" "$1-vmlinux-x86_64"; do
		echo "$name" >"$dist/$name"
	done
}

run() {
	sh "$script_dir/release-assets.sh" "$dist" "$commit" >"$tmp/out" 2>&1
}

fail() {
	echo "release-assets-test: $1" >&2
	cat "$tmp/out" >&2
	exit 1
}

refuses() {
	if run; then
		fail "accepted $1"
	fi
	grep -qF -- "$2" "$tmp/out" || fail "refused $1 without saying $2"
}

# publishes PREFIX: DIST holds every Go binary under both names as one
# file, cloudfield-android.aab, and the desktop zips and kernel as PREFIX-*.
publishes() {
	{
		for stem in $stems; do
			[ "$dist/cloudfield-$stem" -ef "$dist/aether-$stem" ] ||
				fail "cloudfield-$stem and aether-$stem are not one file"
			printf '%s\n' "cloudfield-$stem" "aether-$stem"
		done
		printf '%s\n' aether-android.apk cloudfield-android.apk cloudfield-android.aab \
			"$1-desktop-windows-amd64.zip" "$1-desktop-windows-arm64.zip" "$1-vmlinux-x86_64"
	} | sort >"$tmp/want"
	ls "$dist" | diff -u "$tmp/want" - || fail "the release from $1-* files is not the set above"
	[ "$(cat "$dist/cloudfield-android.aab")" = "$1-android.aab" ] || fail "cloudfield-android.aab is not the bundle the build wrote"
}

# A commit from before the rename: each Go binary gains its cloudfield-*
# name and the bundle is renamed; the desktop zips and the kernel, which
# only that commit's own binaries read, keep their names.
build aether
run || fail "refused a commit from before the rename"
publishes aether

# A commit after the rename: each Go binary gains its aether-* copy for
# the updaters already installed.
build cloudfield
run || fail "refused a commit after the rename"
publishes cloudfield

# A binary under neither name, or under both, is refused.
build cloudfield
rm "$dist/cloudfield-darwin-arm64"
refuses "a missing binary" "the build wrote neither cloudfield-darwin-arm64 nor aether-darwin-arm64"
build cloudfield
echo "$commit" >"$dist/aether-linux-amd64"
refuses "a binary under both names" "the build wrote both cloudfield-linux-amd64 and aether-linux-amd64"
build aether
rm "$dist/aether-vmlinux-x86_64"
refuses "a missing kernel" "the build wrote neither cloudfield-vmlinux-x86_64 nor aether-vmlinux-x86_64"

# A file the release does not publish is refused, not uploaded.
build cloudfield
echo unsigned >"$dist/cloudfield-android-unsigned.apk"
refuses "a stray file" "the release files are not exactly the ones above"
grep -qx '+cloudfield-android-unsigned.apk' "$tmp/out" || fail "the stray file was not named"

# Every Go binary must name the commit, under each of its names.
build aether
echo 2222222222222222222222222222222222222222 >"$dist/aether-edge-linux-arm64"
refuses "a binary from another commit" "was built from 2222222222222222222222222222222222222222, not $commit"

# An empty file or a symlink is refused.
build cloudfield
: >"$dist/cloudfield-desktop-windows-amd64.zip"
refuses "an empty file" "cloudfield-desktop-windows-amd64.zip is not a non-empty regular file"
build cloudfield
rm "$dist/cloudfield-vmlinux-x86_64"
ln -s cloudfield-android.apk "$dist/cloudfield-vmlinux-x86_64"
refuses "a symlink" "cloudfield-vmlinux-x86_64 is not a non-empty regular file"

echo "release-assets-test: ok"
