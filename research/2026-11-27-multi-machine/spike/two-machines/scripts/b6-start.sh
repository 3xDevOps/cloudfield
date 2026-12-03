#!/bin/sh
# Runs ON <primary>, after B2 finished, nothing else loading the link. Why
# the agent did not start at 20 ms each way in b6-speed run 1: for each
# delay, a VM with a remote home first runs the agent cold (one turn), then
# in a second VM reads the agent binary cold (size and time) and runs the
# turns again with the binary in the guest's page cache.
# Usage: b6-start.sh [delays]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
for delay in $(echo "${1:-5,20}" | tr , ' '); do
  pctl delay "$delay" >/dev/null
  sleep 3
  echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
  vm=b6c-cold-$delay-$(date +%s)
  ctl home-start "$vm" >/dev/null
  ctl launch -remote-home "$vm"
  echo "--- cold agent start, one turn"
  ctl b6-turn "$vm" 1
  ctl destroy "$vm" >/dev/null
  ctl home-stop "$vm" >/dev/null
  vm=b6c-read-$delay-$(date +%s)
  ctl home-start "$vm" >/dev/null
  ctl launch -remote-home "$vm"
  echo "--- cold read of the agent binary from the home"
  ctl exec "$vm" 'ls -l /root/.local/bin/acp-mock; s=$(date +%s%N); cat /root/.local/bin/acp-mock >/dev/null; e=$(date +%s%N); echo read_ms=$(( (e-s)/1000000 ))'
  echo "--- turns with the binary cached"
  ctl b6-turn "$vm" 5
  ctl destroy "$vm" >/dev/null
  ctl home-stop "$vm" >/dev/null
done
pctl delay 0 >/dev/null
