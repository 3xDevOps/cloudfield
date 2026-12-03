#!/bin/sh
# Runs in the lead's sandbox, with the environment remote.sh needs, with
# spike-serve on <primary> and nothing else using the link. B8: the group
# freeze. Writes raw/b8-*.txt beside this directory.
#  1. The agent restarted with norestart; two VMs, each with a ticker that
#     writes the guest's clock to /dev/shm/tick every 100 ms and a loop that
#     opens a TCP connection to $PROBE_IP:443 every second into /dev/shm/net.log.
#  2. SIGKILL the agent; the host watches cgroup.events of the group until
#     frozen 1 (the timer's freeze), times from the last heartbeat answer.
#  3. The brake's per-VM thaw on one VM: the VM stays frozen, its helper
#     does not answer.
#  4. The agent comes back: it starts with the group frozen; the primary's
#     reattach thaws it; both guests answer; the ticker shows the gap.
#  5. The link cut for 45 s with the agent alive: the agent's own freeze and
#     the timer, then the heal and the reattach.
#  6. The fallback: the timer's freeze made unconfirmable (stand-in), the
#     agent killed: the timer fences the VMs' network; net.log shows it.
# Usage: b8.sh
set -eu
here=$(dirname "$0")
raw=$here/../raw
r() { sh "$here/remote.sh" "$@"; }
ctl() { r primary ctl.sh "$@"; }
log() { echo "== $(date -u +%H:%M:%S) $*"; }
{
log "1. agent without restart, two VMs"
r host start-host.sh "$SPIKE_PRIMARY_PRIVATE" norestart
sleep 6
for vm in b8-a b8-b; do
  ctl launch "$vm"
  ctl exec "$vm" 'cat > /tmp/probe.sh <<"EOF"
while :; do date +%s.%N > /dev/shm/tick; sleep 0.1; done &
while :; do
  if timeout 2 bash -c "echo > /dev/tcp/'"${PROBE_IP:?set PROBE_IP to an external address that accepts TCP 443}"'/443" 2>/dev/null; then r=ok; else r=fail; fi
  echo "$(date +%s) $r" >> /dev/shm/net.log
  sleep 1
done
EOF
nohup sh /tmp/probe.sh >/dev/null 2>&1 &
sleep 2; tail -n 1 /dev/shm/net.log'
done
r host b8-host.sh state b8-a
sleep 5
log "2. kill the agent; wait for the timer's freeze"
r host b8-host.sh kill
r host b8-host.sh state b8-a
log "3. the brake's per-VM thaw on b8-a"
r host b8-host.sh thaw-vm b8-a
r host b8-host.sh state b8-b
log "   the primary meanwhile"
ctl ping b8-a || true
sleep 10
log "4. the agent comes back (starts with the group frozen)"
r host start-host.sh "$SPIKE_PRIMARY_PRIVATE" norestart
sleep 8
r host b8-host.sh state b8-a
for vm in b8-a b8-b; do
  ctl ping "$vm"
  ctl exec "$vm" 'echo "guest now $(date +%s.%N), last tick before this $(cat /dev/shm/tick)"; tail -n 3 /dev/shm/net.log'
done
log "5. cut the link for 45 s, agent alive"
r primary fault.sh cut
sleep 45
r host b8-host.sh state b8-a
r primary fault.sh heal
sleep 8
r host b8-host.sh state b8-a
ctl ping b8-a
log "5b. stall the link for 40 s (connections open, nothing passes), agent alive"
r primary fault.sh stall
sleep 40
r host b8-host.sh state b8-a
r primary fault.sh heal
sleep 8
r host b8-host.sh state b8-a
ctl ping b8-a
log "6. fallback: an unconfirmable freeze (stand-in), agent killed"
r host b8-host.sh noconfirm on
sleep 4
r host b8-host.sh kill || true
sleep 20
r host b8-host.sh state b8-a
r host b8-host.sh noconfirm off
r host start-host.sh "$SPIKE_PRIMARY_PRIVATE" norestart
sleep 8
r host b8-host.sh state b8-a
ctl exec b8-a 'tail -n 40 /dev/shm/net.log'
log "freeze log"
r host b8-host.sh log
ctl destroy b8-a
ctl destroy b8-b
log "done; the agent is left running WITHOUT restart"
} 2>&1
