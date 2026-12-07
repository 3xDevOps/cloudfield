#!/usr/bin/env python3
"""How much of the one vCPU the host gave during each one-thread spin.

usage: spins.py <raw-dir>

Reads the burn-* and pre-* summaries: busy and steal as a share of wall.
"""
import glob
import json
import os
import sys

rows = []
for path in glob.glob(os.path.join(sys.argv[1], "*.json")):
    name = os.path.basename(path)
    if not (name.startswith("pre-") or name.startswith("burn-")):
        continue
    with open(path) as f:
        d = json.load(f)
    m = d["machine_stat_delta_s"]
    busy = m["user"] + m["nice"] + m["system"] + m["irq"] + m["softirq"]
    rows.append((os.path.getmtime(path), d["label"], 100 * busy / d["wall_s"], 100 * m["steal"] / d["wall_s"]))
print("label | busy % of wall | steal % of wall")
print("--- | --- | ---")
for _, label, busy, steal in sorted(rows):
    print(f"{label} | {busy:.0f} | {steal:.0f}")
print(f"\n{len(rows)} spins: busy {min(r[2] for r in rows):.0f} to {max(r[2] for r in rows):.0f}%, steal {min(r[3] for r in rows):.0f} to {max(r[3] for r in rows):.0f}%")
