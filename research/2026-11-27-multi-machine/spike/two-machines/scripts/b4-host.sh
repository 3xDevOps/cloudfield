#!/bin/sh
# Runs ON <host>, as a user with sudo. B4's measurements on the host.
#   b4-host.sh memlog-start <name>   sample MemAvailable every 200 ms into
#                                    /var/lib/aether/spike-out/<name>.mem (unit spike-memlog)
#   b4-host.sh memlog-stop
#   b4-host.sh report <since ISO time> <name>
#       the brake's log, the heartbeats' lateness and round trips, kernel
#       OOM kills, the lowest MemAvailable, VM freeze states, and whether
#       the lead's linkmon unit still runs, all since the time given
set -eu
out=/var/lib/aether/spike-out
dir=/var/lib/aether/spike-host
case $1 in
  memlog-start)
    sudo mkdir -p $out
    sudo systemctl stop spike-memlog 2>/dev/null || true
    sudo systemd-run --quiet --collect --unit=spike-memlog /bin/sh -c \
      "while :; do echo \"\$(date -u +%Y-%m-%dT%H:%M:%S.%NZ) \$(awk '/MemAvailable/ {print \$2}' /proc/meminfo)\"; sleep 0.2; done > $out/$2.mem" ;;
  memlog-stop) sudo systemctl stop spike-memlog ;;
  report)
    since=$2
    echo "--- brake log since $since"
    sudo awk -v s="$since" -F'"at":"' '{split($2,a,"\""); if (a[1] >= s) print}' $dir/brake.jsonl 2>/dev/null || true
    echo "--- heartbeats since $since: count, worst late_ms, worst rtt_ms"
    sudo awk -v s="$since" -F'"' '$4 >= s' $dir/heartbeat.jsonl | python3 -I -c '
import json, sys
rows = [json.loads(l) for l in sys.stdin]
if rows:
    late = sorted(r["late_ms"] for r in rows); rtt = sorted(r["rtt_ms"] for r in rows)
    p99 = lambda v: v[min(len(v) - 1, int(0.99 * len(v)))]
    gaps = [b["seq"] - a["seq"] for a, b in zip(rows, rows[1:])]
    print(f"n={len(rows)} late p50={late[len(late)//2]:.1f} p99={p99(late):.1f} max={late[-1]:.1f} ms; rtt p50={rtt[len(rtt)//2]:.1f} max={rtt[-1]:.1f} ms; missing beats={sum(g - 1 for g in gaps if g > 1)}")'
    echo "--- kernel OOM kills since $since"
    sudo journalctl -k --since "$(echo "$since" | sed 's/T/ /; s/\..*//; s/Z//')" --no-pager -o short-precise | grep -i -E "out of memory|oom-kill|killed process" || echo none
    echo "--- systemd-oomd since $since"
    sudo journalctl -u systemd-oomd --since "$(echo "$since" | sed 's/T/ /; s/\..*//; s/Z//')" --no-pager -o cat | grep -i kill || echo none
    echo "--- lowest MemAvailable (KiB) in $out/$3.mem"
    sort -k2 -n "$out/$3.mem" | head -n 1
    echo "--- VM units now"
    for f in /sys/fs/cgroup/aether.slice/aether-vm-*.service; do echo "$(basename $f): $(tr '\n' ' ' < $f/cgroup.events) memory.current=$(cat $f/memory.current)"; done
    echo "--- linkmon: $(systemctl is-active linkmon); uptime: $(uptime)" ;;
  *) echo "usage: b4-host.sh memlog-start|memlog-stop|report" >&2; exit 2 ;;
esac
