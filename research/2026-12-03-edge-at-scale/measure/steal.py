#!/usr/bin/env python3
"""Prints, per out/*.jsonl that carries /proc/stat lines, the share of the
machine's CPU time the hypervisor stole between its first and last record."""
import glob
import json
import os
import sys

out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "out")
for path in sorted(glob.glob(os.path.join(out, "*.jsonl"))):
    stats = []
    with open(path) as f:
        for line in f:
            r = json.loads(line)
            if r.get("stat", "").startswith("cpu "):
                stats.append([int(x) for x in r["stat"].split()[1:9]])
    if len(stats) < 2:
        continue
    d = [b - a for a, b in zip(stats[0], stats[-1])]
    total = sum(d)
    if total:
        # user nice system idle iowait irq softirq steal
        print("%-36s steal %4.1f%%  idle %4.1f%%  iowait %4.1f%%" % (
            os.path.basename(path)[:-6], 100 * d[7] / total, 100 * d[3] / total, 100 * d[4] / total))
