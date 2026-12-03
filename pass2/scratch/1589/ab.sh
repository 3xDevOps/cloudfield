#!/bin/bash
# usage: ab.sh <bash-binary> <runs>
cd /tmp/lead/scratch/1589
b=$1; n=$2; fail=0
for i in $(seq 1 "$n"); do
  if ! SCRATCH_LOG=$PWD/sup-$b-$i.log SCRATCH_BASH=$PWD/$b timeout 60 ${TESTBIN:-./devexec.test} -test.run '^TestSupervisorStopHangsUpInteractiveLoginShell$' > ab-$b-$i.log 2>&1; then
    fail=$((fail+1))
  fi
done
echo "$b failed $fail of $n"
