#!/bin/sh
# Machine B: the before matrix, cell by cell, each cell twice, each run stopped
# at 300 s. Environment: EDGE_ADDR, SRC_BASE, OUT (raw output), EDGE_LABEL.
# Progress goes to $OUT/matrix.log. A cell that fails to start is logged and the
# next cell runs.
set -u
here=$(cd "$(dirname "$0")" && pwd)
OUT=${OUT:-$HOME/out/before}
mkdir -p "$OUT"
export OUT
CTL="ssh -i $HOME/.ssh/id_ed25519 -o StrictHostKeyChecking=no azureuser@$EDGE_ADDR sudo /opt/edgescale/edge-ctl.sh"

# cell servers members clients disk record mode
cell() {
	n=$1 m=$2 c=$3 disk=$4 rec=$5 mode=$6
	name="s$n-m$m-c$c-$disk-rec$rec-$mode"
	flags="-n $n -members $m -clients-per-server $c -disk $disk -mode $mode -ramp 100 -client-ramp 60 -populate-limit 40m -limit 300s"
	[ "$rec" = 1 ] && flags="$flags -record"
	$CTL seed "$n" >>"$OUT/matrix.log" 2>&1
	for run in 1 2; do
		[ "$mode" = term ] && [ "$run" = 2 ] && continue
		echo "$(date -u +%FT%TZ) start $name run $run" >>"$OUT/matrix.log"
		NAME=$name timeout 4000 sh "$here/lg.sh" $flags -run $run >>"$OUT/$name.log" 2>&1
		echo "$(date -u +%FT%TZ) end $name run $run exit $?" >>"$OUT/matrix.log"
		sleep 20
	done
}

for n in 1000 2000 5000 10000; do cell $n 5 0 data 0 kill; done
for n in 1000 2000 5000 10000; do cell $n 5 4.8 data 0 kill; done
for n in 2000 5000; do cell $n 50 4.8 data 0 kill; done
for n in 2000 5000; do cell $n 5 4.8 tmpfs 0 kill; done
cell 2000 5 4.8 data 1 kill
cell 2000 5 4.8 data 0 term
echo "$(date -u +%FT%TZ) matrix done" >>"$OUT/matrix.log"
