#!/bin/sh
# A1, freeze and thaw. Runs ON the track A machine as user cf (who has sudo
# and the linked client), after 02 to 05:
#   sh a1-run.sh <label> <unit|slice|none> <freeze seconds> [restart]
# Launches four mock-agent sessions that work for about 230 s (a turn that
# prints a line a second and appends it to ticks.log in the checkout):
#   S   fake, Standard            E   claude (ACP mock), Enhanced
#   B   fake, Background          BA  codex (ACP mock), Background over ACP
# attaches clients (a `cloudfield ssh` loop that prints the guest's clocks
# every second, a read-only terminal attach on S, `logs --follow` on E and
# BA), then freezes each VM's unit cgroup (unit) or aether.slice (slice) for
# the given seconds, or nothing (none). With `restart` the server is
# restarted 10 s into the freeze (Variant R), or alone (Variant C, none).
# Everything is written to ~/spike/a1/<label>/.
set -u
label=$1; kind=$2; secs=$3; restart=${4:-}
out=$HOME/spike/a1/$label
mkdir -p "$out"
cd "$out"
cg=/sys/fs/cgroup/aether.slice
stamp='BEGIN{$|=1} printf "%.3f %s", time, $_'
now() { date +%s.%N; }
log() { echo "$(now) $*" | tee -a events.log; }

launch() { # name agent mode task
  id=$(cloudfield session "$4" --agent "$2" --mode "$3" 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p')
  echo "$id" > "id.$1"
  log "launched $1 $id agent=$2 mode=$3"
}
launch S fake standard "ticks 230"
launch E claude enhanced 'run sh /workspace/agent.sh "ticks 230"'
launch B fake background "ticks 230"
launch BA codex background 'run sh /workspace/agent.sh "ticks 230"'
names="S E B BA"
probe='while :; do echo "$(date +%s.%N) $(cut -d" " -f1 /proc/uptime)"; sleep 1; done'

clients() { # suffix
  for n in $names; do
    id=$(cat id.$n)
    ( cloudfield ssh "$id" "$probe" 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "ssh.$n.$1.log"; echo "$(now) ssh client $n $1 ended" >> events.log ) &
  done
  id=$(cat id.S)
  ( script -qfc "cloudfield attach --read-only $id" /dev/null 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "attach.S.$1.log"; echo "$(now) attach client S $1 ended" >> events.log ) &
  for n in E BA; do
    id=$(cat id.$n)
    ( cloudfield logs --follow "$id" 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > "logs.$n.$1.log"; echo "$(now) logs client $n $1 ended" >> events.log ) &
  done
}

state() { # tag
  log "state $1"
  { echo "== $1 $(now)"; cloudfield sessions 2>&1; } >> sessions.log
  for n in $names; do
    id=$(cat id.$n)
    u=$cg/aether-vm-$id.service
    snap=$(sudo git --git-dir=/var/lib/aether/checkouts/$id.diffsnap rev-parse --short refs/aether/latest 2>/dev/null)
    hist=$(sudo git --git-dir=/var/lib/aether/checkouts/$id.diffsnap for-each-ref refs/aether/history 2>/dev/null | wc -l)
    last=$(sudo git --git-dir=/var/lib/aether/checkouts/$id.diffsnap show refs/aether/latest:ticks.log 2>/dev/null | tail -1)
    echo "$(now) $1 $n $id freeze=$(cat $u/cgroup.freeze 2>&1) $(grep frozen $u/cgroup.events 2>&1 | tr '\n' ' ') snapshot=$snap history=$hist last_line_in_snapshot=[$last]" >> state.log
  done
}

guestclock() { # tag
  for n in $names; do
    id=$(cat id.$n)
    t0=$(now)
    g=$(timeout 20 cloudfield ssh "$id" 'echo "$(date +%s.%N) $(cut -d" " -f1 /proc/uptime)"' 2>&1 | tail -1)
    t1=$(now)
    echo "$1 $n host_before=$t0 guest_realtime_uptime=[$g] host_after=$t1" >> guestclock.log
  done
}

# One control call every 2 s for the whole run, timed.
( while [ ! -e stop ]; do t0=$(now); timeout 30 cloudfield sessions >/dev/null 2>control.err; rc=$?; echo "$t0 rc=$rc took=$(echo "$(now) - $t0" | bc)" >> control.log; sleep 2; done ) &
# The freeze flags of every unit and the slice, every second.
( while [ ! -e stop ]; do
    line="$(now) slice=$(cat $cg/cgroup.freeze)"
    for n in $names; do u=$cg/aether-vm-$(cat id.$n).service; line="$line $n=$(cat $u/cgroup.freeze 2>/dev/null || echo gone)/$(sed -n 's/^frozen //p' $u/cgroup.events 2>/dev/null)"; done
    echo "$line" >> freeze.log; sleep 1
  done ) &

sleep 8
clients 1
sleep 67
state before
guestclock before
journal_from=$(date '+%Y-%m-%d %H:%M:%S')

if [ "$kind" = unit ]; then
  for n in $names; do echo 1 | sudo tee $cg/aether-vm-$(cat id.$n).service/cgroup.freeze >/dev/null; done
elif [ "$kind" = slice ]; then
  echo 1 | sudo tee $cg/cgroup.freeze >/dev/null
fi
log "froze kind=$kind"
frozen_at=$(date +%s)
if [ "$restart" = restart ]; then
  sleep 10
  log "restarting the server"
  sudo systemctl restart aether-server
  log "restart returned"
fi
elapsed=0
while [ $(( $(date +%s) - frozen_at )) -lt "$secs" ]; do
  sleep 5
  elapsed=$(( $(date +%s) - frozen_at ))
  case $elapsed in 2[5-9]|5[5-9]|1[12][0-9]|2[34][0-9]|29[0-9]) state "frozen+$elapsed" ;; esac
done
state "before-thaw"
if [ "$kind" = unit ]; then
  for n in $names; do echo 0 | sudo tee $cg/aether-vm-$(cat id.$n).service/cgroup.freeze >/dev/null; done
elif [ "$kind" = slice ]; then
  echo 0 | sudo tee $cg/cgroup.freeze >/dev/null
fi
log "thawed kind=$kind"
guestclock thaw+0
[ "$restart" = restart ] && clients 2
state "thaw+few"
sleep 10; guestclock thaw+15
sleep 15; state "thaw+30"; guestclock thaw+30
sleep 30; state "thaw+60"; guestclock thaw+60
sleep 40; state "thaw+100"
sleep 70; state "thaw+170"; guestclock thaw+170
touch stop
for n in $names; do
  id=$(cat id.$n)
  { echo "== $n $id"; cloudfield sessions "$id" 2>&1; } >> final.log
  cloudfield timeline --run "$id" --jsonl > "timeline.$n.jsonl" 2>&1
  cloudfield logs "$id" > "agentlog.$n.txt" 2>&1
  timeout 20 cloudfield ssh "$id" 'wc -l /workspace/ticks.log; cat /workspace/ticks.log' > "ticks.$n.txt" 2>&1
done
sudo journalctl -u aether-server --no-pager --since "$journal_from" > journal.log
sudo journalctl -k --no-pager --since "$journal_from" > kernel.log
for n in $names; do cloudfield kill "$(cat id.$n)" >> kill.log 2>&1; done
sleep 3
for p in $(jobs -p); do kill "$p" 2>/dev/null; done
log "run done"
rm -f stop
