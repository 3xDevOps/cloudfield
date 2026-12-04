#!/bin/bash
# usage: bench.sh <label> <tree> launch|wake <busy> <runs>
# One arm of the experiment under the KVM lock, with the test process (the
# server side) at the weight aether-server.service has.
W=/srv/aether-data/vmspeed/wt-cpu-first
label=$1; tree=$2; what=$3; busy=$4; runs=$5
case $what in
launch) pkg=./internal/scheduler/; run="^TestKVMBenchLaunchUnderLoad$" ;;
wake) pkg=./internal/runtime/vm/; run="^TestKVMBenchWakeUnderLoad$" ;;
*) exit 2 ;;
esac
flock /srv/aether-data/vmspeed/kvm.lock systemd-run --scope --quiet --slice=system.slice -p CPUWeight=10000 \
  $W/kvmrun.sh $tree $pkg "$run" 45m CPUFIRST_BUSY=$busy CPUFIRST_RUNS=$runs > $W/logs/$label.log 2>&1
grep -E "RUN [0-9]|SUMMARY|before the runs|after the runs|^EXIT|^--- |FAIL|panic" $W/logs/$label.log
