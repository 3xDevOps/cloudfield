#!/bin/bash
# usage: repro.sh <runs> <busy> <logdir>
runs=${1:-60}; busy=${2:-8}; logs=${3:-/tmp/lead/scratch/1589/logs}
mkdir -p "$logs"
pids=()
for i in $(seq 1 "$busy"); do
  bash -c 'while :; do :; done' &
  pids+=($!)
done
echo "busy pids: ${pids[*]}" > "$logs/busy.pids"
fail=0
for i in $(seq 1 "$runs"); do
  if ! timeout 60 /tmp/lead/scratch/1589/devexec.test -test.run '^TestSupervisorStopHangsUpInteractiveLoginShell$' -test.v > "$logs/run-$i.log" 2>&1; then
    fail=$((fail+1)); echo "FAIL run $i"
  fi
done
for p in "${pids[@]}"; do kill "$p"; done
echo "failed $fail of $runs"
