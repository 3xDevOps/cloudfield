#!/usr/bin/env python3
"""One line per measurement from the summaries measure.py wrote.

usage: summary.py <raw-dir> [label-prefix...]
"""
import glob
import json
import os
import sys

rows = []
for path in glob.glob(os.path.join(sys.argv[1], "*.json")):
    with open(path) as f:
        d = json.load(f)
    if len(sys.argv) > 2 and not any(d["label"].startswith(p) for p in sys.argv[2:]):
        continue
    rows.append((os.path.getmtime(path), d))
print("label | exit | wall s | cpu s (rusage) | machine busy s | steal s | idle s | iowait s | psi cpu some s | psi io some s | max rss MiB")
print("--- | --- | --- | --- | --- | --- | --- | --- | --- | --- | ---")
for _, d in sorted(rows, key=lambda r: r[0]):
    m = d["machine_stat_delta_s"]
    busy = m["user"] + m["nice"] + m["system"] + m["irq"] + m["softirq"]
    print(" | ".join(str(x) for x in (
        d["label"], d["exit"], d["wall_s"], round(d["user_s"] + d["sys_s"], 1), round(busy, 1),
        m["steal"], m["idle"], m["iowait"], d["psi_cpu_delta_s"].get("some"), d["psi_io_delta_s"].get("some"), d["max_rss_mib"])))
