#!/usr/bin/env python3
"""Which jobs of a queue run catch what, and how long a run lasts without them.

Usage: jobs_needed.py <data-dir> <evidence-dir> > /tmp/jobs.md

Classes come from evidence/failures-*.md (one per failed job of a run).
"""
import collections
import statistics
import sys

import mqdata
from mqdata import mins, p90, row, table, ts

runs, by_pr, events, prs, stints = mqdata.load(sys.argv[1])
rows = mqdata.failure_rows(sys.argv[2])
cls = collections.defaultdict(dict)
test = {}
for run, pr, job, klass, t, step in rows:
    cls[run][job] = klass
    test[(run, job)] = (t, step)

names = sorted({j["name"] for r in runs for j in r["jobs"]} - {"CI gate", "changes", "suite"})
print("## Jobs of a queue run\n")
print("Written by `scripts/jobs_needed.py`. All queue runs of the window. `failed`: runs in "
      "which the job failed (any run conclusion). `only failed job`: no other job of the run "
      "failed. Class columns count failed jobs by the class the failure tables give that "
      "job in that run; `unclassified`: cancelled runs of 11-27 and 11-28 the tables do not "
      "cover. `ready`: the job also runs at ready (`ci-ready.yml`) or on every pull request "
      "push (`ci.yml`).\n")
table(["job", "ran", "failed", "only failed job", "own change", "entry ahead", "intermittent",
       "infrastructure", "not established", "unclassified", "also runs before the queue"])
pr_jobs = {"audit", "lint", "build-and-test", "store-tests", "dashboard"}
for n in names:
    ran = [r for r in runs if any(j["name"] == n and j["started_at"] for j in r["jobs"])]
    failed = [r for r in ran if n in r["failed_jobs"]]
    only = [r for r in failed if r["failed_jobs"] == [n]]
    c = collections.Counter(cls[r["run_id"]].get(n, "unclassified") for r in failed)
    where = "every PR push" if n in pr_jobs else "at ready (#1342)" if n.startswith(mqdata.READY_JOBS) else "queue only"
    row(n, len(ran), len(failed), len(only), c["own change"], c["entry ahead"], c["intermittent"],
        c["infrastructure"], c["not established"], c["unclassified"], where)

print("\n### Only-failed-job runs by class\n")
table(["job", "only failed job", "own change", "entry ahead", "intermittent or infrastructure",
       "not established", "unclassified"])
for n in names:
    only = [r for r in runs if r["failed_jobs"] == [n]]
    if not only:
        continue
    c = collections.Counter(cls[r["run_id"]].get(n, "unclassified") for r in only)
    row(n, len(only), c["own change"], c["entry ahead"], c["intermittent"] + c["infrastructure"],
        c["not established"], c["unclassified"])

print("\n### Own-change failures, one row per run and job\n")
table(["run", "PR", "created", "job", "test or error (from the failure table)"])
for run, pr, job, klass, t, step in rows:
    if klass == "own change":
        r = next(x for x in runs if x["run_id"] == run)
        row(run, f"#{pr}", f"{r['created']:%m-%d %H:%M}", job, t[:160])

print("\n### Length of a passing run without a set of jobs\n")
print("Length: run `created_at` to the latest end among the remaining jobs (`CI gate` "
      "excluded). Jobs that remain keep their real start times, so runner waits that a "
      "smaller run would not have are still in. `windows` needs `release-build`, so they "
      "are dropped together or `windows` stays.\n")
sets = [
    ("nothing", ()),
    ("ready jobs (2 integration + 2 dashboard-e2e)", mqdata.READY_JOBS),
    ("both integration jobs", ("suite / integration",)),
    ("both dashboard-e2e shards", ("suite / dashboard-e2e",)),
    ("integration (server-rest, browser)", ("suite / integration (server-rest",)),
    ("kvm", ("suite / kvm",)),
    ("windows-install (4 jobs)", ("suite / windows-install",)),
    ("ready jobs + windows-install", mqdata.READY_JOBS + ("suite / windows-install",)),
    ("ready jobs + windows-install + kvm", mqdata.READY_JOBS + ("suite / windows-install", "suite / kvm")),
    ("every suite job", ("suite /",)),
]
periods = [("all passing runs", lambda r: True),
           ("passing runs created after 11-29 20:21 (#1339 evened the integration jobs)",
            lambda r: r["created"] >= ts("2026-11-29T20:21:29Z"))]
for label, keep in periods:
    ok = [r for r in runs if r["conclusion"] == "success" and keep(r)]
    print(f"\n{label}, n={len(ok)}:\n")
    table(["dropped", "median", "p90", "max", "median saved", "p90 saved"])
    full = {r["run_id"]: mins(r["created"], r["end"]) for r in ok}
    for name, prefixes in sets:
        ls = []
        for r in ok:
            js = [j for j in r["jobs"] if j["name"] != "CI gate" and j["completed_at"]
                  and not (prefixes and j["name"].startswith(prefixes))]
            ls.append(mins(r["created"], max(ts(j["completed_at"]) for j in js)))
        sv = [full[r["run_id"]] - x for r, x in zip(ok, ls)]
        row(name, f"{statistics.median(ls):.1f}", f"{p90(ls):.1f}", f"{max(ls):.1f}",
            f"{statistics.median(sv):.1f}", f"{p90(sv):.1f}")

print("\n## The job that ends a passing run\n")
print("Per passing run: the job whose end is latest (`CI gate` excluded), and the gap to the "
      "next-latest job end. Shortening the last job by x minutes shortens the run by "
      "min(x, gap) when nothing else moves.\n")
for label, keep in periods:
    ok = [r for r in runs if r["conclusion"] == "success" and keep(r)]
    enders = collections.defaultdict(list)
    for r in ok:
        js = sorted((ts(j["completed_at"]), j["name"]) for j in r["jobs"]
                    if j["name"] != "CI gate" and j["completed_at"])
        enders[js[-1][1]].append(mins(js[-2][0], js[-1][0]))
    print(f"\n{label}, n={len(ok)}:\n")
    table(["last job", "runs", "gap to next: median", "p90", "run cut if 2 min shorter: total",
           "5 min", "10 min"])
    for n, gaps in sorted(enders.items(), key=lambda kv: -len(kv[1])):
        row(n, len(gaps), f"{statistics.median(gaps):.1f}", f"{p90(gaps):.1f}",
            *[f"{sum(min(x, g) for g in gaps):.0f}" for x in (2, 5, 10)])
