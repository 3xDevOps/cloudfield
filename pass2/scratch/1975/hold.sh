#!/bin/sh
# usage: hold.sh <SCRATCH_HOLD> <runs> <test regexp>
cd /tmp/wt/cause-1975/internal/edge/edgetest || exit 1
pass=0; fail=0
for i in $(seq "$2"); do
  if SCRATCH_HOLDER="$4" SCRATCH_HOLD=$1 /tmp/wt-scripts/1975/edgetest.hold -test.run "$3" -test.count=1 > /tmp/wt-scripts/1975/hold-$1-$i.log 2>&1; then pass=$((pass+1)); else fail=$((fail+1)); fi
done
echo "hold=$1 runs=$2 pass=$pass fail=$fail load=$(cut -d' ' -f1 /proc/loadavg)"
