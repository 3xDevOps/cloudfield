#!/bin/sh
# Runs ON <primary>. B6 speed's agent turns with a remote home again, with
# the helper's exec trampoline running without asynchronous preemption
# (/run/spike-asyncpreemptoff in the guest; see b6-spawn.sh): five turns
# of the ACP mock, the first one cold.
# Usage: b6-turn-fixed.sh [delays]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
for delay in $(echo "${1:-5,20}" | tr , ' '); do
  pctl delay "$delay" >/dev/null
  sleep 3
  echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
  vm=b6t-$delay-$(date +%s)
  ctl home-start "$vm" >/dev/null
  ctl launch -remote-home "$vm"
  ctl exec "$vm" "touch /run/spike-asyncpreemptoff"
  ctl b6-turn "$vm" 5
  ctl destroy "$vm" >/dev/null
  ctl home-stop "$vm" >/dev/null
done
pctl delay 0 >/dev/null
