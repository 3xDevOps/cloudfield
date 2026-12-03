#!/bin/sh
# The fake agent of the spike's test repository: Cloudfield runs it inside a
# session as `sh /workspace/agent.sh "<task>"` (Standard and Background).
# The task is "ticks <n>": print one line a second for n seconds, each with
# the guest's clock, and append the same line to ticks.log in the checkout,
# so the turn streams output and the git watch has an uncommitted change.
n=$(echo "$1" | sed -n 's/.*ticks \([0-9][0-9]*\).*/\1/p' | head -1)
n=${n:-30}
i=0
while [ "$i" -lt "$n" ]; do
  i=$((i + 1))
  line="tick $i $(date +%s.%N)"
  echo "$line"
  echo "$line" >> /workspace/ticks.log
  sleep 1
done
echo "agent done after $n ticks"
