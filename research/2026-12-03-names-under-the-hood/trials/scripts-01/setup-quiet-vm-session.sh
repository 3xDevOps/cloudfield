#!/bin/sh
# runs as trial: the agent reports itself idle (as the pi status plugin does) and stays alive, so its VM is idle
set -eu
cd ~/quiet
printf '%s\n' 'echo $$ > /tmp/agent.pid' 'cat /proc/sys/kernel/random/boot_id > /tmp/boot_id.at-start' 'ln -sf /usr/local/bin/aether-internal /tmp/aether-server' '/tmp/aether-server report pi --json "{\"state\":\"waiting\",\"reason\":\"agent idle\"}" > /tmp/report.log 2>&1' 'exec sleep 1000000' > agent.sh
git add -A
git -c user.name=trial -c user.email=trial@example.invalid commit -q -m idle-report
git push -q aether main
cloudfield session "${1:-quiet6}" --workspace quiet --agent fake < /dev/null
