#!/usr/bin/env python3
"""Fetch merge-queue records from GitHub with read-only gh calls.

Usage: fetch.py <raw-dir> <data-dir> [since=2026-11-27T00:00:00Z]

Raw JSON goes to <raw-dir> (keep it outside the repository); the CSVs the
analysis reads go to <data-dir>. Pull requests are identified by number only.
"""
import csv
import json
import os
import re
import subprocess
import sys

REPO = "3xDevOps/cloudfield"
OWNER, NAME = REPO.split("/")

TIMELINE = """
query($owner:String!,$name:String!,$n:Int!,$after:String){
  repository(owner:$owner,name:$name){pullRequest(number:$n){
    number createdAt mergedAt closedAt state isDraft changedFiles
    timelineItems(first:100,after:$after,itemTypes:[READY_FOR_REVIEW_EVENT,
      CONVERT_TO_DRAFT_EVENT,ADDED_TO_MERGE_QUEUE_EVENT,
      REMOVED_FROM_MERGE_QUEUE_EVENT,MERGED_EVENT,HEAD_REF_FORCE_PUSHED_EVENT]){
      pageInfo{hasNextPage endCursor}
      nodes{__typename
        ... on ReadyForReviewEvent{createdAt}
        ... on ConvertToDraftEvent{createdAt}
        ... on AddedToMergeQueueEvent{createdAt}
        ... on RemovedFromMergeQueueEvent{createdAt reason}
        ... on MergedEvent{createdAt}
        ... on HeadRefForcePushedEvent{createdAt}
      }}}}}
"""


def gh(*args):
    out = subprocess.run(["gh", *args], check=True, capture_output=True, text=True)
    return out.stdout


def cached(path, fetch):
    if os.path.exists(path):
        with open(path) as f:
            return json.load(f)
    data = fetch()
    with open(path, "w") as f:
        json.dump(data, f)
    return data


def paginate(url, key):
    items, page = [], 1
    while True:
        sep = "&" if "?" in url else "?"
        got = json.loads(gh("api", f"{url}{sep}per_page=100&page={page}"))[key]
        items += got
        if len(got) < 100:
            return items
        page += 1


def timeline(n):
    after, pr, nodes = None, None, []
    while True:
        args = ["api", "graphql", "-f", f"query={TIMELINE}", "-F", f"owner={OWNER}",
                "-F", f"name={NAME}", "-F", f"n={n}"]
        if after:
            args += ["-f", f"after={after}"]
        pr = json.loads(gh(*args))["data"]["repository"]["pullRequest"]
        items = pr.pop("timelineItems")
        nodes += items["nodes"]
        if not items["pageInfo"]["hasNextPage"]:
            pr["events"] = nodes
            return pr
        after = items["pageInfo"]["endCursor"]


def main():
    raw, data = sys.argv[1], sys.argv[2]
    since = sys.argv[3] if len(sys.argv) > 3 else "2026-11-27T00:00:00Z"
    os.makedirs(f"{raw}/jobs", exist_ok=True)
    os.makedirs(f"{raw}/prs", exist_ok=True)
    os.makedirs(data, exist_ok=True)

    runs = paginate(
        f"repos/{REPO}/actions/workflows/ci.yml/runs?event=merge_group&created=>={since}",
        "workflow_runs")
    with open(f"{raw}/runs.json", "w") as f:
        json.dump(runs, f)

    prs = set()
    with open(f"{data}/runs.csv", "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(["run_id", "pr", "base_sha", "head_sha", "created_at", "updated_at",
                    "status", "conclusion", "run_attempt"])
        for r in sorted(runs, key=lambda r: r["created_at"]):
            m = re.match(r"gh-readonly-queue/main/pr-(\d+)-([0-9a-f]+)$", r["head_branch"])
            prs.add(int(m.group(1)))
            w.writerow([r["id"], m.group(1), m.group(2), r["head_sha"], r["created_at"],
                        r["updated_at"], r["status"], r["conclusion"] or "", r["run_attempt"]])

    with open(f"{data}/jobs.csv", "w", newline="") as f:
        w = csv.writer(f)
        w.writerow(["run_id", "job_id", "name", "conclusion", "created_at", "started_at",
                    "completed_at", "runner_name", "failed_step"])
        for r in runs:
            if r["status"] != "completed":
                continue
            jobs = cached(f"{raw}/jobs/{r['id']}.json", lambda: paginate(
                f"repos/{REPO}/actions/runs/{r['id']}/jobs?filter=all", "jobs"))
            for j in jobs:
                failed = [s["name"] for s in j.get("steps") or [] if s["conclusion"] == "failure"]
                w.writerow([r["id"], j["id"], j["name"], j["conclusion"] or "", j["created_at"],
                            j["started_at"] or "", j["completed_at"] or "",
                            j.get("runner_name") or "", " | ".join(failed)])

    merged = json.loads(gh("pr", "list", "-R", REPO, "--state", "merged", "--search",
                           f"merged:>={since}", "--limit", "1000", "--json", "number"))
    prs |= {p["number"] for p in merged}

    with open(f"{data}/prs.csv", "w", newline="") as pf, \
            open(f"{data}/events.csv", "w", newline="") as ef:
        pw, ew = csv.writer(pf), csv.writer(ef)
        pw.writerow(["pr", "created_at", "merged_at", "closed_at", "state", "is_draft",
                     "changed_files"])
        ew.writerow(["pr", "at", "event", "reason"])
        for n in sorted(prs):
            pr = cached(f"{raw}/prs/{n}.json", lambda: timeline(n))
            pw.writerow([n, pr["createdAt"], pr["mergedAt"] or "", pr["closedAt"] or "",
                         pr["state"], pr["isDraft"], pr["changedFiles"]])
            for e in pr["events"]:
                ew.writerow([n, e["createdAt"], e["__typename"], e.get("reason") or ""])


if __name__ == "__main__":
    main()
