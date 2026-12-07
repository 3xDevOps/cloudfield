#!/usr/bin/env python3
"""Count the merge queue's time from the CSVs fetch.py wrote.

Usage: analyze.py <data-dir> > evidence/timings.md

Every number is derived from runs.csv, jobs.csv, events.csv and prs.csv.
Minutes throughout. p90 is nearest rank: sorted[ceil(0.9 n) - 1].
"""
import collections
import csv
import math
import statistics
import sys
from datetime import datetime, timedelta, timezone

CUT = datetime(2026, 11, 29, 22, 9, tzinfo=timezone.utc)
SINCE = datetime(2026, 11, 27, tzinfo=timezone.utc)
READY_JOBS = ("suite / integration", "suite / dashboard-e2e")


def ts(s):
    return datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc) if s else None


def mins(a, b):
    return (b - a).total_seconds() / 60


def stats(xs):
    xs = sorted(xs)
    if not xs:
        return "n=0"
    p90 = xs[math.ceil(0.9 * len(xs)) - 1]
    return f"n={len(xs)} median {statistics.median(xs):.1f} p90 {p90:.1f} max {xs[-1]:.1f}"


def row(*cells):
    print("| " + " | ".join(str(c) for c in cells) + " |")


def table(head):
    row(*head)
    row(*["---"] * len(head))


def period(t):
    return "before" if t < CUT else "after"


def main():
    d = sys.argv[1]
    runs = list(csv.DictReader(open(f"{d}/runs.csv")))
    jobs = collections.defaultdict(list)
    for j in csv.DictReader(open(f"{d}/jobs.csv")):
        if j["conclusion"] != "skipped":
            jobs[j["run_id"]].append(j)
    events = collections.defaultdict(list)
    for e in csv.DictReader(open(f"{d}/events.csv")):
        events[e["pr"]].append((ts(e["at"]), e["event"], e["reason"]))
    prs = {p["pr"]: p for p in csv.DictReader(open(f"{d}/prs.csv"))}

    for r in runs:
        r["created"] = ts(r["created_at"])
        js = [j for j in jobs[r["run_id"]] if j["completed_at"]]
        r["end"] = max((ts(j["completed_at"]) for j in js), default=None)
        r["jobs"] = js
    by_pr = collections.defaultdict(list)
    for r in runs:
        by_pr[r["pr"]].append(r)

    stints = []
    for pr, evs in events.items():
        evs.sort()
        added = None
        for at, ev, reason in evs:
            if ev == "AddedToMergeQueueEvent":
                added = at
            elif ev == "RemovedFromMergeQueueEvent" and added:
                rs = [r for r in by_pr[pr] if added <= r["created"] <= at]
                stints.append(dict(pr=pr, added=added, removed=at, reason=reason, runs=rs))
                added = None
    stints.sort(key=lambda s: s["added"])
    last = max(r["created"] for r in runs)

    print("# Timings of the merge queue, 2026-11-27 to 2026-11-30\n")
    print(f"Written by `scripts/analyze.py` from `data/`. Runs created "
          f"{min(r['created'] for r in runs):%Y-%m-%dT%H:%MZ} to {last:%Y-%m-%dT%H:%MZ}. "
          f"`before` and `after` split at {CUT:%Y-%m-%dT%H:%MZ}, when the queue began to drop "
          "a failed entry alone. Minutes; p90 is nearest rank.\n")

    print("## 1. Runs\n")
    print("`a job failed`: runs with at least one failed job other than `CI gate`, "
          "whatever the run's conclusion; a run cancelled after a job failed counts here.\n")
    table(["period", "runs", "success", "failure", "cancelled", "of those, a job had failed",
           "in progress", "a job failed, of finished runs"])
    for p in ("before", "after"):
        mine = [r for r in runs if period(r["created"]) == p]
        c = collections.Counter(r["conclusion"] or "in progress" for r in mine)
        hid = sum(1 for r in mine if r["conclusion"] == "cancelled" and any(
            j["conclusion"] == "failure" and j["name"] != "CI gate" for j in r["jobs"]))
        fin = c["success"] + c["failure"] + c["cancelled"]
        row(p, len(mine), c["success"], c["failure"], c["cancelled"], hid, c["in progress"],
            f"{c['failure'] + hid} of {fin} ({100 * (c['failure'] + hid) / fin:.0f}%)" if fin else "-")

    print("\n## 2. Length of a successful run and the job that ends it\n")
    print("Length: run `created_at` to the latest job `completed_at` (the `CI gate` job "
          "excluded from 'ends it'). `without ready jobs`: the same run if the two "
          "integration jobs and the two dashboard end-to-end shards, which #1342 now runs "
          "when a pull request is marked ready, were not in the queue run. `without suite`: "
          "if no `suite / ...` job were.\n")
    for p in ("before", "after"):
        ok = [r for r in runs if r["conclusion"] == "success" and period(r["created"]) == p]
        full, noready, nosuite, enders = [], [], [], collections.Counter()
        for r in ok:
            real = [j for j in r["jobs"] if j["name"] != "CI gate"]
            full.append(mins(r["created"], r["end"]))
            ender = max(real, key=lambda j: j["completed_at"])
            enders[ender["name"]] += 1
            nr = [j for j in real if not j["name"].startswith(READY_JOBS)]
            ns = [j for j in real if not j["name"].startswith("suite /")]
            noready.append(mins(r["created"], max(ts(j["completed_at"]) for j in nr)))
            nosuite.append(mins(r["created"], max(ts(j["completed_at"]) for j in ns)))
        print(f"- {p}: length {stats(full)}; without ready jobs {stats(noready)}; "
              f"without suite {stats(nosuite)}")
        print(f"  - last job to finish: " + ", ".join(f"{k} {v}" for k, v in enders.most_common()))
    print()
    table(["job", "period", "ran (success)", "runtime", "wait for a runner"])
    names = sorted({j["name"] for r in runs for j in r["jobs"]})
    for name in names:
        for p in ("before", "after"):
            js = [j for r in runs if period(r["created"]) == p for j in r["jobs"]
                  if j["name"] == name and j["conclusion"] == "success" and j["started_at"]]
            if js:
                row(name, p, len(js),
                    stats([mins(ts(j["started_at"]), ts(j["completed_at"])) for j in js]),
                    stats([mins(ts(j["created_at"]), ts(j["started_at"])) for j in js]))

    print("\n## 3. Waiting for a runner, by hour\n")
    print("Per job that started (success or failure, `CI gate` and `changes` excluded): "
          "`started_at - created_at`. A job is created when its `needs` are met, so this "
          "is time with no runner. Hours with a p90 of 2 minutes or more are listed; the "
          "others had less.\n")
    hours = collections.defaultdict(list)
    for r in runs:
        for j in r["jobs"]:
            if j["conclusion"] in ("success", "failure") and j["started_at"] \
                    and j["name"] not in ("CI gate", "changes"):
                c = ts(j["created_at"])
                hours[c.replace(minute=0, second=0)].append((mins(c, ts(j["started_at"])), j["name"]))
    table(["hour (UTC)", "jobs", "wait", "longest-waiting job"])
    for h in sorted(hours):
        ws = sorted(hours[h])
        if ws[math.ceil(0.9 * len(ws)) - 1][0] >= 2:
            row(f"{h:%m-%d %H}:00", len(ws), stats([w for w, _ in ws]), ws[-1][1])
    allw = collections.defaultdict(list)
    for h, ws in hours.items():
        allw[period(h)] += [w for w, _ in ws]
    print()
    for p in ("before", "after"):
        print(f"- all jobs, {p}: {stats(allw[p])}")
    print("\nPer run, the longest wait any of its jobs had (success and failure runs):\n")
    for p in ("before", "after"):
        xs = [max(mins(ts(j["created_at"]), ts(j["started_at"])) for j in r["jobs"] if j["started_at"])
              for r in runs if r["conclusion"] in ("success", "failure") and period(r["created"]) == p]
        print(f"- {p}: {stats(xs)}")

    print("\n## 4. A merged pull request, ready to merged\n")
    print("Pull requests merged in the window. `before`: merged before the split. "
          "`after`: first queued after it. `straddle`: queued before, merged after. "
          "ready = the last ready event at or before the first queueing (creation when "
          "never a draft).\n")
    rows = []
    for pr, p in prs.items():
        merged = ts(p["merged_at"])
        mine = [s for s in stints if s["pr"] == pr]
        if not merged or merged < SINCE or not mine or mine[-1]["reason"] != "merged":
            continue
        first, final = mine[0], mine[-1]
        readies = [at for at, ev, _ in events[pr]
                   if ev == "ReadyForReviewEvent" and at <= first["added"]]
        ready = max(readies) if readies else ts(p["created_at"])
        good = [r for r in final["runs"] if r["conclusion"] == "success"]
        m = dict(pr=pr, merged=merged, stints=len(mine),
                 reasons=",".join(s["reason"] for s in mine[:-1]),
                 group="before" if merged < CUT else "after" if first["added"] >= CUT else "straddle",
                 ready_to_queue=mins(ready, first["added"]),
                 queue_total=mins(first["added"], merged),
                 lost_in=sum(mins(s["added"], s["removed"]) for s in mine[:-1]),
                 lost_out=sum(mins(a["removed"], b["added"]) for a, b in zip(mine, mine[1:])),
                 final=mins(final["added"], merged),
                 runs_all=sum(len(s["runs"]) for s in mine),
                 runs_final=len(final["runs"]))
        if final["runs"]:
            m["to_first_run"] = mins(final["added"], final["runs"][0]["created"])
        if good and good[-1]["end"]:
            g = good[-1]
            m["repeats"] = mins(final["runs"][0]["created"], g["created"])
            m["run_len"] = mins(g["created"], g["end"])
            m["after_run"] = mins(g["end"], merged)
        rows.append(m)
    cols = [("ready_to_queue", "ready to first queued"),
            ("queue_total", "first queued to merged"),
            ("lost_in", "in the queue in stints that ended in removal"),
            ("lost_out", "out of the queue between stints"),
            ("final", "last queueing to merged"),
            ("to_first_run", "last queueing to its first run created"),
            ("repeats", "first run created to the passing run created (repeats)"),
            ("run_len", "the passing run"),
            ("after_run", "passing run finished to merged"),
            ("runs_all", "queue runs per pull request (count)"),
            ("runs_final", "queue runs in the last stint (count)"),
            ("stints", "times queued (count)")]
    table(["part", "before", "straddle", "after"])
    for key, label in cols:
        row(label, *[stats([m[key] for m in rows if m["group"] == g and key in m])
                     for g in ("before", "straddle", "after")])
    print()
    for g in ("before", "straddle", "after"):
        ms = [m for m in rows if m["group"] == g]
        again = [m for m in ms if m["stints"] > 1]
        rep = [m for m in ms if m["runs_final"] > 1]
        print(f"- {g}: {len(ms)} merged; {len(again)} queued more than once; "
              f"{len(rep)} with more than one run in the last stint; sum of minutes: "
              f"queue {sum(m['queue_total'] for m in ms):.0f}, of which stints that ended in "
              f"removal {sum(m['lost_in'] for m in ms):.0f}, out of the queue "
              f"{sum(m['lost_out'] for m in ms):.0f}, repeats in the last stint "
              f"{sum(m.get('repeats', 0) for m in ms):.0f}, waiting for the first run "
              f"{sum(m.get('to_first_run', 0) for m in ms):.0f}, the passing run "
              f"{sum(m.get('run_len', 0) for m in ms):.0f}, after it "
              f"{sum(m.get('after_run', 0) for m in ms):.0f}")

    print("\n## 5. Leaving the queue without merging\n")
    table(["period (by removal)", "reason", "removals", "minutes in the queue before removal",
           "runs in the stint", "queued again", "minutes until queued again"])
    out = [s for s in stints if s["reason"] != "merged"]
    for p in ("before", "after"):
        for reason in sorted({s["reason"] for s in out}):
            ss = [s for s in out if s["reason"] == reason and period(s["removed"]) == p]
            if not ss:
                continue
            back = []
            for s in ss:
                nxt = [t for t in stints if t["pr"] == s["pr"] and t["added"] > s["removed"]]
                if nxt:
                    back.append(mins(s["removed"], nxt[0]["added"]))
            row(p, reason, len(ss), stats([mins(s["added"], s["removed"]) for s in ss]),
                stats([len(s["runs"]) for s in ss]), len(back), stats(back))
    print("\nWhat the last run of the stint had concluded when a `manual` removal happened "
          "(a person or an agent dequeued it):\n")
    c = collections.Counter()
    for s in out:
        if s["reason"] == "manual":
            done = [r for r in s["runs"] if r["end"] and r["end"] <= s["removed"] + timedelta(minutes=1)]
            c[(period(s["removed"]), (done[-1]["conclusion"] if done else "no finished run"))] += 1
    for k, v in sorted(c.items()):
        print(f"- {k[0]}, {k[1]}: {v}")
    print("\nPull requests removed twice or more (any reason but merged):\n")
    table(["PR", "removals", "reasons in order", "first queued", "merged or last event"])
    multi = collections.defaultdict(list)
    for s in out:
        multi[s["pr"]].append(s)
    for pr, ss in sorted(multi.items(), key=lambda kv: -len(kv[1])):
        if len(ss) >= 2:
            mine = [s for s in stints if s["pr"] == pr]
            row(f"#{pr}", len(ss), ", ".join(s["reason"] for s in ss),
                f"{mine[0]['added']:%m-%d %H:%M}",
                f"{mine[-1]['removed']:%m-%d %H:%M} ({mine[-1]['reason']})")

    print("\n## 6. Runs that did not pass: what ended each\n")
    print("GitHub does not stop the run of a group the queue discarded; the `changes` job "
          "of the next queue run cancels it (`scripts/ci-reap-queue-runs.sh`). So a "
          "cancelled run is one whose group was discarded, and the moment its first job "
          "was cancelled is later than the cause. Cause: the last removal other than a "
          "merge in the 15 minutes before that moment. `own removal`: this entry left the "
          "queue. `entry ahead`: another entry left, so the groups behind it were rebuilt. "
          "`a job had failed`: the run already had a failed job when it was cancelled, so "
          "its conclusion `cancelled` hides a failure.\n")
    removed = [(s["removed"], s["pr"], s["reason"]) for s in out]
    by_head = {r["head_sha"]: r for r in runs}
    cc = collections.Counter()
    lines = []
    for r in runs:
        if r["conclusion"] != "cancelled":
            continue
        cut = min((ts(j["completed_at"]) for j in r["jobs"] if j["conclusion"] == "cancelled"),
                  default=r["end"] or ts(r["updated_at"]))
        near = sorted((at, pr, why) for at, pr, why in removed
                      if timedelta(minutes=-1) <= cut - at <= timedelta(minutes=15))
        own = [x for x in near if x[1] == r["pr"]]
        if own:
            cause = f"own removal ({own[-1][2]})"
        elif near:
            cause = f"entry ahead removed (#{near[-1][1]}, {near[-1][2]})"
        else:
            cause = "not established"
        failed = [j["name"] for j in r["jobs"] if j["conclusion"] == "failure" and j["name"] != "CI gate"]
        cc[(period(r["created"]), cause.split(" (")[0] + (" (" + cause.split(", ")[-1] if "ahead" in cause else
                                                           " (" + cause.split(" (")[-1] if "(" in cause else ""),
            "yes" if failed else "no")] += 1
        a = by_head.get(r["base_sha"])
        lines.append((r["run_id"], f"#{r['pr']}", f"{r['created']:%m-%d %H:%M}", f"{cut:%m-%d %H:%M}",
                      f"{mins(r['created'], cut):.0f}",
                      f"#{a['pr']} run {a['run_id']}" if a else "main", cause, ", ".join(failed) or "-"))
    table(["period", "cancelled runs ended by", "a job had failed", "runs"])
    for k, v in sorted(cc.items()):
        row(k[0], k[1], k[2], v)
    print()
    table(["run id", "PR", "created", "first job cancelled", "minutes run", "built on", "cause",
           "jobs that had failed"])
    for line in lines:
        row(*line)
    print("\nFor a failed run: what happened to the entry next.\n")
    fc = collections.Counter()
    for r in runs:
        if r["conclusion"] != "failure":
            continue
        s = [s for s in stints if s["pr"] == r["pr"] and s["added"] <= r["created"] <= s["removed"]]
        if not s:
            what = "still queued at the end of the window"
        else:
            s = s[0]
            later = [x for x in s["runs"] if x["created"] > r["created"]]
            if later:
                what = "rebuilt in the same stint"
            else:
                what = f"left the queue ({s['reason']})"
        fc[(period(r["created"]), what)] += 1
    table(["period", "after a failed run the entry", "runs"])
    for k, v in sorted(fc.items()):
        row(k[0], k[1], v)

    print("\n## 7. How deep the queue was\n")
    print("Entries in the queue (added and not yet removed), time-weighted over each "
          "period, and runs in progress (created and not yet ended).\n")
    for p, lo, hi in (("before", SINCE, CUT), ("after", CUT, last)):
        marks = []
        for s in stints:
            a, b = max(s["added"], lo), min(s["removed"], hi)
            if a < b:
                marks += [(a, 1), (b, -1)]
        marks.sort()
        depth, prev, held = 0, lo, collections.Counter()
        for at, step in marks:
            held[depth] += mins(prev, at)
            depth, prev = depth + step, at
        held[depth] += mins(prev, hi)
        total = sum(held.values())
        over = lambda n: 100 * sum(v for k, v in held.items() if k > n) / total
        print(f"- {p} ({total / 60:.1f} h): empty {100 * held[0] / total:.0f}% of the time; "
              f"more than 2 entries {over(2):.0f}%; more than 5 {over(5):.0f}%; "
              f"more than 10 {over(10):.0f}%; deepest {max(held)}")


if __name__ == "__main__":
    main()
