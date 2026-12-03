#!/bin/sh
# Runs made one at a time, after the batches. The batches ran side by side
# and the hypervisor stole CPU time from this VM meanwhile, so the CPU and
# disk numbers are taken again here with nothing else running; every record
# carries /proc/stat's CPU line, which gives the steal during it. The
# kernel's socket accounting also needs a quiet machine. The checks against
# the unmodified binary and of the sign-in scan are separate questions.
set -u
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../.." && pwd)
sh "$here/build.sh" || exit 1
(cd "$repo" && go build -o /tmp/edgescale-bin/aether-edge ./cmd/aether-edge) || exit 1
E="taskset -c 1-5 /tmp/edgescale-bin/edgescale"
O="$here/out"
one="-procs 1 -cpus 0"
run() {
	echo "== $*" >>"$O/after.log"
	$E "$@" -out "$O" >/dev/null 2>>"$O/after.log" || echo "FAILED: $*" >>"$O/after.log"
}
shm="-data-root /dev/shm"
run cpu -name cpu-plain-1core-quiet $one -conns 1,8,64 -gib 8 -runs 3 $shm
run cpu -name cpu-plain-1core-1k-quiet $one -conns 8 -gib 1 -chunk 1024 -runs 3 $shm
run cpu -name cpu-tls-1core-quiet -tls $one -conns 8 -gib 4 -runs 3 $shm
run relay -name regional-plain-1core-quiet $one -conns 0 -cpuconns 8 -gib 8 -runs 3
run setup -name setup-tmpfs-1core-quiet $one -n 3000 -conc 1,8,32 -runs 3 $shm
run setup -name setup-tls-tmpfs-1core-quiet -tls $one -n 2000 -conc 8 -runs 3 $shm
run enroll -name enroll-tmpfs-1core-quiet $one -n 5000 -runs 3 $shm
run enroll -name enroll-tls-tmpfs-1core-quiet -tls $one -n 5000 -runs 3 $shm
run db -name db-quiet -rows 2000 -ops 500 -runs 3 -sustain 5s
run setup -name setup-ext4-quiet -n 300 -conc 1,8,32 -runs 3
run enroll -name enroll-ext4-quiet -n 1000 -conc 256 -runs 3
run signin -accounts 1000,10000,100000,1000000 $shm
run idle -name idle-alone -steps 10000 -runs 2 $shm
run splice -name splice-alone -conns 1000 -runs 2 $shm
run real -steps 1000,5000,10000 $shm
echo "== done" >>"$O/after.log"
