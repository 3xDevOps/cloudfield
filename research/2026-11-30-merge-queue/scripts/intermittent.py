#!/usr/bin/env python3
"""Intermittent failures: what they cost before and after ALLGREEN, and their sources.

Usage: intermittent.py <data-dir> <evidence-dir> > /tmp/intermittent.md
"""
import collections
import re
import statistics
import sys

import mqdata
from mqdata import mins, row, stats, table

runs, by_pr, events, prs, stints = mqdata.load(sys.argv[1])
rows = mqdata.failure_rows(sys.argv[2])
cls = collections.defaultdict(dict)
for run, pr, job, klass, t, step in rows:
    cls[run][job] = klass

print("## Intermittent failures\n")
print("Written by `scripts/intermittent.py`.\n")

print("### Entries that merged after a failed run of their own with no later passing run\n")
print("Merged stints removed before 2026-11-29T22:09Z. A failed run is one with a failed job "
      "(conclusion failure, or cancelled after a job failed). Under HEADGREEN such an entry "
      "merged because a group behind it passed.\n")
c = collections.Counter()
listed = []
merged = [s for s in stints if s["reason"] == "merged" and s["removed"] and
          mqdata.SINCE <= s["removed"] < mqdata.CUT]
for s in merged:
    own = [r for r in s["runs"] if r["conclusion"] in ("success", "failure") or r["failed_jobs"]]
    fails = [i for i, r in enumerate(own) if r["failed_jobs"]]
    if not fails:
        continue
    last = fails[-1]
    if any(r["conclusion"] == "success" for r in own[last + 1:]):
        continue
    r = own[last]
    cs = set(cls[r["run_id"]].values())
    k = mqdata.run_class(cs) if cs else "unclassified"
    c[k] += 1
    listed.append((s["pr"], r["run_id"], k))
print(f"- {sum(c.values())} of {len(merged)} merged stints; by the class of that failed run: "
      + ", ".join(f"{k} {v}" for k, v in c.most_common()) + ".")
print("- " + ", ".join(f"#{p} ({rid}, {k})" for p, rid, k in listed))
own_merged = [x for x in listed if x[2] == "own change"]
if own_merged:
    print(f"- Merged after an own-change failure with no passing run of their own: "
          + ", ".join(f"#{p} run {rid}" for p, rid, _ in own_merged)
          + ". The failure tables say the fix came in a later push; a later stint is not "
            "this one, so check these by hand.")

print("\n### Removal after a failed run, and the wait to come back\n")
print("Stints that ended in `failed_checks`, or in `manual` when the stint's last finished "
      "run had a failed job: minutes from removal to the next queueing, by the class of "
      "that run.\n")
table(["class of the failed run", "removals", "queued again", "minutes out before queued again"])
groups = collections.defaultdict(list)
for s in stints:
    if s["reason"] not in ("failed_checks", "manual") or not s["removed"] or s["removed"] < mqdata.SINCE:
        continue
    done = [r for r in s["runs"] if r["end"] and r["end"] <= s["removed"] + __import__("datetime").timedelta(minutes=1)]
    if not done or not done[-1]["failed_jobs"]:
        continue
    cs = set(cls[done[-1]["run_id"]].values())
    k = mqdata.run_class(cs) if cs else "unclassified"
    nxt = [t for t in stints if t["pr"] == s["pr"] and t["added"] > s["removed"]]
    groups[k].append(mins(s["removed"], nxt[0]["added"]) if nxt else None)
for k, xs in sorted(groups.items()):
    back = [x for x in xs if x is not None]
    row(k, len(xs), len(back), stats(back))

print("\n### Sources of intermittent and infrastructure failures\n")
print("Failed jobs the tables class `intermittent` or `infrastructure`, grouped by the test "
      "or error. A run counts once per source.\n")


KEYS = [("windows-install", ("windows", "Defender", "CLR")), ("suite / windows", ("windows",)),
         ("kvm", ("kvm", "ColdMemory")), ("integration", ("integration",)),
         ("dashboard-e2e", ("e2e/",)), ("dashboard", ("dashboard", ".test.tsx")),
         ("build-and-test", ("build-and-test", "Unit tests")), ("lint", ("lint",))]


def segment(t, job):
    """The part of a shared test cell that belongs to this job, when the cell names jobs."""
    parts = re.split(r";\s+", t)
    if len(parts) == 1:
        return t
    for name, words in KEYS:
        if name in job:
            hit = [p for p in parts if any(w in p for w in words)]
            if hit:
                return hit[0]
    return t


def source(t, job):
    t = segment(t, job)
    if "kvm_memory_test.go:68" in t:
        return "TestKVMColdMemoryReturnsToTheHost"
    if "Defender" in t or "fake-release.exe" in t:
        return "windows-install update: Defender flags `fake-release.exe` (#1247)"
    if re.search(r"apt|mirror|Failed to fetch|packages\.microsoft", t):
        return "apt mirror or package repository"
    m = re.search(r"(Test[A-Za-z0-9_]+)", t)
    if m:
        return m.group(1)
    m = re.search(r"(e2e/[\w./-]+\.spec\.ts:\d+)", t)
    if m:
        return m.group(1)
    m = re.search(r"([\w-]+\.test\.tsx)", t)
    if m:
        return m.group(1)
    if "electron-builder" in t or "Response code 500" in t:
        return "electron-builder download HTTP 500"
    if "ghcr.io" in t:
        return "ghcr.io pull timeout"
    if "CLR" in t or "setup-bun" in t:
        return "Windows runner: setup-bun crashed (Internal CLR error)"
    return t[:80]


print("Status of each source on main (fixed or not) is in `evidence/intermittent-tests.md`; "
      "the next section uses it.\n")

src = collections.defaultdict(set)
jobs_of = collections.defaultdict(set)
for run, pr, job, klass, t, step in rows:
    if klass in ("intermittent", "infrastructure"):
        k = source(t, job)
        src[k].add(run)
        jobs_of[k].add(job)
table(["source", "runs", "jobs", "run ids"])
for k, rs in sorted(src.items(), key=lambda kv: (-len(kv[1]), kv[0])):
    row(k, len(rs), "; ".join(sorted(jobs_of[k])), ", ".join(sorted(rs)))

print("\n### The rate once the fixes on main are counted\n")
print("From `evidence/intermittent-tests.md`: run ids listed under a `not fixed` source. A run "
      "counts as still exposed when it failed only on intermittent or infrastructure jobs and "
      "at least one of them is a not-fixed source. Denominator: runs that passed or failed "
      "with a class other than `entry ahead` (as in `replay.py`).\n")
notfixed = set()
for line in open(f"{sys.argv[2]}/intermittent-tests.md"):
    cells = [c.strip() for c in line.strip().strip("|").split(" | ")]
    if len(cells) >= 6 and cells[5].startswith("not fixed"):
        notfixed |= set(re.findall(r"\b\d{11}\b", cells[2]))
flaky_set = {"intermittent", "infrastructure", "not established"}
seen = [r for r in runs if r["conclusion"] == "success" or (
    r["run_id"] in cls and mqdata.run_class(set(cls[r["run_id"]].values())) != "entry ahead")]
flaky = [r for r in seen if r["run_id"] in cls and set(cls[r["run_id"]].values()) <= flaky_set]
still = [r for r in flaky if r["run_id"] in notfixed]
print(f"- intermittent-only runs: {len(flaky)}/{len(seen)} = {len(flaky) / len(seen):.3f}")
print(f"- of those, with a not-fixed source: {len(still)}/{len(seen)} = {len(still) / len(seen):.3f} "
      f"(runs {', '.join(r['run_id'] for r in still)})")
print(f"- run ids under not-fixed sources in the table: {len(notfixed)}")
