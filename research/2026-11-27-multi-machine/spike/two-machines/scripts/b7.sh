#!/bin/sh
# Runs in the lead's sandbox, with the environment remote.sh needs, with
# spike-serve on <primary> (automatic reattach on) and spike-host on
# <host>. B7: a host that "suspends" for 70 s (stand-in: b7-host.sh
# suspend ... hook) while the primary ends one of its two VMs' generation
# (the session was forked elsewhere), then returns. Each VM appends its
# clock every 100 ms: b7-y to /dev/shm/ticks, b7-x to /var/tmp/ticks on its
# own disk with a sync, so that after the test b7-x is booted again and
# shows whether it ran after the hook. Expected: both VMs frozen from the
# hook until the reattach; the ended VM stopped, never run; the other
# thawed. Usage: b7.sh
set -eu
here=$(dirname "$0")
r() { sh "$here/remote.sh" "$@"; }
ctl() { r primary ctl.sh "$@"; }
log() { echo "== $(date -u +%H:%M:%S) $*"; }
log "power"
r host b7-host.sh power
log "1. two VMs with a ticker"
ctl launch b7-x
ctl exec b7-x 'nohup sh -c "while :; do date +%s.%N >> /var/tmp/ticks; sync /var/tmp/ticks; sleep 0.1; done" >/dev/null 2>&1 & sleep 1; tail -n 1 /var/tmp/ticks'
ctl launch b7-y
ctl exec b7-y 'nohup sh -c "while :; do date +%s.%N >> /dev/shm/ticks; sleep 0.1; done" >/dev/null 2>&1 & sleep 1; tail -n 1 /dev/shm/ticks'
r host b7-host.sh sampler 300
sleep 2
r host b7-host.sh state b7-x b7-y
before=$(r primary b7-primary.sh 1)
log "2. suspend 70 s with the hook; the primary ends b7-x's generation 15 s in"
(sleep 15; ctl end b7-x; log "primary: ended b7-x") &
r host b7-host.sh suspend 70 hook
wait
log "3. returned; watching for the reattach (up to 200 s)"
for _ in $(seq 1 40); do
  last=$(r primary b7-primary.sh 1)
  [ "$last" != "$before" ] && echo "$last" | grep -q thaw-group && break
  sleep 5
done
r host b7-host.sh state b7-x b7-y
r primary b7-primary.sh 4
ctl ping b7-y
ctl exec b7-y 'awk "NR>1 && \$1-p>1 {printf \"gap %.1f s from %s\\n\", \$1-p, p} {p=\$1}" /dev/shm/ticks; echo now $(date +%s.%N)'
r host b7-host.sh log
log "4. b7-x booted again: its ticks"
ctl call b7-x boot
ctl exec b7-x 'awk "NR>1 && \$1-p>1 {printf \"gap %.1f s from %s to %s\\n\", \$1-p, p, \$1} {p=\$1}" /var/tmp/ticks; echo last tick before this boot: $(tail -n 3 /var/tmp/ticks | head -n 1); echo now $(date +%s.%N)'
log "5. clean up"
ctl destroy b7-x || true
ctl destroy b7-y
