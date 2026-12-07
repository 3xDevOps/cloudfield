#!/bin/sh
# A1 Variant R2. Runs ON the track A machine as user cf (who has sudo and the
# linked client): bgcf.sh a1-r2 a1-r2.sh [label]. About 20 minutes. It
# freezes aether.slice and restarts the server twice: take the machine's
# lock first. Results: ~/spike/a1/<label, default R2-slice-300>/.
#
# The nearest today's code has to "reattach at thaw": four sessions (S fake
# Standard, E claude/ACP mock Enhanced, B fake Background, BA codex/ACP mock
# Background) work 480 s each (one tick a second, appended to ticks.log in
# the checkout). 40 s in, aether.slice is frozen and 5 s later the server
# restarts (recovery meets silent guests, as in Variant R); the slice thaws
# 300 s after the freeze; 30 s after the thaw the server restarts once more,
# so recovery now meets guests that answer. Recorded, every 20 s and at each
# step: each session's status, ticks in the checkout (what the agent did)
# against ticks in the server's log (what the server recorded), the git
# watch's snapshot count and the last tick in the newest snapshot; clients
# (read-only attach on S, logs --follow on E and BA, an ssh probe on all)
# are opened again after the second restart.
set -u
label=${1:-R2-slice-300}
out=$HOME/spike/a1/$label
mkdir -p "$out"
cd "$out"
cg=/sys/fs/cgroup/aether.slice
names="S E B BA"
stamp='BEGIN{$|=1} printf "%.3f %s", time, $_'
now() { date +%s.%N; }
log() { echo "$(now) $*" >> events.log; }
launch() { cloudfield session "$3" --agent "$1" --mode "$2" 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p'; }
snapinfo() { # id
  g="sudo git --git-dir=/var/lib/aether/checkouts/$1.diffsnap"
  echo "history=$($g for-each-ref refs/aether/history 2>/dev/null | wc -l) snapshot_last=[$($g show refs/aether/latest:ticks.log 2>/dev/null | tail -1 | cut -d' ' -f1-2)]"
}
status() { # tag [nossh: the guests are frozen, do not ask them]
  echo "== $1 $(now)" >> sessions.log
  cloudfield sessions 2>&1 | grep -F -f ids.txt >> sessions.log
  for n in $names; do
    id=$(cat id.$n)
    echo "$(now) $1 $n status=[$(cloudfield sessions 2>/dev/null | grep "^$id " | awk '{print $2, $3}')] ticks_in_checkout=$([ "${2:-}" = nossh ] && echo - || timeout 15 cloudfield ssh "$id" 'grep -c ^tick /workspace/ticks.log' 2>/dev/null | tail -1) ticks_in_server_log=$(cloudfield logs "$id" 2>/dev/null | grep -o 'tick [0-9]* ' | sort -u | wc -l) $(snapinfo "$id") frozen=$(sed -n 's/^frozen //p' $cg/aether-vm-$id.service/cgroup.events 2>/dev/null)" >> state.log
  done
}
clients() { # suffix
  probe='while :; do echo "$(date +%s.%N) $(cut -d" " -f1 /proc/uptime) $(grep -c ^tick /workspace/ticks.log)"; sleep 1; done'
  for n in $names; do
    ( cloudfield ssh "$(cat id.$n)" "$probe" 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "ssh.$n.$1.log" ) &
  done
  ( script -qfc "cloudfield attach --read-only $(cat id.S)" /dev/null 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "attach.S.$1.log" ) &
  for n in E BA; do
    ( cloudfield logs --follow "$(cat id.$n)" 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "logs.$n.$1.log" ) &
  done
}
from=$(date '+%Y-%m-%d %H:%M:%S')
launch fake standard "ticks 480" > id.S
launch claude enhanced 'run sh /workspace/agent.sh "ticks 480"' > id.E
launch fake background "ticks 480" > id.B
launch codex background 'run sh /workspace/agent.sh "ticks 480"' > id.BA
cat id.S id.E id.B id.BA > ids.txt
log "launched $(tr '\n' ' ' < ids.txt)"
( while [ ! -e stop ]; do t0=$(now); timeout 30 cloudfield sessions >/dev/null 2>>control.err; rc=$?; echo "$t0 rc=$rc took=$(echo "$(now) - $t0" | bc)" >> control.log; sleep 2; done ) &
sleep 8
clients 1
sleep 32
status before
echo 1 | sudo tee $cg/cgroup.freeze >/dev/null
log "froze slice"
sleep 5
log "restart 1 (guests frozen)"
sudo systemctl restart aether-server
log "restart 1 returned"
frozen_for() { echo "$(now) - $(sed -n "s/ froze slice//p" events.log | cut -d" " -f1)" | bc | cut -d. -f1; }
while [ "$(frozen_for)" -lt 270 ]; do sleep 20; status "frozen+$(frozen_for)" nossh; done
while [ "$(frozen_for)" -lt 300 ]; do sleep 1; done
status before-thaw nossh
echo 0 | sudo tee $cg/cgroup.freeze >/dev/null
log "thawed slice"
sleep 10; status thaw+10
sleep 20; status thaw+30
log "restart 2 (guests answer)"
sudo systemctl restart aether-server
log "restart 2 returned"
clients 2
t=0
while [ $t -lt 450 ]; do sleep 30; t=$((t + 30)); status "restart2+$t"; done
touch stop
for n in $names; do
  id=$(cat id.$n)
  { echo "== $n $id"; cloudfield sessions "$id" 2>&1; } >> final.log
  cloudfield timeline --run "$id" --jsonl > "timeline.$n.jsonl" 2>&1
  cloudfield logs "$id" > "agentlog.$n.txt" 2>&1
  timeout 20 cloudfield ssh "$id" 'cat /workspace/ticks.log' > "ticks.$n.txt" 2>&1
done
sudo journalctl -u aether-server --no-pager --since "$from" > journal.log
for n in $names; do cloudfield kill "$(cat id.$n)" >> kill.log 2>&1; done
sleep 3
for p in $(jobs -p); do kill "$p" 2>/dev/null; done
log "run done"
rm -f stop
echo R2-DONE
