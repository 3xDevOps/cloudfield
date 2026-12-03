#!/bin/sh
# A1 follow-ups to Variant R. Runs ON the track A machine as user cf
# (bgcf.sh a1-followup a1-followup.sh [f1|r30|r60|r300|all]), about 25 minutes
# for all. It freezes aether.slice and restarts the server: run it only when
# nobody else uses the machine. NOT RUN YET (see README.md). Results:
# ~/spike/a1/<label>/.
#   F1-ba-alone      a Background-over-ACP session with no client attached:
#                    does it end by itself? (the reference for "Working")
#   R-slice-30, -60  slice frozen, server restarted 5 s later, thaw 30 s or
#                    60 s after the freeze: inside the 65 s recovery waits
#                    for an Enhanced agent's keeper
#   R-slice-300-long as R-slice-300, then watched for 6 minutes after the
#                    thaw; 40 s after the thaw a person messages the
#                    Enhanced session
set -u
cg=/sys/fs/cgroup/aether.slice
now() { date +%s.%N; }
launch() { cloudfield session "$3" --agent "$1" --mode "$2" 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p'; }
status() { # tag
  echo "== $1 $(now)" >> sessions.log
  for n in $names; do
    id=$(cat id.$n)
    { echo "-- $n"; cloudfield sessions "$id" 2>&1 | grep -v '^workspace\|^branch'; } >> sessions.log
    echo "$(now) $1 $n ticks_in_checkout=$(timeout 20 cloudfield ssh "$id" 'grep -c ^tick /workspace/ticks.log' 2>&1 | tail -1) ticks_in_server_log=$(cloudfield logs "$id" 2>/dev/null | grep -o 'tick [0-9]* ' | sort -u | wc -l) effective_frozen=$(sed -n 's/^frozen //p' $cg/aether-vm-$id.service/cgroup.events 2>/dev/null)" >> state.log
  done
}
finish() {
  for n in $names; do
    id=$(cat id.$n)
    cloudfield logs "$id" > "agentlog.$n.txt" 2>&1
    cloudfield timeline --run "$id" --jsonl > "timeline.$n.jsonl" 2>&1
    cloudfield kill "$id" >> kill.log 2>&1
  done
  sudo journalctl -u aether-server --no-pager --since "$from" > journal.log
}

f1() {
  mkdir -p ~/spike/a1/F1-ba-alone; cd ~/spike/a1/F1-ba-alone
  from=$(date '+%Y-%m-%d %H:%M:%S'); names=BA
  launch codex background 'run sh /workspace/agent.sh "ticks 40"' > id.BA
  for t in 20 50 70 100 160; do sleep $(( t > 50 ? 30 : 25 )); status "launch+$t"; done
  finish
}

r() { # label freeze_seconds watch_seconds message
  mkdir -p ~/spike/a1/$1; cd ~/spike/a1/$1
  from=$(date '+%Y-%m-%d %H:%M:%S'); names="S E B BA"
  launch fake standard "ticks 150" > id.S
  launch claude enhanced 'run sh /workspace/agent.sh "ticks 150"' > id.E
  launch fake background "ticks 150" > id.B
  launch codex background 'run sh /workspace/agent.sh "ticks 150"' > id.BA
  sleep 30
  status before
  echo 1 | sudo tee $cg/cgroup.freeze >/dev/null
  echo "$(now) froze slice" >> events.log
  sleep 5
  echo "$(now) restarting the server" >> events.log
  ( sudo systemctl restart aether-server; echo "$(now) restart returned" >> events.log ) &
  sleep $(( $2 - 5 ))
  echo 0 | sudo tee $cg/cgroup.freeze >/dev/null
  echo "$(now) thawed slice" >> events.log
  wait
  sleep 20; status thaw+20
  if [ -n "${4:-}" ]; then
    sleep 20
    echo "$(now) message to E: $(cloudfield message "$(cat id.E)" 'run echo hello-after-thaw' 2>&1)" >> events.log
  fi
  t=20
  while [ $t -lt "$3" ]; do sleep 60; t=$((t + 60)); status "thaw+$t"; done
  finish
}

case "${1:-all}" in
f1) f1 ;;
r30) r R-slice-30 30 200 ;;
r60) r R-slice-60 60 200 ;;
r300) r R-slice-300-long 300 380 message ;;
all) f1; r R-slice-30 30 200; r R-slice-60 60 200; r R-slice-300-long 300 380 message ;;
esac
echo FOLLOWUP-DONE
