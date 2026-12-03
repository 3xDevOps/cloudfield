#!/bin/sh
# Runs ON <primary>. Which part of the helper's spawn of the agent from a
# remote home outlasts the helper's 10 s start limit at 20 ms each way:
# the program from the home, the working directory in the home, or both.
# Usage: b6-spawn.sh [delay]
set -u
ctl() { sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"; }
pctl() { /var/lib/aether/spike-bin/spike-primary proxyctl "$@"; }
delay=${1:-20}
pctl delay "$delay" >/dev/null
sleep 3
echo "=== delay $delay ms each way; link round trip: $(ctl link-rtt)"
vm=b6p-$delay-$(date +%s)
ctl home-start "$vm" >/dev/null
ctl launch -remote-home "$vm"
ctl b6-spawn "$vm" / /bin/true
ctl b6-spawn "$vm" /root /bin/true
ctl b6-spawn "$vm" / /bin/sh -c /root/.local/bin/acp-mock
ctl b6-spawn "$vm" / /root/.local/bin/acp-mock
ctl b6-spawn "$vm" / /root/.local/bin/acp-mock
ctl b6-spawn "$vm" /root /root/.local/bin/acp-mock
echo "--- the helper binary that execs without asynchronous preemption"
ctl exec "$vm" "touch /run/spike-asyncpreemptoff"
ctl b6-spawn "$vm" / /root/.local/bin/acp-mock
ctl b6-spawn "$vm" /root /root/.local/bin/acp-mock
ctl b6-spawn "$vm" /root /root/.local/bin/acp-mock
ctl destroy "$vm" >/dev/null
ctl home-stop "$vm" >/dev/null
pctl delay 0 >/dev/null
