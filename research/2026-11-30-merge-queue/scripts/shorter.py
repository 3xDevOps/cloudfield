#!/usr/bin/env python3
"""Replay the queue with shorter runs: a job shortened, or a set of jobs dropped.

Usage: shorter.py <data-dir> <evidence-dir> > /tmp/shorter.md

Uses the trace replay of replay.py (ALLGREEN, R = 26). A passing run is cut to
the latest end among its remaining jobs; failed runs keep their length. When a
set of jobs is dropped, a failed run whose failed jobs all lie in that set
becomes a pass: for an intermittent failure that is time saved, for an own
change it is a failure the queue no longer catches.
"""
import copy
import statistics
import sys

import mqdata
import replay
from mqdata import mins, row, table, ts

S = replay.setup(sys.argv[1], sys.argv[2])
runs = {r["run_id"]: r for r in S["runs"]}


def ends(r, drop=(), minus=None):
    js = [j for j in r["jobs"] if j["name"] != "CI gate" and j["completed_at"]]
    out = []
    for j in js:
        if drop and j["name"].startswith(drop):
            continue
        e = ts(j["completed_at"])
        m = mins(r["created"], e)
        if minus and j["name"].startswith(minus[0]):
            m -= minus[1]
        out.append(m)
    return max(out)


def scenario(drop=(), minus=None):
    shave = {}
    for r in S["runs"]:
        if r["conclusion"] == "success" and r["end"]:
            shave[r["run_id"]] = ends(r) - ends(r, drop, minus)
    entries = copy.deepcopy(S["entries"])
    flipped = {"own": 0, "flaky": 0}
    if drop:
        for e in entries:
            outs = []
            for kind, length, rid in e["outs"]:
                if kind != "pass" and rid and runs[rid]["failed_jobs"] and \
                        all(j.startswith(drop) for j in runs[rid]["failed_jobs"]):
                    flipped[kind] += 1
                    kind, length = "pass", e["pass_len"]
                    rid = e["pass_rid"]
                outs.append((kind, length, rid))
            e["outs"] = outs
    return entries, shave, flipped


print("## Shorter runs, replayed\n")
print(__doc__.split("\n\n", 2)[2].strip().replace('"""', ""))
print("\n`saved` is against the unchanged trace replay at the same build setting, per pull "
      "request that merged in both.\n")
table(["change", "build", "median cut of a passing run", "failures that become passes: intermittent",
       "own change (now uncaught in the queue)", "saved per merged PR: median", "p90", "total",
       "runner-min"])
cases = [("both integration jobs 2 min shorter", (), ("suite / integration", 2)),
         ("both integration jobs 5 min shorter", (), ("suite / integration", 5)),
         ("both integration jobs 10 min shorter", (), ("suite / integration", 10)),
         ("drop the ready jobs from the queue run", mqdata.READY_JOBS, None),
         ("drop windows-install from the queue run", ("suite / windows-install",), None),
         ("drop the ready jobs and windows-install", mqdata.READY_JOBS + ("suite / windows-install",), None)]
for b in (2, 3):
    base = replay.per_pr(S["entries"], replay.simulate(S["entries"], b, "allgreen", requeue=26))
    rng = __import__("random").Random(1)
    noise = []
    for _ in range(20):
        shave = {r["run_id"]: rng.uniform(-0.5, 0.5) for r in S["runs"]}
        pp = replay.per_pr(S["entries"], replay.simulate(S["entries"], b, "allgreen", requeue=26, shave=shave))
        noise.append(sum(base[p] - pp[p] for p in pp if p in base))
    row(f"noise: every passing run moved by a random -0.5 to +0.5 min (20 draws; total saved "
        f"min {min(noise):.0f}, max {max(noise):.0f}, sd {statistics.pstdev(noise):.0f})",
        b, "-", "-", "-", "-", "-", "-", "-")
    for label, drop, minus in cases:
        entries, shave, flipped = scenario(drop, minus)
        res = replay.simulate(entries, b, "allgreen", requeue=26, shave=shave)
        pp = replay.per_pr(entries, res)
        saved = [base[p] - pp[p] for p in pp if p in base]
        cut = [v for v in shave.values()]
        row(label, b, f"{statistics.median(cut):.1f}", flipped["flaky"], flipped["own"],
            *replay.fmt(replay.summary(saved)), f"{res['run_min'] * S['scale']:.0f}")
