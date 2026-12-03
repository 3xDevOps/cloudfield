#!/bin/sh
# Runs in the lead's sandbox, with the environment remote.sh needs, with
# spike-serve on <primary> and spike-host (with its brake) on <host>. B4:
# the brake's two-machine half. One small VM the primary holds awake (the
# host is told it is needed, and the primary types into a terminal on it
# every 100 ms through the tunnel), and three VMs of 11 GiB each that fill
# their memory (tail /dev/zero) on a 32 GiB host:
#   round 1: the link up;
#   round 2: the link cut 25 s from just after the fills start (under the
#            30 s grace, so no group freeze): the brake acts alone.
# Writes raw/b4-run<n>-*.txt.
# Each filling VM runs two tail /dev/zero at once.
# Usage: b4.sh <run number> [rounds, default "1 2"]
set -u
here=$(dirname "$0")
raw=$here/../raw
n=$1
r() { sh "$here/remote.sh" "$@"; }
ctl() { r primary ctl.sh "$@"; }
log() { echo "== $(date -u +%H:%M:%S) $*"; }
fill='nohup sh -c "sleep 2; tail /dev/zero & tail /dev/zero" >/dev/null 2>&1 & echo started'
{
log "held VM"
ctl launch b4-h
ctl call b4-h need
for round in ${2:-1 2}; do
  log "round $round: three 11 GiB VMs"
  for i in 1 2 3; do ctl launch -mem 11264 "b4-f$round$i"; done
  since=$(date -u +%Y-%m-%dT%H:%M:%S)
  r host b4-host.sh memlog-start "b4-run$n-round$round"
  sh "$here/remote.sh" primary ctl.sh hold b4-h 90 > "$raw/b4-run$n-round$round-hold.txt" 2>&1 &
  hold=$!
  sleep 3
  log "fill"
  for i in 1 2 3; do ctl exec "b4-f$round$i" "$fill"; done
  if [ $round = 2 ]; then r primary fault.sh cut; sleep 25; r primary fault.sh heal; log "healed"; fi
  sleep 60
  log "report"
  r host b4-host.sh report "$since" "b4-run$n-round$round"
  wait $hold
  log "hold result"
  cat "$raw/b4-run$n-round$round-hold.txt"
  r host b4-host.sh memlog-stop
  for i in 1 2 3; do ctl destroy "b4-f$round$i"; done
  sleep 10
done
ctl call b4-h unneed
ctl destroy b4-h
log done
} 2>&1
