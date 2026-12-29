#!/bin/sh
# An offline stand-in for an already finished build, including the old
# checkout case where the release has no source packager of its own.
set -eu
pack=$(cd "$(dirname "$0")/../images/kernel" && pwd)/source.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
linux=linux-6.1.2
binary=cloudfield-vmlinux-x86_64
mkdir -p "$linux/LICENSES/preferred" "$linux/LICENSES/exceptions" repo/images/kernel cache dist extracted
printf 'upstream source\n' > "$linux/main.c"
printf 'terms\n' > "$linux/COPYING"
printf 'license\n' > "$linux/LICENSES/preferred/GPL-2.0"
printf 'exception\n' > "$linux/LICENSES/exceptions/Linux-syscall-note"
tar -cJf "cache/$linux.tar.xz" "$linux"
sum=$(sha256sum "cache/$linux.tar.xz" | cut -d' ' -f1)
printf 'version=6.1.2\nsha256=%s\n' "$sum" > repo/images/kernel/build.sh
printf 'CONFIG_SMP=y\n' > repo/images/kernel/config-x86_64
printf 'CONFIG_SMP=y\nCONFIG_64BIT=y\n' > "dist/$binary.config"
printf 'image\n' > "dist/$binary"
expected=$(sha256sum "dist/$binary" | cut -d' ' -f1)
printf 'include vm.mk\n' > repo/Makefile
printf 'kernel:\n' > repo/vm.mk
printf 'tooling license\n' > repo/LICENSE
touch repo/unrelated cache/unrelated
package() { sh "$pack" repo cache dist "$expected"; }
package
tar -xf "dist/$binary-source.tar" -C extracted
src=extracted/$binary-source
(cd "$src" && sha256sum --check --strict SHA256SUMS)
(cd dist && sha256sum --check --strict "../$src/vmlinux.sha256")
cmp "cache/$linux.tar.xz" "$src/$linux.tar.xz"
cmp "$linux/LICENSES/preferred/GPL-2.0" "$src/GPL-2.0"
cmp "$linux/LICENSES/exceptions/Linux-syscall-note" "$src/Linux-syscall-note"
cmp "dist/$binary.config" "$src/.config"
cmp repo/images/kernel/build.sh "$src/images/kernel/build.sh"
test ! -e "$src/unrelated"
rm "dist/$binary-source.tar"
reject() {
	if package >/dev/null 2>&1; then echo "packaged $1" >&2; exit 1; fi
	test ! -e "dist/$binary-source.tar"
}
printf 'different\n' > "dist/$binary"
reject 'a different kernel'
printf 'image\n' > "dist/$binary"
printf 'CONFIG_SMP=n\n' > "dist/$binary.config"
reject 'a mismatched configuration'
cp repo/images/kernel/config-x86_64 "dist/$binary.config"
printf 'corruption\n' >> "cache/$linux.tar.xz"
reject 'an unverified Linux archive'
