import glob
import os
import re
import statistics

# Median of each step on the "scheduler: agent start" lines of a log's measured runs.
KEYS = ["total_ms", "plan_ms", "disks_ms", "prepare_ms", "network_ms", "unit_ms", "hypervisor_ms",
        "guest_boot_ms", "guest_setup_ms", "helper_boot_ms", "agent_ms", "agent_start_ms"]
for path in sorted(glob.glob(os.path.join(os.path.dirname(os.path.abspath(__file__)), "logs", "launch-*.log"))):
    text = open(path, errors="replace").read()
    runs = re.findall(r"RUN \d+ busy=\d+ launch_ms=\d+ ready_ms=\d+ weight=.*? run=(\S+)", text)
    rows = []
    for run in runs:
        m = re.search(r"scheduler: agent start.*run=%s (.*)" % re.escape(run), text)
        if m:
            rows.append({k: float(v) for k, v in re.findall(r"(\w+_ms)=([\d.]+)", m.group(1))})
    if rows:
        print(os.path.basename(path), "n=%d" % len(rows),
              " ".join("%s=%.0f" % (k.replace("_ms", ""), statistics.median(r.get(k, 0) for r in rows)) for k in KEYS))
