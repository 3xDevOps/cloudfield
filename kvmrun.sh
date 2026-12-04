#!/bin/bash
# usage: kvmrun.sh <tree> <pkg> <run-regex> <timeout> [env...]; the vm.mk test-kvm recipe for one tree of wt-cpu-first
. /srv/aether-data/vmspeed/env.sh
W=$V/wt-cpu-first
tree=$1; pkg=$2; run=$3; timeout=$4; shift 4
cd "$W/$tree" || exit 1
export TMPDIR=$W/tmp
dir=$(mktemp -d "$TMPDIR/aether-kvm.XXXXXX") && truncate -s 48G "$dir.xfs" && mkfs.xfs -q -m reflink=1 "$dir.xfs" && \
loop=$(losetup --find --show --direct-io=on "$dir.xfs") && \
trap "umount \"$dir\" || umount -l \"$dir\"; losetup -d \"$loop\"; rm -rf \"$dir\" \"$dir.xfs\"" EXIT && mount -o discard "$loop" "$dir" && \
mkdir "$dir/engine" && go build -o "$dir/aether-server" ./cmd/aether-server && \
echo "DIR $dir tree $tree load $(cat /proc/loadavg) $(date -Is)" && \
env TMPDIR="$dir" AETHER_TEST_KERNEL=/usr/local/lib/aether/vmlinux AETHER_TEST_IMAGE=ghcr.io/3xdevops/aether-standard:latest \
 AETHER_VM_TEST_KERNEL=/usr/local/lib/aether/vmlinux AETHER_VM_TEST_DIR="$dir/engine" AETHER_VM_TEST_SERVER="$dir/aether-server" "$@" \
 go test -count=1 -p 1 -timeout=$timeout -tags kvm -v -run "$run" "$pkg"
rc=$?
echo "EXIT $rc load $(cat /proc/loadavg) $(date -Is)"
exit $rc
