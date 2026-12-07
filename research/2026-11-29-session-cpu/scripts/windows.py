#!/usr/bin/env python3
"""Join the sandbox sampler with the measurements.

usage: windows.py <sampler.csv> <raw-dir> [label-prefix...]

For each measurement (its end is the summary file's mtime, its start that
minus the wall time) prints the lowest MemAvailable the sampler saw, the
drop from the sample just before it started, and the seconds the VM did
not run. The last line is everything outside any measurement: what the
agent program and its sub-agents used while no check ran.
"""
import calendar
import glob
import json
import os
import sys
import time

rows = []
with open(sys.argv[1]) as f:
    next(f)
    for line in f:
        p = line.strip().split(",")
        if len(p) != 8:
            continue
        t = calendar.timegm(time.strptime(p[0], "%Y-%m-%dT%H:%M:%SZ"))
        rows.append((t, *[float(x) for x in p[1:]]))

spans = []
for path in glob.glob(os.path.join(sys.argv[2], "*.json")):
    with open(path) as f:
        d = json.load(f)
    end = os.path.getmtime(path)
    spans.append((end - d["wall_s"], end, d["label"]))
spans.sort()

print("label | start UTC | wall s | lowest MemAvailable MiB | drop MiB | VM not running s")
print("--- | --- | --- | --- | --- | ---")
for start, end, label in spans:
    if start < rows[0][0] - 30:
        continue
    if len(sys.argv) > 3 and not any(label.startswith(p) for p in sys.argv[3:]):
        continue
    inside = [r for r in rows if start <= r[0] <= end + 10]
    before = [r for r in rows if r[0] < start]
    if not inside:
        continue
    low = min(r[7] for r in inside)
    base = before[-1][7] if before else inside[0][7]
    gap = sum(r[6] for r in inside if r[6] > 1)
    print(f"{label} | {time.strftime('%H:%M:%S', time.gmtime(start))} | {end - start:.0f} | {low:.0f} | {base - low:.0f} | {gap:.0f}")

outside = [r for r in rows if not any(s - 10 <= r[0] <= e + 10 for s, e, _ in spans)]
if outside:
    wall = sum(r[1] for r in outside)
    busy = sum(r[2] for r in outside)
    steal = sum(r[4] for r in outside)
    print(f"\noutside any measurement: {wall:.0f} s sampled, busy {busy:.0f} s ({100 * busy / wall:.0f}%), steal {steal:.0f} s")
