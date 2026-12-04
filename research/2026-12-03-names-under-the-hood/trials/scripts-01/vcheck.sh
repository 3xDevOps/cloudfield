#!/bin/sh
# the V cases' check: wake, then the agent process and the guest's boot id
set -u
. /root/trial/env.sh
su - trial -c "cloudfield resume $VSID < /dev/null" 2>&1
echo "resume exit $?"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive; [ \"\$(cat /proc/sys/kernel/random/boot_id)\" = \"\$(cat /tmp/boot_id.at-start)\" ] && echo same-boot || echo new-boot; cat /proc/uptime' < /dev/null" 2>&1
echo "ssh exit $?"
su - trial -c "cloudfield sessions $VSID" | grep -E 'status|reason|asleep|state'
journalctl -u aether-server --since "-3min" --no-pager | grep -i -E 'restore|from its disk|cold|vm ' | tail -n 10 | cut -c1-400
