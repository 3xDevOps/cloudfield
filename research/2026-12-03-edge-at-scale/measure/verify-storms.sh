#!/bin/sh
# Verifier's storm reruns, one at a time, as storms.sh runs them: edge child
# on CPUs 6 and 7 (GOMAXPROCS 2), fake servers on CPUs 1-5, limit 3 minutes.
# Each size runs as two separate invocations of one restart each, so a run
# that does not recover does not end the second. "-agent-msgs" runs send the
# owner report and directory the real agent sends after every ready.
set -u
here=$(cd "$(dirname "$0")" && pwd)
V="$here/out/verify"
E="taskset -c 1-5 /tmp/edgescale-verify/edgescale"
edge="-procs 2 -cpus 6,7 -limit 3m"
mkdir -p "$V" /tmp/edgescale-logs
storm() {
	name=$1
	shift
	echo "== $(date -u +%H:%M:%S) storm -name $name $*" >>"$V/storms.log"
	: >"/tmp/edgescale-logs/$name.edge.log"
	$E storm -name "$name" $edge "$@" -runs 1 -out "$V" >/dev/null 2>>"$V/storms.log" || echo "FAILED: $name" >>"$V/storms.log"
	sh "$here/logsummary.sh" "/tmp/edgescale-logs/$name.edge.log" >"$V/$name.logsummary.txt"
}
shm="-data-root /dev/shm"
for n in 1000 2000 3000; do
	storm "v-storm-tmpfs-kill-$n-a" -n $n -mode kill $shm
	storm "v-storm-tmpfs-kill-$n-b" -n $n -mode kill $shm
done
storm v-storm-tmpfs-kill-1000-agent-a -n 1000 -mode kill -agent-msgs $shm
storm v-storm-tmpfs-kill-1000-agent-b -n 1000 -mode kill -agent-msgs $shm
storm v-storm-ext4-kill-1000-agent-a -n 1000 -mode kill -agent-msgs -ramp 40
storm v-storm-ext4-kill-1000-agent-b -n 1000 -mode kill -agent-msgs -ramp 40
storm v-storm-ext4-kill-1000-a -n 1000 -mode kill -ramp 40
echo "== $(date -u +%H:%M:%S) done" >>"$V/storms.log"
