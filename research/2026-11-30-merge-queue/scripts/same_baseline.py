#!/usr/bin/env python3
"""Every candidate on one baseline: the rate replay at the failure rate still
open on main, 2 entries built at once, ALLGREEN, requeue after 26 minutes,
100 seeds. Saved = minutes per merged pull request against that baseline.

Usage: same_baseline.py <data-dir> <evidence-dir> > evidence/same-baseline.md
"""
import re
import statistics
import sys

import mqdata
import replay
import shorter

SEEDS = 100
S = shorter.S


def compare(entries_b, f_b, build=2, shave=None, pool=None):
    f = S["rate_left"]
    med, mean, tot = [], [], []
    for seed in range(SEEDS):
        base = dict(requeue=26, flaky_rate=f, seed=seed)
        new = dict(requeue=26, flaky_rate=f_b, seed=seed, shave=shave)
        if pool:
            base["pool"], new["pool"] = 2, pool
        a = replay.per_pr(S["entries"], replay.simulate(S["entries"], 2, "allgreen", **base))
        b = replay.per_pr(entries_b, replay.simulate(entries_b, build, "allgreen", **new))
        d = [a[p] - b[p] for p in b if p in a]
        med.append(statistics.median(d))
        mean.append(statistics.mean(d))
        tot.append(sum(d))
    return f"| {statistics.mean(med):.0f} | {statistics.mean(mean):.0f} | {statistics.mean(tot):.0f} |"


def main():
    f = S["rate_left"]
    notfixed = set()
    for line in open(sys.argv[2] + "/intermittent-tests.md"):
        cells = [c.strip() for c in line.strip().strip("|").split(" | ")]
        if len(cells) >= 6 and cells[5].startswith("not fixed"):
            notfixed |= set(re.findall(r"\b\d{11}\b", cells[2]))
    still = [r for r in S["flaky"] if r["run_id"] in notfixed]
    inready = [r["run_id"] for r in still
               if all(j.startswith(mqdata.READY_JOBS) for j in r["failed_jobs"])]
    f_less = (len(still) - len(inready)) / len(S["seen"])
    dropped, shave, _ = shorter.scenario(mqdata.READY_JOBS)
    five = shorter.scenario((), ("suite / integration", 5))[1]

    print("# The candidates on one baseline\n")
    print(f"Written by `scripts/same_baseline.py`. Baseline: rate replay (`replay.py`), "
          f"failure rate {f:.3f} (runs with a source not fixed on main, {len(still)} of "
          f"{len(S['seen'])}), 2 entries built at once, ALLGREEN, requeue after 26 minutes, "
          f"mean over {SEEDS} seeds. Saved: minutes per merged pull request against that "
          "baseline. The trace replay in `candidates.md` uses the window's own failures "
          "instead, which overloads the queue and magnifies every saving; these rows are "
          "the ones to compare with each other.\n")
    print(f"{len(inready)} of the {len(still)} runs with a source not fixed failed only in "
          f"the integration or dashboard-e2e jobs ({', '.join(inready)}), so dropping those "
          f"jobs from the queue run also lowers the rate to {f_less:.3f}: the savings of "
          "the first three rows overlap and do not add.\n")
    print("| change | saved median | saved mean | saved total |")
    print("| --- | --- | --- | --- |")
    print("| intermittent failures still open fixed (rate to 0) " + compare(S["entries"], 0.0))
    print("| integration and dashboard-e2e out of the queue run, rate unchanged "
          + compare(dropped, f, shave=shave))
    print(f"| the same, rate {f_less:.3f} " + compare(dropped, f_less, shave=shave))
    print("| both integration jobs 5 minutes shorter " + compare(S["entries"], f, shave=five))
    print("| 3 built at once, runners unlimited " + compare(S["entries"], f, build=3))
    for pool in (2, 2.5, 3):
        print(f"| 3 built at once, runner pool {pool} runs' worth "
              + compare(S["entries"], f, build=3, pool=pool))


if __name__ == "__main__":
    main()
