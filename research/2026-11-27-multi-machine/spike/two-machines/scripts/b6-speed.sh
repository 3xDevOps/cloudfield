#!/bin/sh
# Runs ON <primary>, with spike-serve there and spike-host on <host>, and
# nothing else loading the link. B6's speed gate: at each added delay (ms
# each way, the proxy), a VM whose home the host serves as today ("local")
# and a VM whose home the primary serves across the link ("remote") each run
# spike-fsbench on the home and five turns of the ACP mock agent, started
# from the home (/root/.local/bin/acp-mock), driven by the primary across
# the link. Prints one JSON object per measurement.
# Usage: b6-speed.sh [delays]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
for delay in $(echo "${1:-0,5,20}" | tr , ' '); do
  pctl delay "$delay" >/dev/null
  sleep 3
  echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
  for where in local remote; do
    vm=b6s-$where-$delay-$(date +%s)
    if [ $where = remote ]; then
      ctl home-start "$vm" >/dev/null
      ctl launch -remote-home "$vm"
    else
      ctl launch -local-home "$vm"
    fi
    echo "--- $where fsbench"
    ctl b6-bench "$vm"
    echo "--- $where agent turns"
    ctl b6-turn "$vm" 5
    ctl destroy "$vm" >/dev/null
    [ $where = remote ] && ctl home-stop "$vm" >/dev/null
  done
done
pctl delay 0 >/dev/null
