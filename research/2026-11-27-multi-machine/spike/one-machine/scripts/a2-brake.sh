#!/bin/sh
# A2, the brake, single-machine half. Runs ON the track A machine as user cf
# (sudo, the linked client), with a2-sample.py and a2-hog.py copied to
# /tmp/spike-a2-sample.py and /tmp/spike-a2-hog.py:
#   bgcf.sh a2-brake a2-brake.sh [fill MiB per VM, default 7800]
# Take the machine's lock first. About 15 minutes. Results: ~/spike/a2/.
#
# Part 1, fill: three Standard sessions (V1 to V3, the fake agent ticking);
# a `cloudfield ssh` command running on V1 the whole time holds it awake;
# then every VM fills its memory at once (`head -c <MiB>M /dev/zero | tail`
# inside the guest). Recorded: MemAvailable, memory pressure, each VM's
# freeze flag, effective frozen state and memory every 100 ms
# (a2-sample.py); a timed control call (`cloudfield sessions`) and a timed
# read of sshd's banner on port 22 every second; the server's brake and
# guard lines; the kernel's OOM lines. After 240 s the fills are stopped and
# the run watched 120 s more.
# Part 2, the brake's thaw against a whole-slice freeze: two new Standard
# sessions; a host process outside the VMs (a2-hog.py) takes memory until
# MemAvailable is 1 GiB under the brake's floor, so the brake freezes every
# VM; then aether.slice is frozen as the plan freezes a host; then the hog
# exits, so the brake starts thawing; 60 s later the slice is thawed.
set -u
fill=${1:-7800}
out=$HOME/spike/a2
mkdir -p "$out"
cd "$out"
cg=/sys/fs/cgroup/aether.slice
stamp='BEGIN{$|=1} printf "%.3f %s", time, $_'
now() { date +%s.%N; }
log() { echo "$(now) $*" >> events.log; }
launch() { cloudfield session "ticks 1800" --agent fake --mode standard 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p'; }
from=$(date '+%Y-%m-%d %H:%M:%S')
total=$(sed -n 's/^MemTotal: *\([0-9]*\).*/\1/p' /proc/meminfo)
floor=$(( total / 1024 / 10 ))
[ "$floor" -lt 2048 ] && floor=2048
log "MemTotal $((total / 1024)) MiB, brake floor (the larger of 2 GiB and a tenth) $floor MiB"

( while [ ! -e stop ]; do t0=$(now); timeout 30 cloudfield sessions >/dev/null 2>>control.err; rc=$?; echo "$t0 rc=$rc took=$(echo "$(now) - $t0" | bc)" >> control.log; sleep 1; done ) &
( while [ ! -e stop ]; do t0=$(now); b=$(timeout 10 bash -c 'exec 3<>/dev/tcp/127.0.0.1/22; head -c 7 <&3' 2>/dev/null); echo "$t0 banner=[$b] took=$(echo "$(now) - $t0" | bc)" >> sshd.log; sleep 1; done ) &
sudo sh -c "python3 -I /tmp/spike-a2-sample.py $out/mem.log $out/stop" &

for n in V1 V2 V3; do launch > id.$n; log "launched $n $(cat id.$n)"; done
for n in V1 V2 V3; do
  w=0; until cloudfield logs "$(cat id.$n)" 2>/dev/null | grep -q 'tick 3 '; do sleep 2; w=$((w + 2)); [ $w -gt 120 ] && break; done
done
log "part 1: all three ticking"
( cloudfield ssh "$(cat id.V1)" 'while :; do echo "awake $(date +%s.%N)"; sleep 1; done' 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > awake.V1.log ) &
sleep 10
log "part 1: fill ${fill} MiB in each VM"
for n in V1 V2 V3; do
  ( cloudfield ssh "$(cat id.$n)" "echo fill-start \$(date +%s.%N); head -c ${fill}M /dev/zero | tail; echo fill-exit \$? \$(date +%s.%N)" 2>&1 | perl -MTime::HiRes=time -ne "$stamp" > fill.$n.log; echo "$(now) fill client $n ended" >> events.log ) &
done
sleep 240
log "part 1: stop the fills"
for n in V1 V2 V3; do timeout 60 cloudfield ssh "$(cat id.$n)" 'pkill -x tail; echo stopped' >> stopfill.log 2>&1 & done
sleep 120
log "part 1: done"
{ echo "== part 1 end"; cloudfield sessions 2>&1 | grep -F -e "$(cat id.V1)" -e "$(cat id.V2)" -e "$(cat id.V3)"; } >> sessions.log
for n in V1 V2 V3; do cloudfield kill "$(cat id.$n)" >> kill.log 2>&1; done
sleep 20

for n in W1 W2; do launch > id.$n; log "launched $n $(cat id.$n)"; done
for n in W1 W2; do
  w=0; until cloudfield logs "$(cat id.$n)" 2>/dev/null | grep -q 'tick 3 '; do sleep 2; w=$((w + 2)); [ $w -gt 120 ] && break; done
done
log "part 2: hog to $((floor - 1024)) MiB available"
sudo systemd-run --quiet --unit=a2-hog --property=StandardOutput=file:$out/hog.log sh -c "python3 -I /tmp/spike-a2-hog.py $((floor - 1024)) $out/hog.stop"
w=0
until [ "$(cat $cg/aether-vm-$(cat id.W1).service/cgroup.freeze)" = 1 ] && [ "$(cat $cg/aether-vm-$(cat id.W2).service/cgroup.freeze)" = 1 ]; do
  sleep 0.5; w=$((w + 1)); [ $w -gt 240 ] && break
done
log "part 2: brake froze both units (or 120 s passed): W1=$(cat $cg/aether-vm-$(cat id.W1).service/cgroup.freeze) W2=$(cat $cg/aether-vm-$(cat id.W2).service/cgroup.freeze)"
sleep 3
echo 1 | sudo tee $cg/cgroup.freeze >/dev/null
log "part 2: froze the slice"
sleep 5
touch hog.stop
log "part 2: hog released"
sleep 60
log "part 2: before slice thaw W1=$(cat $cg/aether-vm-$(cat id.W1).service/cgroup.freeze)/$(sed -n 's/^frozen //p' $cg/aether-vm-$(cat id.W1).service/cgroup.events) W2=$(cat $cg/aether-vm-$(cat id.W2).service/cgroup.freeze)/$(sed -n 's/^frozen //p' $cg/aether-vm-$(cat id.W2).service/cgroup.events)"
echo 0 | sudo tee $cg/cgroup.freeze >/dev/null
log "part 2: thawed the slice"
sleep 30
log "part 2: end W1=$(cat $cg/aether-vm-$(cat id.W1).service/cgroup.freeze)/$(sed -n 's/^frozen //p' $cg/aether-vm-$(cat id.W1).service/cgroup.events) W2=$(cat $cg/aether-vm-$(cat id.W2).service/cgroup.freeze)/$(sed -n 's/^frozen //p' $cg/aether-vm-$(cat id.W2).service/cgroup.events)"
{ echo "== part 2 end"; cloudfield sessions 2>&1 | grep -F -e "$(cat id.W1)" -e "$(cat id.W2)"; } >> sessions.log
for n in W1 W2; do cloudfield kill "$(cat id.$n)" >> kill.log 2>&1; done
touch stop
sleep 2
sudo journalctl -u aether-server --no-pager --since "$from" > journal.log
sudo journalctl -k --no-pager --since "$from" > kernel.log
for n in V1 V2 V3 W1 W2; do cloudfield timeline --run "$(cat id.$n)" --jsonl > timeline.$n.jsonl 2>&1; done
for p in $(jobs -p); do kill "$p" 2>/dev/null; done
sudo systemctl stop a2-hog 2>/dev/null
rm -f stop hog.stop
log "run done"
echo A2-DONE
