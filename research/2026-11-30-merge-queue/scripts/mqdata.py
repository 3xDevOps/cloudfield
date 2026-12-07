"""Shared loaders for the candidate scripts: runs, jobs, stints, failure classes.

Imported by the scripts in this directory; reads only data/ and evidence/.
"""
import collections
import csv
import glob
import math
import re
import statistics
from datetime import datetime, timezone

CUT = datetime(2026, 11, 29, 22, 9, tzinfo=timezone.utc)
SINCE = datetime(2026, 11, 27, tzinfo=timezone.utc)
READY_JOBS = ("suite / integration", "suite / dashboard-e2e")


def ts(s):
    return datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc) if s else None


def mins(a, b):
    return (b - a).total_seconds() / 60


def p90(xs):
    xs = sorted(xs)
    return xs[math.ceil(0.9 * len(xs)) - 1] if xs else float("nan")


def stats(xs):
    xs = sorted(xs)
    if not xs:
        return "n=0"
    return (f"n={len(xs)} median {statistics.median(xs):.1f} p90 {p90(xs):.1f} "
            f"max {xs[-1]:.1f} total {sum(xs):.0f}")


def row(*cells):
    print("| " + " | ".join(str(c) for c in cells) + " |")


def table(head):
    row(*head)
    row(*["---"] * len(head))


def load(d):
    runs = list(csv.DictReader(open(f"{d}/runs.csv")))
    jobs = collections.defaultdict(list)
    for j in csv.DictReader(open(f"{d}/jobs.csv")):
        if j["conclusion"] != "skipped":
            jobs[j["run_id"]].append(j)
    events = collections.defaultdict(list)
    for e in csv.DictReader(open(f"{d}/events.csv")):
        events[e["pr"]].append((ts(e["at"]), e["event"], e["reason"]))
    for evs in events.values():
        evs.sort()
    prs = {p["pr"]: p for p in csv.DictReader(open(f"{d}/prs.csv"))}
    for r in runs:
        r["created"] = ts(r["created_at"])
        r["jobs"] = jobs[r["run_id"]]
        done = [j for j in r["jobs"] if j["completed_at"]]
        r["end"] = max((ts(j["completed_at"]) for j in done), default=None)
        cancelled = [ts(j["completed_at"]) for j in done if j["conclusion"] == "cancelled"]
        r["stop"] = min(cancelled) if cancelled else r["end"]
        r["failed_jobs"] = sorted(j["name"] for j in r["jobs"]
                                  if j["conclusion"] == "failure" and j["name"] != "CI gate")
    runs.sort(key=lambda r: r["created"])
    by_pr = collections.defaultdict(list)
    for r in runs:
        by_pr[r["pr"]].append(r)
    stints = []
    for pr, evs in events.items():
        added = None
        for at, ev, reason in evs:
            if ev == "AddedToMergeQueueEvent":
                added = at
            elif ev == "RemovedFromMergeQueueEvent" and added:
                rs = [r for r in by_pr[pr] if added <= r["created"] <= at]
                stints.append(dict(pr=pr, added=added, removed=at, reason=reason, runs=rs))
                added = None
        if added:
            rs = [r for r in by_pr[pr] if added <= r["created"]]
            stints.append(dict(pr=pr, added=added, removed=None, reason="open", runs=rs))
    stints.sort(key=lambda s: s["added"])
    return runs, by_pr, events, prs, stints


# Rows whose class cell or evidence gives different classes to different jobs
# of the same run, transcribed from the failure tables (job -> class).
OVERRIDES = {
    "46035370190": {"build-and-test": "infrastructure",
                    "suite / windows-install / install (powershell, Node on PATH, desktop zip)": "intermittent"},
    "46056298033": {"lint": "entry ahead", "suite / kvm / make test-kvm": "entry ahead",
                    "build-and-test": "intermittent"},
    "46057334207": {"lint": "entry ahead", "suite / kvm / make test-kvm": "entry ahead",
                    "suite / integration (server-flows, scheduler, rest, agents, smoke)": "intermittent",
                    "suite / windows": "intermittent"},
    "46089838588": {"suite / integration (server-flows, scheduler, rest, agents, smoke)": "intermittent"},
    "46090769409": {"suite / windows-install / update (amd64, running aether.exe and desktop)": "intermittent"},
    "46106535359": {"suite / windows-install / update (arm64, running aether.exe and desktop)": "infrastructure"},
    "46170394675": {"dashboard": "intermittent"},
    "46023657853": {"build-and-test": "entry ahead",
                    "suite / windows-install / install (powershell, Node on PATH, desktop zip)": "intermittent"},
    "46093332671": {"lint": "entry ahead", "build-and-test": "intermittent"},
}
CLASSES = ("own change", "entry ahead", "not established", "infrastructure", "intermittent")


def failure_rows(evidence):
    """(run_id, pr, job, class, test cell, step cell) from evidence/failures-*.md."""
    out = []
    for path in sorted(glob.glob(f"{evidence}/failures-*.md")):
        for line in open(path):
            cells = [c.strip() for c in line.strip().strip("|").split(" | ")]
            if len(cells) < 8 or not re.fullmatch(r"\d{11}", cells[0]):
                continue
            run, pr, _, jobcell, stepcell, test, klass = cells[:7]
            names = [re.sub(r"\s*\(run cancelled after this job failed\)", "", n).strip()
                     for n in jobcell.split(";")]
            steps = [s.strip() for s in stepcell.split(";")]
            base = next((c for c in CLASSES if klass.startswith(c)), "not established")
            for i, n in enumerate(names):
                if n == "same job":
                    continue
                c = OVERRIDES.get(run, {}).get(n, base)
                out.append((run, pr, n, c, test, steps[i] if i < len(steps) else steps[-1]))
    seen, uniq = set(), []
    for r in out:
        if (r[0], r[2]) not in seen:
            seen.add((r[0], r[2]))
            uniq.append(r)
    return uniq


def run_class(classes):
    """The class that decides a run: the first of CLASSES any of its jobs has."""
    return next(c for c in CLASSES if c in classes)
