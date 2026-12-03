#!/bin/sh
# A1 follow-up d: recovery time with silent guests. Runs ON the track A
# machine as user cf: bgcf.sh a1-rtime-<n> a1-rtime.sh <n>. Take the
# machine's lock first. About 6 minutes for n=8.
# Launches <n> Enhanced sessions (claude, ACP mock) that work 600 s, waits
# until each has streamed ticks, freezes aether.slice, restarts the server,
# keeps the slice frozen until the server logs "recovery: sessions done"
# (or 10 minutes), then thaws and kills the sessions. Records the stop and
# start of the restart, recovery's start, each session's and the whole
# recovery's "took", and one control call every second with its latency.
# Results: ~/spike/a1/rtime-<n>/.
set -u
n=$1
out=$HOME/spike/a1/rtime-$n
mkdir -p "$out"
cd "$out"
cg=/sys/fs/cgroup/aether.slice
now() { date +%s.%N; }
log() { echo "$(now) $*" >> events.log; }
from=$(date '+%Y-%m-%d %H:%M:%S')
i=0
while [ $i -lt "$n" ]; do
  i=$((i + 1))
  cloudfield session 'run sh /workspace/agent.sh "ticks 600"' --agent claude --mode enhanced 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p' >> ids.txt
done
log "launched $(wc -l < ids.txt) sessions"
for id in $(cat ids.txt); do
  w=0
  until cloudfield logs "$id" 2>/dev/null | grep -q 'tick 3 '; do sleep 2; w=$((w + 2)); [ $w -gt 120 ] && break; done
done
log "all streaming"
cloudfield sessions 2>&1 | grep -F -f ids.txt > sessions.before.txt
( while [ ! -e stop ]; do t0=$(now); timeout 30 cloudfield sessions >/dev/null 2>>control.err; rc=$?; echo "$t0 rc=$rc took=$(echo "$(now) - $t0" | bc)" >> control.log; sleep 1; done ) &
sleep 3
echo 1 | sudo tee $cg/cgroup.freeze >/dev/null
log "froze slice"
sleep 5
log "restart"
sudo systemctl restart aether-server
log "restart returned"
w=0
until sudo journalctl -u aether-server --no-pager --since "$from" | grep -q 'recovery: sessions done'; do
  sleep 2; w=$((w + 2)); [ $w -gt 600 ] && break
done
log "recovery done seen"
cloudfield sessions 2>&1 | grep -F -f ids.txt > sessions.recovered.txt
echo 0 | sudo tee $cg/cgroup.freeze >/dev/null
log "thawed slice"
sleep 20
cloudfield sessions 2>&1 | grep -F -f ids.txt > sessions.thaw20.txt
touch stop
sudo journalctl -u aether-server --no-pager --since "$from" > journal.log
for id in $(cat ids.txt); do cloudfield kill "$id" >> kill.log 2>&1; done
sleep 3
for p in $(jobs -p); do kill "$p" 2>/dev/null; done
rm -f stop
log "run done"
grep -o 'recovery: reconnecting sessions.*\|recovery: sessions done.*\|recovery: session done.*' journal.log > recovery.txt
cat recovery.txt
echo RTIME-DONE
