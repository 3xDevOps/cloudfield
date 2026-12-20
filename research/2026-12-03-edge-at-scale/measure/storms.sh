#!/bin/sh
# Restart storms, one at a time. The edge child gets CPUs 6 and 7 to itself
# (GOMAXPROCS 2); the fake servers run on CPUs 1-5. A run that does not
# recover within the limit is recorded as such, and its edge log, which ends
# with a goroutine dump, is summarized into out/<name>.logsummary.txt.
set -u
here=$(cd "$(dirname "$0")" && pwd)
E="taskset -c 1-5 /tmp/edgescale-bin/edgescale"
O="$here/out"
edge="-procs 2 -cpus 6,7"
storm() {
	name=$1
	shift
	echo "== storm -name $name $*" >>"$O/storms.log"
	: >"/tmp/edgescale-logs/$name.edge.log"
	$E storm -name "$name" $edge "$@" -out "$O" >/dev/null 2>>"$O/storms.log" || echo "FAILED: $name" >>"$O/storms.log"
	sh "$here/logsummary.sh" "/tmp/edgescale-logs/$name.edge.log" >"$O/$name.logsummary.txt"
}
shm="-data-root /dev/shm"
storm storm-tmpfs-kill-1000 -n 1000 -mode kill -runs 3 $shm
storm storm-tmpfs-kill-3000 -n 3000 -mode kill -runs 2 $shm
storm storm-tmpfs-kill-5000 -n 5000 -mode kill -runs 2 $shm
storm storm-tmpfs-drain-3000 -n 3000 -mode drain -runs 2 $shm
storm storm-ext4-kill-300 -n 300 -mode kill -runs 2 -ramp 40
storm storm-ext4-kill-1000 -n 1000 -mode kill -runs 2 -ramp 40
storm storm-ext4-drain-1000 -n 1000 -mode drain -runs 2 -ramp 40
echo "== done" >>"$O/storms.log"
