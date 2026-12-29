#!/bin/sh
# Package the inputs of a completed build. For an older release use its
# checkout as $1, not this script's checkout. Never source the old build.sh.
set -eu
export LC_ALL=C
[ "$#" = 4 ] || { echo "usage: $0 checkout kernel-cache build-dir expected-vmlinux-sha256" >&2; exit 2; }
root=$(cd "$1" && pwd)
cache=$(cd "$2" && pwd)
cd "$3"
binary=cloudfield-vmlinux-x86_64
bundle=$binary-source
script=$root/images/kernel/build.sh
version=$(sed -n 's/^version=\([0-9][0-9.]*\)$/\1/p' "$script")
sum=$(sed -n 's/^sha256=\([a-f0-9]\{64\}\)$/\1/p' "$script")
case $version in ''|*[!0-9.]*) echo 'missing or ambiguous Linux version' >&2; exit 1 ;; esac
[ "${#sum}" = 64 ] && [ "${#4}" = 64 ] || { echo 'missing or ambiguous SHA-256' >&2; exit 1; }
archive=linux-$version.tar.xz
work=$(mktemp -d .kernel-source.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
printf '%s  %s\n' "$4" "$binary" > "$work/vmlinux.sha256"
sha256sum --check "$work/vmlinux.sha256"
cp "$binary.config" "$work/.config"
grep '^CONFIG_' "$root/images/kernel/config-x86_64" > "$work/options"
if grep -vxF -f "$work/.config" "$work/options" >&2; then
	echo 'kernel config does not match the build options' >&2
	exit 1
else
	[ "$?" = 1 ] || exit 1
fi
# Keep the upstream archive intact; no repacking of the Linux tree. Read
# the licenses out of those exact bytes, not the builder's /usr/share.
(
	cd "$cache"
	printf '%s  %s\n' "$sum" "$archive" | sha256sum --check -
)
for path in COPYING LICENSES/preferred/GPL-2.0 LICENSES/exceptions/Linux-syscall-note; do
	tar -xOJf "$cache/$archive" --occurrence=1 "linux-$version/$path" > "$work/${path##*/}"
	test -s "$work/${path##*/}"
done
cat > "$work/README" <<EOF
Linux $version, x86_64 guest kernel (GPL-2.0 with Linux-syscall-note).
See COPYING, GPL-2.0 and Linux-syscall-note. All upstream notices and
source are in $archive. LICENSE and NOTICE cover Cloudfield's
separate build tooling, not Linux. .config is the effective build config.

From this directory on x86_64 Linux with Docker and GNU Make:
  sha256sum -c SHA256SUMS
  mkdir -p cache && cp $archive cache/
  make kernel KERNEL_CACHE="\$PWD/cache"
  (cd dist && sha256sum -c ../vmlinux.sha256)
The pinned build container and Debian snapshot require network access.
To use a modified build, install dist/$binary as a readable
file at a custom path and set the server's --vm-kernel to that path.
Do not overwrite the managed copy in /usr/local/lib/cloudfield.
EOF
# Use explicit inputs, never an entire checkout or a shared download cache.
set -- Makefile vm.mk LICENSE images/kernel/build.sh images/kernel/config-x86_64
if [ -f "$root/NOTICE" ]; then set -- "$@" NOTICE; fi
if [ -f "$root/images/kernel/source.sh" ]; then set -- "$@" images/kernel/source.sh; fi
(cd "$root" && sha256sum "$@") > "$work/SHA256SUMS"
printf '%s  %s\n' "$sum" "$archive" >> "$work/SHA256SUMS"
(cd "$work" && sha256sum .config COPYING GPL-2.0 Linux-syscall-note vmlinux.sha256 README) >> "$work/SHA256SUMS"
tar --owner=0 --group=0 --numeric-owner --mtime=@0 --mode='u+rw,go+r,go-w' \
	--transform="s,^,$bundle/," -cf "$work/source.tar" \
	-C "$root" "$@" -C "$cache" "$archive" \
	-C "$PWD/$work" .config COPYING GPL-2.0 Linux-syscall-note vmlinux.sha256 README SHA256SUMS
mv "$work/source.tar" "$bundle.tar"
