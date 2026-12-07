#!/usr/bin/env python3
"""Queue runs since the window closed: which test failed each failed job.

Usage: since_window.py <data-dir from fetch.py> <log-dir> > evidence/since-window.md

Downloads the log of every failed job (read-only) into <log-dir> and lists
the Go tests and vitest or Playwright cases it names as failed.
"""
import collections
import csv
import os
import re
import subprocess
import sys

REPO = "3xDevOps/cloudfield"
ANSI = re.compile(r"\x1b\[[0-9;]*m")
FAILED = [re.compile(r"--- FAIL: (\S+)"), re.compile(r" FAIL\s+(src/\S+\.test\.tsx?)"),
          re.compile(r"✘\s+\d+ \[\w+\] › (\S+)")]


def main():
    d, logs = sys.argv[1], sys.argv[2]
    os.makedirs(logs, exist_ok=True)
    runs = {r["run_id"]: r for r in csv.DictReader(open(f"{d}/runs.csv"))}
    done = [r for r in runs.values() if r["status"] == "completed"]
    failed = collections.defaultdict(list)
    for j in csv.DictReader(open(f"{d}/jobs.csv")):
        if j["conclusion"] != "failure" or j["name"] == "CI gate":
            continue
        path = f"{logs}/{j['job_id']}.log"
        if not os.path.exists(path):
            out = subprocess.run(["gh", "api", "--allow-escape-sequences",
                                  f"repos/{REPO}/actions/jobs/{j['job_id']}/logs"],
                                 capture_output=True, text=True, check=True).stdout
            with open(path, "w") as f:
                f.write(out)
        names = []
        for line in open(path, errors="replace"):
            line = ANSI.sub("", line)
            for pattern in FAILED:
                m = pattern.search(line)
                if m and not (pattern is FAILED[0] and "/" in m.group(1)) and m.group(1) not in names:
                    names.append(m.group(1))
        failed[j["run_id"]].append((j["name"], j["failed_step"], names))
    c = collections.Counter(r["conclusion"] for r in done)
    with_failure = [r for r in done if r["run_id"] in failed]
    print("# Queue runs since the window closed\n")
    print(f"Written by `scripts/since_window.py`. `merge_group` runs of `ci.yml` created from "
          f"{min(r['created_at'] for r in done)} to {max(r['created_at'] for r in done)} and "
          f"finished when fetched: {len(done)} ({', '.join(f'{k} {v}' for k, v in sorted(c.items()))}). "
          f"Runs with a failed job other than `CI gate`: {len(with_failure)}. Test names are read "
          "from the failed jobs' logs (`--- FAIL`, a failed vitest file, a failed Playwright "
          "case); subtests are left out. The class of each failure is not judged here.\n")
    print("| run id | PR | created | conclusion | failed job | exiting step | tests named as failed |")
    print("| --- | --- | --- | --- | --- | --- | --- |")
    per_test = collections.defaultdict(list)
    for r in sorted(with_failure, key=lambda r: r["created_at"]):
        for job, step, names in failed[r["run_id"]]:
            print(f"| {r['run_id']} | #{r['pr']} | {r['created_at'][5:16]} | {r['conclusion']} | "
                  f"{job} | {step} | {', '.join(names) or 'none found'} |")
            for n in names:
                if r["run_id"] not in per_test[n]:
                    per_test[n].append(r["run_id"])
    print("\n| test | runs it failed in | of finished runs | run ids |")
    print("| --- | --- | --- | --- |")
    for n, ids in sorted(per_test.items(), key=lambda kv: -len(kv[1])):
        print(f"| `{n}` | {len(ids)} | {len(ids)} of {len(done)} | {', '.join(ids)} |")


if __name__ == "__main__":
    main()
