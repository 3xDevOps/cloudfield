#!/bin/sh
# The measurements whose subject is edge.db on a real filesystem: /tmp, ext4
# on this sandbox's virtual disk. Runs on CPUs 6 and 7, beside batch-cpu.sh.
set -u
here=$(cd "$(dirname "$0")" && pwd)
E="taskset -c 6,7 /tmp/edgescale-bin/edgescale"
O="$here/out"
run() {
	echo "== $*" >>"$O/batch-disk.log"
	$E "$@" -out "$O" >/dev/null 2>>"$O/batch-disk.log" || echo "FAILED: $*" >>"$O/batch-disk.log"
}
mkdir -p "$O"
run db -rows 10000 -ops 1000 -runs 3 -sustain 10s
run setup -name setup-ext4 -n 300 -conc 1,8,32 -runs 3
run enroll -name enroll-ext4 -n 1000 -conc 256 -runs 3
echo "== done" >>"$O/batch-disk.log"
