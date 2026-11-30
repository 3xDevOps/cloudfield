#!/usr/bin/env python3
"""Queue runs since #1348 and #1349 (22 jobs a run) against the window's.

Usage: after_shards.py <baseline-data-dir> <after-data-dir> > evidence/after-22-jobs.md

The after directory is written by
`fetch.py <raw-dir> <after-data-dir> 2026-11-30T04:16:00Z`.
"""
import collections
import csv
import math
import statistics
import sys
from datetime import datetime, timezone

EVENED = "2026-11-29T20:21:00Z"


def ts(s):
    return datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)


def mins(a, b):
    return (ts(b) - ts(a)).total_seconds() / 60


def stats(xs):
    xs = sorted(xs)
    if not xs:
        return "n=0"
    return (f"n={len(xs)} median {statistics.median(xs):.1f} "
            f"p90 {xs[math.ceil(0.9 * len(xs)) - 1]:.1f} max {xs[-1]:.1f}")


def load(d):
    jobs = collections.defaultdict(list)
    for j in csv.DictReader(open(f"{d}/jobs.csv")):
        if j["conclusion"] != "skipped" and j["started_at"] and j["completed_at"] \
                and j["name"] not in ("CI gate", "changes"):
            jobs[j["run_id"]].append(j)
    return list(csv.DictReader(open(f"{d}/runs.csv"))), jobs


def summarise(label, runs, jobs):
    ok = [r for r in runs if r["conclusion"] == "success"]
    lengths = [mins(r["created_at"], max(j["completed_at"] for j in jobs[r["run_id"]])) for r in ok]
    longest = [max(mins(j["created_at"], j["started_at"]) for j in jobs[r["run_id"]]) for r in ok]
    waits = [mins(j["created_at"], j["started_at"]) for r in ok for j in jobs[r["run_id"]]]
    count = [len(jobs[r["run_id"]]) for r in ok]
    work = [sum(mins(j["started_at"], j["completed_at"]) for j in jobs[r["run_id"]]) for r in ok]
    print(f"| {label} | {len(ok)} | {statistics.median(count):.0f} | {stats(lengths)} | "
          f"{stats(longest)} | {stats(waits)} | {statistics.median(work):.0f} |")


def main():
    base_runs, base_jobs = load(sys.argv[1])
    after_runs, after_jobs = load(sys.argv[2])
    done = [r for r in after_runs if r["status"] == "completed"]
    c = collections.Counter(r["conclusion"] for r in done)
    print("# Queue runs at 22 jobs\n")
    print("Written by `scripts/after_shards.py`. #1348 and #1349 merged at 04:13Z and 04:16Z "
          "on 2026-11-30 and added three jobs to a queue run (two integration jobs became four, two "
          "dashboard-e2e shards three). Passing runs only; `CI gate` and `changes` left out of the job "
          "counts and waits. Minutes.\n")
    print(f"Runs created from 2026-11-30T04:16Z and finished when fetched: {len(done)} "
          f"({', '.join(f'{k} {v}' for k, v in sorted(c.items()))}); first "
          f"{min(r['created_at'] for r in done)}, last {max(r['created_at'] for r in done)}.\n")
    print("| runs | passing | jobs a run (median) | run length | longest wait for a runner "
          "in the run | wait for a runner, every job | job-minutes a run (median) |")
    print("| --- | --- | --- | --- | --- | --- | --- |")
    summarise("window to 2026-11-30T02:27Z", base_runs, base_jobs)
    summarise("of those, after #1339 evened the integration jobs (11-29 20:21Z)",
              [r for r in base_runs if r["created_at"] >= EVENED], base_jobs)
    summarise("since #1348 and #1349", done, after_jobs)
    print("\nOne row per run since the change:\n")
    print("| run id | created | conclusion | jobs started | length | longest wait | last job to finish |")
    print("| --- | --- | --- | --- | --- | --- | --- |")
    for r in done:
        js = after_jobs[r["run_id"]]
        if not js:
            continue
        last = max(js, key=lambda j: j["completed_at"])
        print(f"| {r['run_id']} | {r['created_at'][11:16]} | {r['conclusion']} | {len(js)} | "
              f"{mins(r['created_at'], last['completed_at']):.1f} | "
              f"{max(mins(j['created_at'], j['started_at']) for j in js):.1f} | {last['name']} |")


if __name__ == "__main__":
    main()
