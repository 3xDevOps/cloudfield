#!/usr/bin/env python3
"""Check the failure tables against jobs.csv: every failed job classified once.

Usage: check_failures.py <data-dir> <evidence-dir>
"""
import collections
import sys

import mqdata

runs, by_pr, events, prs, stints = mqdata.load(sys.argv[1])
rows = mqdata.failure_rows(sys.argv[2])
classified = collections.defaultdict(dict)
for run, pr, job, klass, _, _ in rows:
    classified[run][job] = klass
print(f"rows {len(rows)}, runs {len(classified)}")
print("classes:", collections.Counter(r[3] for r in rows))
for r in runs:
    if not r["failed_jobs"]:
        continue
    have = classified.get(r["run_id"], {})
    missing = [j for j in r["failed_jobs"] if j not in have]
    extra = [j for j in have if j not in r["failed_jobs"]]
    if missing or extra:
        print(r["run_id"], r["pr"], r["conclusion"], r["created_at"], "missing", missing, "extra", extra)
