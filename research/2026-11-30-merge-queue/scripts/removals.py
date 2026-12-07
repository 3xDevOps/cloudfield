#!/usr/bin/env python3
"""What removals from the queue cost: merge_conflict, manual, failed_checks.

Usage: removals.py <data-dir> <evidence-dir> <git-dir> <main-commit> > /tmp/removals.md

Files of a pull request come from its squash commit on main (`git log
--name-only`), so only merged pull requests have a file list.
"""
import collections
import re
import subprocess
import sys
from datetime import timedelta

import mqdata
from mqdata import mins, row, stats, table, ts

d, evd, git, tip = sys.argv[1:5]
runs, by_pr, events, prs, stints = mqdata.load(d)
classes = collections.defaultdict(dict)
for run, pr, job, klass, _, _ in mqdata.failure_rows(evd):
    classes[run][job] = klass

log = subprocess.run(["git", "-C", git, "log", "--first-parent", "--since=2026-11-24",
                      "--format=@@%H|%cI|%s", "--name-only", tip],
                     check=True, capture_output=True, text=True).stdout
files, merged_commit = {}, {}
for block in log.split("@@")[1:]:
    head, *names = block.strip().split("\n")
    _, when, subject = head.split("|", 2)
    m = re.search(r"\(#(\d+)\)$", subject)
    if m:
        files[m.group(1)] = {n for n in names if n}
        merged_commit[m.group(1)] = ts(when.replace("+00:00", "Z"))

window = [s for s in stints if s["removed"] and s["removed"] >= mqdata.SINCE]
out = [s for s in window if s["reason"] not in ("merged",)]
removed = [(s["removed"], s["pr"], s["reason"]) for s in out]

cancel_cause = collections.defaultdict(list)
for r in runs:
    if r["conclusion"] != "cancelled":
        continue
    cut = r["stop"] or ts(r["updated_at"])
    near = sorted(x for x in removed if timedelta(minutes=-1) <= cut - x[0] <= timedelta(minutes=15))
    if near and near[-1][1] != r["pr"]:
        cancel_cause[(near[-1][1], near[-1][0])].append(r)

job_min = {}
for r in runs:
    job_min[r["run_id"]] = sum(mins(ts(j["started_at"]), ts(j["completed_at"]))
                               for j in r["jobs"] if j["started_at"] and j["completed_at"])


def context(s):
    """Why a manual removal happened, from what the data shows around it."""
    evs = events[s["pr"]]
    near = lambda name, before, after: any(
        ev == name and s["removed"] - timedelta(minutes=before) <= at <= s["removed"] + timedelta(minutes=after)
        for at, ev, _ in evs)
    done = [r for r in s["runs"] if r["end"] and r["end"] <= s["removed"] + timedelta(minutes=1)]
    last = done[-1] if done else None
    if last and last["failed_jobs"]:
        cs = set(classes.get(last["run_id"], {}).values())
        state = f"own last run failed ({mqdata.run_class(cs) if cs else 'unclassified'})"
    elif last and last["conclusion"] == "success":
        state = "own last run passed"
    elif last:
        state = f"own last run {last['conclusion']}"
    else:
        state = "no finished run"
    marks = []
    if near("ConvertToDraftEvent", 2, 2):
        marks.append("draft")
    if near("HeadRefForcePushedEvent", 10, 10):
        marks.append("force-push within 10 min")
    nxt = [t for t in stints if t["pr"] == s["pr"] and t["added"] > s["removed"]]
    if nxt and mins(s["removed"], nxt[0]["added"]) <= 5:
        marks.append("queued again within 5 min")
    return state, marks


print("## Removals\n")
print("Written by `scripts/removals.py`. Stints removed 2026-11-27T00:00Z or later. "
      "`rebuilds caused`: cancelled runs of other entries whose first cancelled job came "
      "-1 to 15 minutes after this removal and after no later removal (the rule of "
      "`timings.md` section 6). Runner-minutes are the sum of job run times.\n")
table(["reason", "removals", "minutes in queue before removal", "own runs", "own runner-min",
       "rebuilds caused", "their runner-min", "queued again", "minutes out before queued again",
       "pull requests that merged later"])
for reason in ("merge_conflict", "manual", "failed_checks"):
    ss = [s for s in out if s["reason"] == reason]
    own = [r for s in ss for r in s["runs"]]
    reb = [r for s in ss for r in cancel_cause.get((s["pr"], s["removed"]), [])]
    back = []
    for s in ss:
        nxt = [t for t in stints if t["pr"] == s["pr"] and t["added"] > s["removed"]]
        if nxt:
            back.append(mins(s["removed"], nxt[0]["added"]))
    merged_later = sum(1 for s in ss if prs.get(s["pr"], {}).get("merged_at"))
    row(reason, len(ss), stats([mins(s["added"], s["removed"]) for s in ss]), len(own),
        f"{sum(job_min[r['run_id']] for r in own):.0f}", len(reb),
        f"{sum(job_min[r['run_id']] for r in reb):.0f}", len(back), stats(back), merged_later)

print("\nFor pull requests that merged in the window: minutes added by stints that ended "
      "in a removal (time in those stints plus time out of the queue before the next one), "
      "by the reason of the removal.\n")
table(["reason", "removals of PRs that merged", "minutes in the queue", "minutes out", "sum",
       "per merged PR in the window"])
merged_prs = {s["pr"] for s in window if s["reason"] == "merged"}
for reason in ("merge_conflict", "manual", "failed_checks"):
    inq = outq = 0.0
    n = 0
    for s in out:
        if s["reason"] != reason or s["pr"] not in merged_prs:
            continue
        nxt = [t for t in stints if t["pr"] == s["pr"] and t["added"] > s["removed"]]
        n += 1
        inq += mins(s["added"], s["removed"])
        if nxt:
            outq += mins(s["removed"], nxt[0]["added"])
    row(reason, n, f"{inq:.0f}", f"{outq:.0f}", f"{inq + outq:.0f}",
        f"{(inq + outq) / len(merged_prs):.1f}")

print("\n### Manual removals: what preceded each\n")
c = collections.Counter()
for s in out:
    if s["reason"] == "manual":
        state, marks = context(s)
        c[(state, ", ".join(marks) or "-")] += 1
table(["the entry's own last finished run", "other marks", "removals"])
for (state, marks), v in sorted(c.items(), key=lambda kv: -kv[1]):
    row(state, marks, v)

print("\n### Pull requests removed twice or more\n")
table(["PR", "removals in order: reason (minutes in queue; context)", "outcome"])
multi = collections.defaultdict(list)
for s in out:
    multi[s["pr"]].append(s)
for pr, ss in sorted(multi.items(), key=lambda kv: (-len(kv[1]), int(kv[0]))):
    if len(ss) < 2:
        continue
    parts = []
    for s in ss:
        if s["reason"] == "manual":
            state, marks = context(s)
            what = "; ".join([state] + marks)
        else:
            what = f"{len(s['runs'])} runs"
        parts.append(f"{s['reason']} ({mins(s['added'], s['removed']):.0f}; {what})")
    p = prs.get(pr, {})
    row(f"#{pr}", "<br>".join(parts), "merged" if p.get("merged_at") else p.get("state", "?"))

print("\n### Merge conflicts: could they have been known before queueing?\n")
print("For each `merge_conflict` removal: pull requests that merged to main while the entry "
      "waited (between its queueing and its removal) and share a file with it; `ahead at "
      "queueing`: that pull request was already in the queue when this entry was added. A "
      "shared file is a candidate cause, not a proven textual conflict. Files of the "
      "conflicted pull request come from its own squash commit, so a pull request that never "
      "merged has none.\n")
table(["PR", "queued", "removed", "minutes waited", "runs", "merged while waiting",
       "of those sharing a file", "shared files (first 3)", "sharing PR ahead at queueing",
       "sharing PR merged before queueing", "minutes from the last sharing merge to removal"])
for s in out:
    if s["reason"] != "merge_conflict":
        continue
    mine = files.get(s["pr"])
    during = [p for p, t in merged_commit.items() if s["added"] <= t <= s["removed"]]
    if mine is None:
        row(f"#{s['pr']}", f"{s['added']:%m-%d %H:%M}", f"{s['removed']:%m-%d %H:%M}",
            f"{mins(s['added'], s['removed']):.0f}", len(s["runs"]), len(during),
            "not established (no file list)", "-", "-", "-", "-")
        continue
    share = [p for p in during if files[p] & mine]
    ahead = [p for p in share if any(t["pr"] == p and t["added"] <= s["added"] <= (t["removed"] or s["removed"])
                                     for t in stints)]
    prev_add = [t["added"] for t in stints if t["pr"] == s["pr"] and t["added"] < s["added"]]
    since = max(prev_add) if prev_add else ts(prs[s["pr"]]["created_at"])
    before = [p for p, t in merged_commit.items() if since <= t < s["added"] and files[p] & mine]
    shared = sorted({f for p in share for f in files[p] & mine})
    row(f"#{s['pr']}", f"{s['added']:%m-%d %H:%M}", f"{s['removed']:%m-%d %H:%M}",
        f"{mins(s['added'], s['removed']):.0f}", len(s["runs"]), len(during),
        ", ".join(f"#{p}" for p in share) or "none", ", ".join(shared[:3]) or "-",
        ", ".join(f"#{p}" for p in ahead) or "none", ", ".join(f"#{p}" for p in before) or "none",
        f"{mins(max(merged_commit[p] for p in share), s['removed']):.1f}" if share else "-")
