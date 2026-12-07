#!/usr/bin/env python3
"""Runner capacity: jobs running at once, and whether waits begin at a fixed count.

Usage: runners.py <data-dir> > /tmp/runners.md

Reads data/alljobs.csv (every workflow) for concurrency and data/jobs.csv for
the queue runs' own waits.
"""
import collections
import csv
import statistics
import sys

import mqdata
from mqdata import mins, p90, row, stats, table, ts

d = sys.argv[1]
GROUP = {"ubuntu-latest": "linux x64", "ubuntu-24.04": "linux x64", "ubuntu-24.04-arm": "linux arm64",
         "windows-latest": "windows x64", "windows-11-arm": "windows arm64"}

jobs, bad = [], 0
for j in csv.DictReader(open(f"{d}/alljobs.csv")):
    if not j["started_at"] or not j["completed_at"]:
        continue
    c, s, e = ts(j["created_at"]), ts(j["started_at"]), ts(j["completed_at"])
    if c > s:
        bad += 1
        c = s
    j["c"], j["s"], j["e"] = c, s, e
    j["g"] = GROUP.get(j["labels"], j["labels"] or "none")
    jobs.append(j)
days = collections.Counter(f"{j['c']:%m-%d}" for j in jobs)
lo, hi = min(j["s"] for j in jobs), max(j["e"] for j in jobs)

print("## Runners\n")
print(f"Written by `scripts/runners.py` from `data/alljobs.csv`: {len(jobs)} jobs that started, "
      f"all workflows and events, created " + ", ".join(f"{k} {v}" for k, v in sorted(days.items()))
      + f"; first start {lo:%m-%d %H:%M}, last end {hi:%m-%d %H:%M}. {bad} jobs have "
      "`created_at` after `started_at` (re-run attempts keep the first creation time is one "
      "possible reason; not checked); their wait is taken as 0.\n")
print("Labels: " + ", ".join(f"{k} {v}" for k, v in collections.Counter(j["labels"] for j in jobs).most_common())
      + ".\n")

# Sweep: running per group, and jobs waiting (created, not yet started) per group.
marks = []
for j in jobs:
    marks += [(j["s"], 1, "run", j["g"]), (j["e"], -1, "run", j["g"])]
    if j["s"] > j["c"]:
        marks += [(j["c"], 1, "wait", j["g"]), (j["s"], -1, "wait", j["g"])]
marks.sort(key=lambda m: (m[0], m[1]))
run, wait = collections.Counter(), collections.Counter()
held = collections.defaultdict(collections.Counter)
held_wait = collections.defaultdict(collections.Counter)
prev = marks[0][0]
peak = collections.Counter()
for t, step, kind, g in marks:
    dt = mins(prev, t)
    if dt > 0:
        total = sum(run.values())
        anywait = sum(wait.values()) > 0
        held["all"][total] += dt
        for k in set(GROUP.values()):
            held[k][run[k]] += dt
        if anywait:
            held_wait["all"][total] += dt
            for k in set(GROUP.values()):
                if wait[k]:
                    held_wait[k][run[k]] += dt
    prev = t
    (run if kind == "run" else wait)[g] += step
    peak[g] = max(peak[g], run[g])
    peak["all"] = max(peak["all"], sum(run.values()))


def quant(counter, q):
    tot = sum(counter.values())
    acc = 0
    for k in sorted(counter):
        acc += counter[k]
        if acc >= q * tot:
            return k
    return max(counter)


print("### Who uses the runners\n")
span = mins(lo, hi)
table(["workflow, event", "jobs", "job-minutes", "share of all job-minutes",
       "as a share of 20 runners over the span"])
use = collections.Counter()
cnt = collections.Counter()
for j in jobs:
    k = f"{j['workflow']}, {j['event']}"
    use[k] += mins(j["s"], j["e"])
    cnt[k] += 1
alluse = sum(use.values())
for k, v in use.most_common():
    row(k, cnt[k], f"{v:.0f}", f"{100 * v / alluse:.0f}%", f"{100 * v / (20 * span):.0f}%")
row("all", sum(cnt.values()), f"{alluse:.0f}", "100%", f"{100 * alluse / (20 * span):.0f}%")
print()

print("### Jobs running at once\n")
print("Time-weighted over the span above. `while a job waits`: only the moments when at least "
      "one job of that group had been created and not started (any wait, even seconds).\n")
table(["group", "peak", "median", "p90", "share of time with a job waiting",
       "while a job waits: median running", "p10", "p90", "max"])
for g in ["all"] + sorted(set(GROUP.values())):
    h, w = held[g], held_wait[g]
    tot = sum(h.values())
    row(g, peak[g], quant(h, 0.5), quant(h, 0.9), f"{100 * sum(w.values()) / tot:.0f}%" if tot else "-",
        quant(w, 0.5) if w else "-", quant(w, 0.1) if w else "-", quant(w, 0.9) if w else "-",
        max(w) if w else "-")

print("\n### Do long waits begin at a fixed count?\n")
print("For every job that waited 2 minutes or more: how many jobs of its group, and of all "
      "groups, were running at the moment it was created. A concurrency limit would show "
      "as these counts piling up at one value.\n")
starts = sorted((j["s"], j["e"], j["g"]) for j in jobs)


def running_at(t, g=None):
    return sum(1 for s, e, gg in starts if s <= t < e and (g is None or gg == g))


long = [j for j in jobs if mins(j["c"], j["s"]) >= 2]
table(["group", "jobs that waited 2+ min", "running in group when created: min", "p10", "median",
       "p90", "max", "running in all groups: min", "median", "max"])
for g in sorted(set(GROUP.values())):
    mine = [j for j in long if j["g"] == g]
    if not mine:
        row(g, 0, *["-"] * 8)
        continue
    a = sorted(running_at(j["c"], g) for j in mine)
    b = sorted(running_at(j["c"]) for j in mine)
    row(g, len(mine), a[0], a[len(a) // 10], statistics.median(a), p90(a), a[-1], b[0],
        statistics.median(b), b[-1])

print("\nDistribution of the all-groups running count when a 2+ minute wait began "
      "(linux x64 jobs):\n")
lx = sorted(running_at(j["c"]) for j in long if j["g"] == "linux x64")
hist = collections.Counter(x // 5 * 5 for x in lx)
print(", ".join(f"{k}-{k + 4}: {v}" for k, v in sorted(hist.items())))
print("\nThe same, one value per count (all groups running when the wait began : jobs), for "
      "every group's 2+ minute waits:\n")
h1 = collections.Counter(running_at(j["c"]) for j in long)
print(", ".join(f"{k}: {v}" for k, v in sorted(h1.items())))
print("\nAll groups running just before each of those jobs started (it got a runner):\n")
h2 = collections.Counter(running_at(j["s"]) - 0 for j in long)
print(", ".join(f"{k}: {v}" for k, v in sorted(h2.items())))
print("\nTime-weighted share of the span at each all-groups running count:\n")
tot = sum(held["all"].values())
print(", ".join(f"{k}: {100 * v / tot:.1f}%" for k, v in sorted(held["all"].items())))
print("\nThe same count for linux x64 jobs that started within 10 seconds of creation:\n")
quick = [j for j in jobs if j["g"] == "linux x64" and (j["s"] - j["c"]).total_seconds() <= 10]
hq = collections.Counter(running_at(j["c"]) // 5 * 5 for j in quick)
print(", ".join(f"{k}-{k + 4}: {v}" for k, v in sorted(hq.items())))

print("\n### Waiting for runners inside a passing queue run\n")
print("From `data/jobs.csv`. Zero-wait length: the same run if every job had started the "
      "moment it was created: `changes`, then the longest of the other jobs (`windows` after "
      "`release-build`), then `CI gate`, each at its real run time. Runner wait = real "
      "length minus zero-wait length.\n")
runs, by_pr, events, prs, stints = mqdata.load(d)
waits, lens = [], []
for r in runs:
    if r["conclusion"] != "success":
        continue
    dur = {j["name"]: mins(ts(j["started_at"]), ts(j["completed_at"])) for j in r["jobs"]
           if j["started_at"] and j["completed_at"]}
    mid = max([v for k, v in dur.items() if k not in ("changes", "CI gate", "suite / windows")] +
              [dur.get("suite / release-build (binaries, desktop, android)", 0) + dur.get("suite / windows", 0)])
    zero = dur.get("changes", 0) + mid + dur.get("CI gate", 0)
    real = mins(r["created"], r["end"])
    waits.append(real - zero)
    lens.append(real)
print(f"- passing runs: length {stats(lens)}")
print(f"- runner wait inside them: {stats(waits)}; {100 * sum(waits) / sum(lens):.0f}% of their "
      "summed length")
merged = [s for s in stints if s["reason"] == "merged" and s["removed"] >= mqdata.SINCE]
first = {}
for s in stints:
    first.setdefault(s["pr"], s["added"])
queue_total = sum(mins(first[s["pr"]], s["removed"]) for s in merged)
print(f"- summed first-queued-to-merged time of the {len(merged)} pull requests merged in the "
      f"window: {queue_total:.0f} min; summed runner wait inside all passing runs: "
      f"{sum(waits):.0f} min ({100 * sum(waits) / queue_total:.1f}%). Runner waits in failed "
      "or discarded runs, and their knock-on delay to the entries behind, are not in this share.")
