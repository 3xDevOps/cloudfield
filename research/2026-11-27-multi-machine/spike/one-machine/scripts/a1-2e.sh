#!/bin/sh
# A1 follow-up e. Runs ON the track A machine as user cf:
# bgcf.sh a1-2e a1-2e.sh. Take the machine's lock first. About 2 minutes.
# Reproduces "a Background session over ACP stays Working after its turn
# ended" with no freeze and no client: one session of the ACP mock as
# codex, a 20-tick turn. While it runs, one `cloudfield ssh` (an exec as
# the server's Exec makes one: the session's user) records who it runs as,
# who PID 1 of the VM is, its no_new_privs, and whether it may signal PID 1
# (`kill -0 1`, which sends nothing). 60 s after the turn ends: the status
# and the server's log lines for the run. Results: ~/spike/a1/2e/.
set -u
out=$HOME/spike/a1/2e
mkdir -p "$out"
cd "$out"
from=$(date '+%Y-%m-%d %H:%M:%S')
id=$(cloudfield session 'run sh /workspace/agent.sh "ticks 20"' --agent codex --mode background 2>>launch.err | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p')
echo "$id" > id.BA
sleep 8
timeout 30 cloudfield ssh "$id" 'echo "exec: $(id)"; grep -E "^(Name|Uid|NoNewPrivs)" /proc/self/status | sed "s/^/exec /"; grep -E "^(Name|Uid)" /proc/1/status | sed "s/^/pid1 /"; kill -0 1; echo "kill -0 1 exit=$?"' > probe.txt 2>&1
w=0
until cloudfield logs "$id" 2>/dev/null | grep -q 'agent done after 20 ticks'; do sleep 2; w=$((w + 2)); [ $w -gt 120 ] && break; done
date -Is > turn-ended.txt
sleep 60
cloudfield sessions "$id" > status.txt 2>&1
sudo journalctl -u aether-server --no-pager --since "$from" | grep "$id" > journal.log
cloudfield logs "$id" > agentlog.txt 2>&1
cloudfield timeline --run "$id" --jsonl > timeline.jsonl 2>&1
cloudfield kill "$id" > kill.log 2>&1
cat probe.txt status.txt
grep -h "end the background" journal.log
echo 2E-DONE
