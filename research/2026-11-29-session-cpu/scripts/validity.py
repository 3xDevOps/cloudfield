#!/usr/bin/env python3
"""Was the VM running for the whole of each measurement?

usage: validity.py <raw-dir>

On a one-CPU guest /proc/stat advances one second per second of running
time (busy + steal + idle + iowait). A session VM that is saved or frozen
stops counting while the monotonic clock is advanced on restore, so
wall - accounted is the time the VM did not run. A measurement is kept
when that gap is under 2% of its wall time.
"""
import glob
import json
import os
import sys

rows = []
for path in glob.glob(os.path.join(sys.argv[1], "*.json")):
    with open(path) as f:
        d = json.load(f)
    rows.append((os.path.getmtime(path), d))
print("label | wall s | accounted s | gap s | verdict")
print("--- | --- | --- | --- | ---")
for _, d in sorted(rows, key=lambda r: r[0]):
    accounted = sum(d["machine_stat_delta_s"].values()) / d["nproc"]
    gap = d["wall_s"] - accounted
    verdict = "kept" if gap < max(1.0, 0.02 * d["wall_s"]) else "INVALID: the VM did not run for part of it"
    print(f"{d['label']} | {d['wall_s']} | {accounted:.1f} | {gap:.1f} | {verdict}")
