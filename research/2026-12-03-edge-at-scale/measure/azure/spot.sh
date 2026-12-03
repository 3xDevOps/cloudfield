#!/bin/sh
# Machine B: one run each of the cells in which the edge hit the memory guard,
# with the guard-kill time recorded. Environment as matrix.sh.
set -u
here=$(cd "$(dirname "$0")" && pwd)
OUT=${OUT:-$HOME/out/guardtime}
mkdir -p "$OUT"
export OUT
CTL="ssh -i $HOME/.ssh/id_ed25519 -o StrictHostKeyChecking=no azureuser@$EDGE_ADDR sudo /opt/edgescale/edge-ctl.sh"
run() {
	name=$1
	shift
	NAME=$name timeout 4000 sh "$here/lg.sh" "$@" -disk data -mode kill -ramp 100 -client-ramp 60 -populate-limit 40m -limit 300s -run 1 >>"$OUT/$name.log" 2>&1
	sleep 20
}
$CTL seed 10000 >>"$OUT/spot.log" 2>&1
$CTL seed 5000 >>"$OUT/spot.log" 2>&1
$CTL seed 2000 >>"$OUT/spot.log" 2>&1
run s10000-m5-c0-data-rec0-kill -n 10000 -members 5 -clients-per-server 0
run s2000-m5-c4.8-data-rec0-kill -n 2000 -members 5 -clients-per-server 4.8
run s5000-m5-c4.8-data-rec0-kill -n 5000 -members 5 -clients-per-server 4.8
echo "spot done" >>"$OUT/spot.log"
