#!/bin/sh
# Runs ON <primary>. How long a shell in a VM with a remote home takes to
# run the agent binary from the home (it exits at once on an empty stdin),
# twice in a row, at each delay; the helper's own start limit is 10 s.
# Usage: b6-exec.sh [delays]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
for delay in $(echo "${1:-0,5,20}" | tr , ' '); do
  pctl delay "$delay" >/dev/null
  sleep 3
  echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
  vm=b6e-$delay-$(date +%s)
  ctl home-start "$vm" >/dev/null
  ctl launch -remote-home "$vm"
  ctl exec "$vm" 'for i in 1 2; do s=$(date +%s%N); /root/.local/bin/acp-mock </dev/null >/dev/null 2>&1; c=$?; e=$(date +%s%N); echo run$i exit=$c ms=$(( (e-s)/1000000 )); done; s=$(date +%s%N); cat /root/.local/bin/acp-mock >/dev/null; e=$(date +%s%N); echo cat_ms=$(( (e-s)/1000000 ))'
  ctl destroy "$vm" >/dev/null
  ctl home-stop "$vm" >/dev/null
done
pctl delay 0 >/dev/null
