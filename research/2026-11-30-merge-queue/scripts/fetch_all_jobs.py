#!/usr/bin/env python3
"""Fetch every Actions job of the window, all workflows and events, to count
how many jobs ran at once. Read-only gh calls.

Usage: fetch_all_jobs.py <raw-dir> <data-dir> <day>...   (day: 2026-11-27)
"""
import csv
import json
import os
import subprocess
import sys

REPO = "3xDevOps/cloudfield"


def gh(url):
    out = subprocess.run(["gh", "api", url], check=True, capture_output=True, text=True)
    return json.loads(out.stdout)


def paginate(url, key):
    items, page = [], 1
    while True:
        got = gh(f"{url}&per_page=100&page={page}")[key]
        items += got
        if len(got) < 100:
            return items
        page += 1


def main():
    raw, data, days = sys.argv[1], sys.argv[2], sys.argv[3:]
    os.makedirs(f"{raw}/jobs", exist_ok=True)
    with open(f"{data}/alljobs.csv", "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(["run_id", "workflow", "event", "run_conclusion", "job_id", "name",
                    "conclusion", "created_at", "started_at", "completed_at", "labels"])
        for day in days:
            runs = paginate(f"repos/{REPO}/actions/runs?created={day}", "workflow_runs")
            if len(runs) >= 1000:
                raise SystemExit(f"{day}: the run list is at the API's 1000-result limit")
            for r in runs:
                if r["status"] != "completed":
                    continue
                path = f"{raw}/jobs/{r['id']}.json"
                if os.path.exists(path):
                    with open(path) as jf:
                        jobs = json.load(jf)
                else:
                    jobs = paginate(f"repos/{REPO}/actions/runs/{r['id']}/jobs?filter=all", "jobs")
                    with open(path, "w") as jf:
                        json.dump(jobs, jf)
                for j in jobs:
                    if j["conclusion"] == "skipped" or not j["started_at"]:
                        continue
                    w.writerow([r["id"], r["path"].rsplit("/", 1)[-1], r["event"],
                                r["conclusion"] or "", j["id"], j["name"], j["conclusion"] or "",
                                j["created_at"], j["started_at"], j["completed_at"] or "",
                                " ".join(j.get("labels") or [])])


if __name__ == "__main__":
    main()
