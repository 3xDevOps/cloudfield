#!/bin/sh
# The measurements whose subject is memory and CPU. edge.db is on tmpfs
# (/dev/shm), where fsync costs nothing. The load generator runs on CPUs
# 1-5. An edge with "-procs 1 -cpus 0" has CPU 0 to itself; any other edge
# shares CPUs 1-5 with the load generator.
set -u
here=$(cd "$(dirname "$0")" && pwd)
E="taskset -c 1-5 /tmp/edgescale-bin/edgescale"
O="$here/out"
one="-procs 1 -cpus 0"
run() {
	echo "== $*" >>"$O/batch-cpu.log"
	$E "$@" -out "$O" -data-root /dev/shm >/dev/null 2>>"$O/batch-cpu.log" || echo "FAILED: $*" >>"$O/batch-cpu.log"
}
mkdir -p "$O"
run idle -steps 1000,5000,10000,20000 -runs 3
run idle -name idle-40k -steps 40000 -runs 1
run splice -conns 1000 -runs 3
run splice -name splice-4000 -conns 4000 -runs 1 -stream 5s
run cpu -name cpu-plain-1core $one -conns 1,8,64 -gib 8 -runs 3
run cpu -name cpu-plain-1core-down $one -conns 8 -gib 8 -runs 3 -dir down
run cpu -name cpu-plain-1core-1k $one -conns 8 -gib 1 -chunk 1024 -runs 3
run cpu -name cpu-plain-multi -conns 1,8,64 -gib 8 -runs 3
run cpu -name cpu-tls-1core -tls $one -conns 1,8,64 -gib 4 -runs 3
run cpu -name cpu-tls-multi -tls -conns 8 -gib 4 -runs 3
run setup -name setup-tmpfs-1core $one -n 3000 -conc 1,8,32 -runs 3
run setup -name setup-tmpfs-multi -n 3000 -conc 8,32 -runs 3
run setup -name setup-tmpfs-1core-bg2000 $one -n 3000 -conc 8 -background 2000 -runs 3
run setup -name setup-tls-tmpfs-1core -tls $one -n 2000 -conc 8 -runs 3
run enroll -name enroll-tmpfs-1core $one -n 5000 -runs 3
run enroll -name enroll-tls-tmpfs-1core -tls $one -n 5000 -runs 3
run relay -name regional-mem -conns 1000 -cpuconns "" -runs 3
run relay -name regional-plain-1core $one -conns 0 -cpuconns 1,8,64 -gib 8 -runs 3
run relay -name regional-tls-1core -tls $one -conns 0 -cpuconns 8 -gib 4 -runs 3
echo "== done" >>"$O/batch-cpu.log"
