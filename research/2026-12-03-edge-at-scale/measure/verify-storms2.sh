#!/bin/sh
# Verifier's second storm batch: 2,000 servers that send the real agent's
# owner report and directory after ready. Run after verify-storms.sh.
set -u
here=$(cd "$(dirname "$0")" && pwd)
V="$here/out/verify"
E="taskset -c 1-5 /tmp/edgescale-verify/edgescale"
edge="-procs 2 -cpus 6,7 -limit 3m"
storm() {
	name=$1
	shift
	echo "== $(date -u +%H:%M:%S) storm -name $name $*" >>"$V/storms.log"
	: >"/tmp/edgescale-logs/$name.edge.log"
	$E storm -name "$name" $edge "$@" -runs 1 -out "$V" >/dev/null 2>>"$V/storms.log" || echo "FAILED: $name" >>"$V/storms.log"
	sh "$here/logsummary.sh" "/tmp/edgescale-logs/$name.edge.log" >"$V/$name.logsummary.txt"
}
shm="-data-root /dev/shm"
storm v-storm-tmpfs-kill-2000-agent-a -n 2000 -mode kill -agent-msgs $shm
storm v-storm-tmpfs-kill-2000-agent-b -n 2000 -mode kill -agent-msgs $shm
storm v-storm-ext4-kill-2000-agent-a -n 2000 -mode kill -agent-msgs -ramp 40
echo "== $(date -u +%H:%M:%S) done 2" >>"$V/storms.log"
