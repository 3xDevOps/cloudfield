#!/usr/bin/env python3
"""Replay the window's queue under other max_entries_to_build settings.

Usage: replay.py <data-dir> <evidence-dir> > /tmp/replay.md

Model (every assumption is printed with the results):
- Entries are the real queue stints, arriving at their real AddedToMergeQueue
  times, in arrival order. One entry per group, as in runs.csv.
- An entry's builds use, in order, the real outcomes of its own runs in that
  stint: success, or failure with its class from evidence/failures-*.md.
  Cancelled runs and failures caused only by an entry ahead are dropped (the
  replay makes its own). A run's length is created_at to its last job's end.
  When the real outcomes run out, a build passes with the entry's last real
  passing length, else the window median.
- ALLGREEN: a failed build removes its entry; every entry behind it is
  rebuilt. An entry merges when it and every entry ahead have passed.
  HEADGREEN (validation only): a failed entry stays and merges when an entry
  behind it passes; at the head with nothing behind built, it leaves.
- Stints that ended in a manual or failed_checks removal leave at their real
  removal time unless a failed build removes them earlier; their builds never
  merge. merge_conflict stints are left out: they never got a run.
- An entry that a failure removed but that merged in reality is queued again,
  at the back, R minutes later (R is a parameter).
- Run lengths do not depend on how many runs are in flight (no runner limit).
- A discarded run stops when its group is discarded.
"""
import collections
import heapq
import random
import re
import statistics
import sys

import mqdata
from mqdata import mins, p90, row, table

JOBS_PER_RUN = 19


def build_entries(runs, stints, classes):
    passing = [mins(r["created"], r["end"]) for r in runs if r["conclusion"] == "success"]
    default_len = statistics.median(passing)
    entries = []
    for s in stints:
        if s["reason"] == "merge_conflict":
            continue
        outs = []
        for r in s["runs"]:
            if r["conclusion"] == "success" and r["end"]:
                outs.append(("pass", mins(r["created"], r["end"]), r["run_id"]))
            elif r["failed_jobs"] and r["run_id"] in classes:
                cs = set(classes[r["run_id"]].values())
                if cs <= {"entry ahead"}:
                    continue
                end = r["end"] or r["stop"]
                kind = "own" if "own change" in cs else "flaky"
                outs.append((kind, mins(r["created"], end), r["run_id"]))
        good = [o for o in outs if o[0] == "pass"]
        entries.append(dict(pr=s["pr"], added=s["added"], removed=s["removed"],
                            reason=s["reason"], outs=outs,
                            pass_len=good[-1][1] if good else default_len,
                            pass_rid=good[-1][2] if good else None,
                            merges=s["reason"] in ("merged", "open")))
    return entries, default_len


def simulate(entries, build, mode="allgreen", requeue=0.0, flaky_rate=None, seed=0,
             shave=None, pool=None):
    """Returns per-PR merge times and counters. Times are minutes from t0.

    pool: None for no runner limit; else k runs in flight progress at
    min(1, pool / k) of their real speed (processor sharing).
    """
    rng = random.Random(seed)
    t0 = min(e["added"] for e in entries)
    ev = []  # (time, seq, kind, payload)
    seq = 0

    def push(t, kind, payload):
        nonlocal seq
        seq += 1
        heapq.heappush(ev, (t, seq, kind, payload))

    items = []
    for i, e in enumerate(entries):
        it = dict(e=e, idx=0, run=None, passed=False, failed=False, gone=False, id=i,
                  first_start=None, arrived=mins(t0, e["added"]))
        items.append(it)
        push(it["arrived"], "arrive", it)
        if not e["merges"] and e["removed"]:
            push(mins(t0, e["removed"]), "exo", it)

    queue, merged_at, first_wait = [], {}, []
    started = wasted = 0
    wasted_min = run_min = 0.0
    inflight, peak, held = 0, 0, collections.Counter()
    failures = collections.Counter()
    last_t = 0.0
    epoch = 0

    def outcome(it):
        e = it["e"]
        if it["idx"] < len(e["outs"]):
            kind, length, rid = e["outs"][it["idx"]]
        else:
            kind, length, rid = "pass", e["pass_len"], e["pass_rid"]
        if flaky_rate is not None and kind != "own":
            if kind != "pass":
                length, rid = e["pass_len"], e["pass_rid"]
            kind = "flaky" if rng.random() < flaky_rate else "pass"
        if shave and kind == "pass" and rid in shave:
            length -= shave[rid]
        if not e["merges"] and kind == "pass":
            kind = "hold"
        return kind, length

    def active():
        return [x for x in queue if x["run"] and x["run"]["kind"] != "hold"]

    def rate():
        k = len(active())
        return 1.0 if pool is None or k <= pool else pool / k

    def advance(t, r):
        for x in active():
            x["run"]["rem"] -= (t - x["run"]["last"]) * r
            x["run"]["last"] = t

    def schedule(t, r, all_runs):
        nonlocal epoch
        for x in active():
            if all_runs or x["run"]["new"]:
                epoch += 1
                x["run"]["epoch"], x["run"]["new"] = epoch, False
                push(t + max(x["run"]["rem"], 0) / r, "done", (x, epoch))

    def stop_run(it, t, discarded):
        nonlocal inflight, wasted, wasted_min, run_min
        if it["run"]:
            used = it["run"]["work"] - it["run"]["rem"] if it["run"]["kind"] != "hold" \
                else t - it["run"]["start"]
            run_min += used
            if discarded:
                wasted += 1
                wasted_min += used
            inflight -= 1
            it["run"] = None

    def rebuild_behind(pos, t):
        for it in queue[pos:]:
            if it["run"] or it["passed"] or it["failed"]:
                stop_run(it, t, True)
                it["passed"] = it["failed"] = False

    def start_runs(t):
        nonlocal started, inflight, peak, epoch
        for it in queue[:build]:
            if it["run"] is None and not it["passed"] and not it["failed"]:
                kind, length = outcome(it)
                epoch += 1
                it["run"] = dict(start=t, kind=kind, epoch=epoch, rem=length, work=length, last=t,
                                 new=True)
                started += 1
                inflight += 1
                peak = max(peak, inflight)
                if it["first_start"] is None:
                    it["first_start"] = t
                    if it["e"]["merges"]:
                        first_wait.append(t - it["arrived"])

    def merge_ready(t):
        while queue:
            if mode == "allgreen":
                if not queue[0]["passed"]:
                    return
                n = 0
                while n < len(queue) and n < 5 and queue[n]["passed"]:
                    n += 1
                k = n
            else:
                k = None
                for i, it in enumerate(queue[:build]):
                    if it["passed"] and all(x["passed"] or x["failed"] for x in queue[:i]):
                        k = i + 1
                if k is None:
                    head = queue[0]
                    window = queue[:build]
                    if head["failed"] and all(x["failed"] or x["passed"] for x in window) \
                            and (len(window) == build or len(queue) == len(window)):
                        queue.pop(0)
                        head["gone"] = True
                        rebuild_behind(0, t)
                        continue
                    return
            for it in queue[:k]:
                if it["run"]:
                    stop_run(it, t, False)
                it["gone"] = True
                if it["e"]["merges"]:
                    merged_at[it["e"]["pr"]] = t
            del queue[:k]

    while ev:
        t, _, kind, it = heapq.heappop(ev)
        held[min(inflight, 9)] += t - last_t
        last_t = t
        r_before = rate()
        advance(t, r_before)
        if kind == "arrive":
            if not it["gone"]:
                queue.append(it)
        elif kind == "exo":
            if it in queue:
                pos = queue.index(it)
                stop_run(it, t, True)
                queue.pop(pos)
                it["gone"] = True
                rebuild_behind(pos, t)
            else:
                it["gone"] = True
        elif kind == "done":
            it, ep = it
            if it["run"] is None or it["run"]["epoch"] != ep or it["gone"]:
                continue
            res = it["run"]["kind"]
            stop_run(it, t, False)
            it["idx"] += 1
            failures[res] += 1
            if res == "pass":
                it["passed"] = True
            elif mode == "allgreen":
                pos = queue.index(it)
                queue.pop(pos)
                it["gone"] = True
                rebuild_behind(pos, t)
                if it["e"]["merges"]:
                    again = dict(it, run=None, passed=False, failed=False, gone=False,
                                 arrived=t + requeue, first_start=None)
                    again["e"] = it["e"]
                    push(t + requeue, "arrive", again)
            else:
                it["failed"] = True
        merge_ready(t)
        start_runs(t)
        r_after = rate()
        schedule(t, r_after, r_after != r_before)
    return dict(t0=t0, merged_at=merged_at, first_wait=first_wait, started=started,
                wasted=wasted, wasted_min=wasted_min, run_min=run_min, peak=peak, held=held,
                failures=failures)


FIRST = {}


def per_pr(entries, res):
    """Minutes from a merged PR's first queueing (any stint) to its replayed merge."""
    first = FIRST or {e["pr"]: e["added"] for e in reversed(entries)}
    out = {}
    for pr, t in res["merged_at"].items():
        out[pr] = t - mins(res["t0"], first[pr])
    return out


def summary(xs):
    xs = list(xs)
    return statistics.median(xs), p90(xs), sum(xs)


def fmt(xs):
    return [f"{v:.0f}" for v in xs]


def setup(d, evd):
    runs, by_pr, events, prs, stints = mqdata.load(d)
    classes = collections.defaultdict(dict)
    for run, pr, job, klass, _, _ in mqdata.failure_rows(evd):
        classes[run][job] = klass
    entries, default_len = build_entries(runs, stints, classes)
    stints = [s for s in stints if s["removed"] is None or s["removed"] >= mqdata.SINCE]
    entries = [e for e in entries if e["removed"] is None or e["removed"] >= mqdata.SINCE]
    for s in stints:
        FIRST.setdefault(s["pr"], s["added"])
    flaky_set = {"intermittent", "infrastructure", "not established"}
    seen = [r for r in runs if r["conclusion"] == "success" or (
        r["run_id"] in classes and mqdata.run_class(set(classes[r["run_id"]].values())) != "entry ahead")]
    flaky = [r for r in seen if r["run_id"] in classes and set(classes[r["run_id"]].values()) <= flaky_set]
    sums = [sum(mins(mqdata.ts(j["started_at"]), mqdata.ts(j["completed_at"]))
                for j in r["jobs"] if j["started_at"] and j["completed_at"])
            for r in runs if r["conclusion"] == "success"]
    run_len = statistics.median(mins(r["created"], r["end"]) for r in runs if r["conclusion"] == "success")
    real = {}
    for pr in prs:
        mine = [s for s in stints if s["pr"] == pr]
        if mine and mine[-1]["reason"] == "merged":
            real[pr] = mins(mine[0]["added"], mine[-1]["removed"])
    notfixed = set()
    for line in open(f"{evd}/intermittent-tests.md"):
        cells = [c.strip() for c in line.strip().strip("|").split(" | ")]
        if len(cells) >= 6 and cells[5].startswith("not fixed"):
            notfixed |= set(re.findall(r"\b\d{11}\b", cells[2]))
    still = [r for r in flaky if r["run_id"] in notfixed]
    return dict(runs=runs, prs=prs, stints=stints, classes=classes, entries=entries, seen=seen,
                flaky=flaky, rate=len(flaky) / len(seen), rate_left=len(still) / len(seen), job_min=statistics.median(sums),
                run_len=run_len, scale=statistics.median(sums) / run_len, real=real)


def main():
    S = setup(sys.argv[1], sys.argv[2])
    entries, runs, rate, scale = S["entries"], S["runs"], S["rate"], S["scale"]
    by_day = collections.defaultdict(lambda: [0, 0])
    for r in S["seen"]:
        by_day[f"{r['created']:%m-%d}"][1] += 1
    for r in S["flaky"]:
        by_day[f"{r['created']:%m-%d}"][0] += 1
    fail_len = [mins(r["created"], r["end"]) for r in runs if r["conclusion"] == "failure" and r["end"]]
    trace_flaky = sum(1 for e in entries if e["merges"] for o in e["outs"] if o[0] == "flaky")

    print("## Replay\n")
    print("Written by `scripts/replay.py`. Model:\n")
    print(__doc__.split("results):")[1].split('"""')[0].strip())
    print()
    print(f"- Entries replayed: {len(entries)} stints ({sum(e['merges'] for e in entries)} that merged "
          f"or were still queued at the end); merge_conflict stints left out. Real intermittent "
          f"failures in the outcomes of stints that merged: {trace_flaky}.")
    print(f"- Intermittent rate per run: runs whose failed jobs are all intermittent, "
          f"infrastructure or not established, of the {len(S['seen'])} runs that passed or failed "
          f"with a class other than `entry ahead`: {len(S['flaky'])}/{len(S['seen'])} = {rate:.3f}. "
          "By day: " + ", ".join(f"{k} {a}/{b} ({a / b:.2f})" for k, (a, b) in sorted(by_day.items()))
          + ". Cancelled runs with a failed job count by their class (failure tables, "
          "`failures-cancelled-runs.md` included).")
    print(f"- Passing run length median {S['run_len']:.1f} min; failed run length (to its last job) "
          f"median {statistics.median(fail_len):.1f} min, n={len(fail_len)}.")
    print(f"- Job-minutes of a passing run (sum of its jobs' run times) median {S['job_min']:.0f}; "
          f"runner-minutes below = run-minutes x {S['job_min']:.0f} / {S['run_len']:.1f}.")
    print()

    print("### Validation: the model at today's setting against what happened\n")
    print("Merged pull requests, first queued to merged, minutes. HEADGREEN was the rule "
          "for all but the last 4.3 h, so the HEADGREEN replay is the one to compare. R = 26.\n")
    table(["source", "merged", "median", "p90", "total", "intermittent failures replayed"])
    row("real", len(S["real"]), *fmt(summary(S["real"].values())), "-")
    res_mode = {}
    for mode in ("headgreen", "allgreen"):
        res = simulate(entries, 2, mode, requeue=26)
        res_mode[mode] = per_pr(entries, res)
        row(f"replay, build 2, {mode}", len(res_mode[mode]), *fmt(summary(res_mode[mode].values())),
            res["failures"]["flaky"])
    common = [p for p in res_mode["headgreen"] if p in res_mode["allgreen"]]
    diff = sum(res_mode["allgreen"][p] - res_mode["headgreen"][p] for p in common)
    print(f"\nOn the {len(common)} pull requests that merged in both replays, ALLGREEN adds "
          f"{diff:.0f} minutes in total ({diff / len(common):.0f} per merged pull request; "
          f"median of the per-PR difference "
          f"{statistics.median(res_mode['allgreen'][p] - res_mode['headgreen'][p] for p in common):.0f}).\n")

    print("### Trace replay: real outcomes, ALLGREEN\n")
    print("`R`: minutes before an entry removed by an intermittent failure (one that merged in "
          "reality) is queued again. `saved`: against build 2 with the same R, per pull request "
          "that merged in both. `mean in flight`: time-weighted mean of runs in flight.\n")
    table(["R", "build", "merged", "queued to merged: median", "p90", "total",
           "saved: median", "p90", "total", "wait for a first run: median", "p90",
           "runs started", "runs discarded", "discarded run-min", "runner-min (all runs)",
           "peak runs in flight", "peak jobs (x19)", "mean in flight"])
    for R in (0, 26, 60):
        base = None
        for b in (2, 3, 4, 5):
            res = simulate(entries, b, "allgreen", requeue=R)
            pp = per_pr(entries, res)
            base = base or pp
            saved = [base[p] - pp[p] for p in pp if p in base]
            tot = sum(res["held"].values())
            mean_in = sum(k * v for k, v in res["held"].items()) / tot
            row(R, b, len(pp), *fmt(summary(pp.values())), *fmt(summary(saved)),
                f"{statistics.median(res['first_wait']):.0f}", f"{p90(res['first_wait']):.0f}",
                res["started"], res["wasted"], f"{res['wasted_min']:.0f}",
                f"{res['run_min'] * scale:.0f}", res["peak"], res["peak"] * JOBS_PER_RUN,
                f"{mean_in:.2f}")
    print()

    print("### Trace replay with the runner pool held at today's size\n")
    print("As above (R = 26), but runs share a fixed pool: with k runs in flight, each "
          "progresses at min(1, 2 / k) of its real speed. That is the bound where the queue "
          "gets no runner beyond what two runs already had (see the runner section: jobs "
          "pile up at 20 running). The table above is the other bound.\n")
    table(["build", "queued to merged: median", "p90", "total", "saved vs build 2: median", "p90",
           "total", "wait for a first run: median", "runs discarded", "runner-min"])
    base = None
    for b in (2, 3, 4, 5):
        res = simulate(entries, b, "allgreen", requeue=26, pool=2)
        pp = per_pr(entries, res)
        base = base or pp
        saved = [base[p] - pp[p] for p in pp if p in base]
        row(b, *fmt(summary(pp.values())), *fmt(summary(saved)),
            f"{statistics.median(res['first_wait']):.0f}", res["wasted"],
            f"{res['run_min'] * scale:.0f}")
    print()

    print("### Rate replay: intermittent failures drawn at random\n")
    print("Own-change failures stay where they were; every other build fails with probability "
          "f, independently, at the entry's passing length, including rebuilds. 100 seeds; each "
          "cell is the mean over seeds. R = 26. `cost per failure`: (total minutes at f minus "
          "total at f = 0) / intermittent failures replayed, same build setting.\n")
    table(["f", "build", "queued to merged: median", "p90", "total",
           "saved vs build 2: median", "p90", "total", "intermittent failures", "cost per failure",
           "runs started", "runs discarded", "runner-min"])
    zero = {}
    for f in (0.0, S["rate_left"], rate / 2, rate):
        acc = collections.defaultdict(lambda: collections.defaultdict(list))
        for seed in range(100):
            base = None
            for b in (2, 3, 4, 5):
                res = simulate(entries, b, "allgreen", requeue=26, flaky_rate=f, seed=seed)
                pp = per_pr(entries, res)
                base = base or pp
                saved = [base[p] - pp[p] for p in pp if p in base]
                m, q, s = summary(pp.values())
                sm, sq, ss = summary(saved)
                for k, v in (("m", m), ("q", q), ("s", s), ("sm", sm), ("sq", sq), ("ss", ss),
                             ("fl", res["failures"]["flaky"]), ("st", res["started"]),
                             ("w", res["wasted"]), ("rm", res["run_min"] * scale)):
                    acc[b][k].append(v)
        for b in (2, 3, 4, 5):
            a = {k: statistics.mean(v) for k, v in acc[b].items()}
            if f == 0:
                zero[b] = a["s"]
            cost = (a["s"] - zero[b]) / a["fl"] if a["fl"] else 0
            row(f"{f:.3f}", b, *fmt((a["m"], a["q"], a["s"], a["sm"], a["sq"], a["ss"], a["fl"])),
                f"{cost:.0f}" if f else "-", *fmt((a["st"], a["w"], a["rm"])))


if __name__ == "__main__":
    main()


