#!/usr/bin/env python3
"""Runs anywhere. Usage: analyze_slow.py <raw/slow dir>. Markdown table per profile, case and run.
Throughput = bytes moved in that direction / load window. Heartbeat samples are those inside the load window
(IDLE: whole run). A "timeout" or "closed" line counts as non-numeric (listed in the last column)."""
import json, os, sys

def pct(v, q):
    return v[min(len(v) - 1, int(len(v) * q))]

root = sys.argv[1]
print("| profile | case | run | down Mbit/s | up Mbit/s | load s | hb n | p50 ms | p99 ms | max ms | >1 s | >10 s | non-numeric |")
print("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
for d in sorted(os.listdir(root)):
    p = os.path.join(root, d)
    if not os.path.isdir(p):
        continue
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
        dn = sum(v["bytes"] for k, v in tr.items() if k.startswith("down")) * 8 / span / 1e6
        up = sum(v["bytes"] for k, v in tr.items() if k.startswith("up")) * 8 / span / 1e6
        cols = ["%.2f" % dn, "%.2f" % up, "%.0f" % span]
    else:
        cols = ["-", "-", "60"]
    if not rt:
        print("| %s | %s | %d | %s | %s | %s | 0 | - | - | - | - | - | %d |" % (r["profile"], r["case"].upper(), r["run"], *cols, bad))
        continue
    print("| %s | %s | %d | %s | %s | %s | %d | %.1f | %.1f | %.1f | %d | %d | %d |" % (
        r["profile"], r["case"].upper(), r["run"], *cols, len(rt), pct(rt, .5), pct(rt, .99), rt[-1],
        sum(x > 1000 for x in rt), sum(x > 10000 for x in rt), bad))
