#!/usr/bin/env python3
"""ALLGREEN against HEADGREEN in the rate replay, build 2.

Usage: allgreen_cost.py <data-dir> <evidence-dir> > /tmp/allgreen.md
"""
import statistics
import sys

import replay
from mqdata import row, table

S = replay.setup(sys.argv[1], sys.argv[2])
print("## ALLGREEN against HEADGREEN, rate replay, build 2\n")
print("Written by `scripts/allgreen_cost.py`. Model of `replay.py`, rate mode, R = 0 and 26, "
      "50 seeds; minutes per pull request that merged in both, mean over seeds.\n")
table(["f", "R", "HEADGREEN median", "ALLGREEN median", "added per merged PR: mean", "median",
       "total"])
for f in (0.0, S["rate_left"], S["rate"] / 2, S["rate"]):
    for R in (0, 26):
        acc = {"h": [], "a": [], "mean": [], "med": [], "tot": []}
        for seed in range(50):
            pp = {}
            for mode in ("headgreen", "allgreen"):
                res = replay.simulate(S["entries"], 2, mode, requeue=R, flaky_rate=f, seed=seed)
                pp[mode] = replay.per_pr(S["entries"], res)
            common = [p for p in pp["headgreen"] if p in pp["allgreen"]]
            d = [pp["allgreen"][p] - pp["headgreen"][p] for p in common]
            acc["h"].append(statistics.median(pp["headgreen"][p] for p in common))
            acc["a"].append(statistics.median(pp["allgreen"][p] for p in common))
            acc["mean"].append(statistics.mean(d))
            acc["med"].append(statistics.median(d))
            acc["tot"].append(sum(d))
        row(f"{f:.3f}", R, *[f"{statistics.mean(acc[k]):.0f}" for k in ("h", "a", "mean", "med", "tot")])
