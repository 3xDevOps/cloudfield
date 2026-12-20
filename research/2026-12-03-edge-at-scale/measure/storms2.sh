#!/bin/sh
# Second storm pass: the sizes between "recovers" and "does not" on tmpfs,
# and an edge that records origins (-record, what aether-edge serve does
# with --retiring-pairs), where every enrollment is a disk write.
set -u
here=$(cd "$(dirname "$0")" && pwd)
E="taskset -c 1-5 /tmp/edgescale-bin/edgescale"
O="$here/out"
edge="-procs 2 -cpus 6,7"
run() {
	echo "== $*" >>"$O/storms.log"
	$E "$@" -out "$O" >/dev/null 2>>"$O/storms.log" || echo "FAILED: $*" >>"$O/storms.log"
}
storm() {
	name=$1
	shift
	: >"/tmp/edgescale-logs/$name.edge.log"
	run storm -name "$name" $edge "$@"
	sh "$here/logsummary.sh" "/tmp/edgescale-logs/$name.edge.log" >"$O/$name.logsummary.txt"
}
shm="-data-root /dev/shm"
storm storm-tmpfs-kill-2000 -n 2000 -mode kill -runs 3 $shm
storm storm-tmpfs-kill-3000-again -n 3000 -mode kill -runs 3 $shm
run enroll -name enroll-ext4-record -record $edge -n 300 -conc 16 -runs 3
run enroll -name enroll-tmpfs-record -record $edge -n 5000 -conc 256 -runs 3 $shm
storm storm-ext4-kill-300-record -record -n 300 -mode kill -runs 2 -ramp 20
storm storm-ext4-kill-1000-record -record -n 1000 -mode kill -runs 1 -ramp 20
storm storm-tmpfs-kill-3000-record -record -n 3000 -mode kill -runs 2 $shm
echo "== done 2" >>"$O/storms.log"
