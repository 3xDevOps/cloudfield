#!/usr/bin/env python3
"""Queue capacity: runs in flight, merges per batch, throughput.

Usage: capacity.py <data-dir> > evidence/capacity.md
"""
import collections
import csv
import statistics
import sys
from datetime import datetime, timedelta, timezone

CUT = datetime(2026, 11, 29, 22, 9, tzinfo=timezone.utc)


def ts(s):
    return datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)


def mins(a, b):
    return (b - a).total_seconds() / 60


d = sys.argv[1]
runs = [r for r in csv.DictReader(open(f"{d}/runs.csv")) if r["status"] == "completed"]
jobs = collections.defaultdict(list)
for j in csv.DictReader(open(f"{d}/jobs.csv")):
    if j["conclusion"] != "skipped" and j["completed_at"]:
        jobs[j["run_id"]].append(j)
events = [(ts(e["at"]), e["pr"], e["event"], e["reason"])
          for e in csv.DictReader(open(f"{d}/events.csv"))]

print("# Queue capacity\n")
print("Written by `scripts/capacity.py` from `data/`.\n")

print("## Runs in flight\n")
print("A run is in flight from `created_at` to the moment it stopped doing queue work: its "
      "first cancelled job for a cancelled run, else its last job. A discarded group's run "
      "keeps its runners until the next queue run cancels it, so more than two can be in "
      "flight although the queue builds two entries at once.\n")
spans = []
for r in runs:
    js = jobs[r["run_id"]]
    cancelled = [ts(j["completed_at"]) for j in js if j["conclusion"] == "cancelled"]
    end = min(cancelled) if cancelled else max(ts(j["completed_at"]) for j in js)
    spans.append((ts(r["created_at"]), end))
lo, hi = min(a for a, _ in spans), max(b for _, b in spans)
for name, a, b in (("before", lo, CUT), ("after", CUT, hi)):
    marks = sorted([(max(s, a), 1) for s, e in spans if s < b and e > a] +
                   [(min(e, b), -1) for s, e in spans if s < b and e > a])
    held, depth, prev = collections.Counter(), 0, a
    for at, step in marks:
        held[depth] += mins(prev, at)
        depth, prev = depth + step, at
    held[depth] += mins(prev, b)
    total = sum(held.values())
    print(f"- {name} ({total / 60:.1f} h): " + ", ".join(
        f"{k} in flight {100 * v / total:.0f}%" for k, v in sorted(held.items())))

print("\n## Pull requests merged per batch\n")
print("Merges whose `MergedEvent` times are within 10 seconds of each other count as one "
      "batch.\n")
for name, a, b in (("before", lo, CUT), ("after", CUT, hi + timedelta(hours=1))):
    merged = sorted(at for at, _, ev, _ in events if ev == "MergedEvent" and a <= at < b)
    batches = []
    for at in merged:
        if batches and at - batches[-1][-1] <= timedelta(seconds=10):
            batches[-1].append(at)
        else:
            batches.append([at])
    sizes = collections.Counter(len(x) for x in batches)
    hours = mins(a, min(b, hi)) / 60
    print(f"- {name}: {len(merged)} merged in {len(batches)} batches over {hours:.1f} h "
          f"({len(merged) / hours:.2f} per hour); batch sizes: " +
          ", ".join(f"{k}: {v}" for k, v in sorted(sizes.items())))

print("\n## Entries queued and merged per day\n")
print("| day (UTC) | queued (all additions) | first-time queueings | merged | removed without merging |")
print("| --- | --- | --- | --- | --- |")
seen = set()
days = collections.defaultdict(collections.Counter)
for at, pr, ev, reason in sorted(events):
    day = f"{at:%m-%d}"
    if ev == "AddedToMergeQueueEvent":
        days[day]["added"] += 1
        if pr not in seen:
            seen.add(pr)
            days[day]["first"] += 1
    elif ev == "RemovedFromMergeQueueEvent":
        days[day]["merged" if reason == "merged" else "removed"] += 1
for day in sorted(days):
    if day >= "11-27":
        c = days[day]
        print(f"| {day} | {c['added']} | {c['first']} | {c['merged']} | {c['removed']} |")

print("\n## Wait for the first run by queue depth\n")
print("Minutes from an entry being queued to its first run, by how many entries were "
      "already in the queue when it was added.\n")
stints = []
open_at = {}
for at, pr, ev, reason in sorted(events):
    if ev == "AddedToMergeQueueEvent":
        open_at[pr] = at
    elif ev == "RemovedFromMergeQueueEvent" and pr in open_at:
        stints.append((open_at.pop(pr), at, pr))
allruns = collections.defaultdict(list)
for r in csv.DictReader(open(f"{d}/runs.csv")):
    allruns[r["pr"]].append(ts(r["created_at"]))
by_depth = collections.defaultdict(list)
for a, b, pr in stints:
    if a < lo:
        continue
    depth = sum(1 for x, y, q in stints if q != pr and x <= a < y)
    first = [t for t in allruns[pr] if a <= t <= b]
    if first:
        by_depth[min(depth, 12) // 2 * 2].append(mins(a, min(first)))
print("| entries ahead when queued | stints with a run | median wait for the first run | max |")
print("| --- | --- | --- | --- |")
for k in sorted(by_depth):
    xs = by_depth[k]
    label = f"{k} to {k + 1}" if k < 12 else "12 or more"
    print(f"| {label} | {len(xs)} | {statistics.median(xs):.1f} | {max(xs):.1f} |")
