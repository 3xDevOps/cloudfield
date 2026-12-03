#!/usr/bin/env python3
"""Runs anywhere. Usage: analyze.py <raw-dir>. Prints a markdown table per case and run.
Per-stream seconds in result.json are not used: the first batch measured them with a sequential wait. Heartbeat samples are counted over the loaded window (transfer start to end) for loaded cases,
over the whole run for idle."""
import json, os, sys

def pct(v, q):
    return v[min(len(v) - 1, int(len(v) * q))]

root = sys.argv[1]
print("| case | run | down MB/s | up MB/s | load s | GiB moved | hb n | p50 ms | p99 ms | max ms | >1 s | >10 s | non-numeric |")
print("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
for d in sorted(os.listdir(root)):
    p = os.path.join(root, d)
    r = json.load(open(p + "/result.json"))
    rt, bad = [], 0
    for line in open(p + "/hb.log"):
        ts, v = line.split()
        try:
            t, v = float(ts), float(v)
        except ValueError:
            bad += 1
            continue
        if "load_start" in r and not (r["load_start"] <= t <= r["load_end"]):
            continue
        rt.append(v)
    rt.sort()
    tr = r.get("transfers")
    if tr:
        span = r["load_end"] - r["load_start"]
        dn = sum(v["bytes"] for k, v in tr.items() if k.startswith("down")) / span / 1e6
        up = sum(v["bytes"] for k, v in tr.items() if k.startswith("up")) / span / 1e6
        cols = ["%.0f" % dn, "%.0f" % up, "%.0f" % span, "%.1f" % (sum(v["bytes"] for v in tr.values()) / 2**30)]
    else:
        cols = ["-", "-", "120", "-"]
    print("| %s | %s | %s | %s | %s | %s | %d | %.1f | %.1f | %.1f | %d | %d | %d |" % (
        d.split("-")[0] + ("-long" if d.endswith("long") else ""), r["run"], *cols, len(rt), pct(rt, .5), pct(rt, .99), rt[-1],
        sum(x > 1000 for x in rt), sum(x > 10000 for x in rt), bad))
