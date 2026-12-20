#!/usr/bin/env python3
# Runs anywhere with Python 3. Summarizes a B3 result file (raw/b3-run*.jsonl)
# per operation and fault: runs, passes, what the answer was (a repeat of
# the recorded result, interrupted, a first answer that beat the fault),
# what the primary did after, and the restore record samples.
# Usage: python3 -I summarize-b3.py raw/b3-run3.jsonl
import collections
import json
import sys

rows = collections.OrderedDict()
watches = []
for line in open(sys.argv[1]):
    r = json.loads(line)
    key = (r["op"], r["mode"])
    s = rows.setdefault(key, {"runs": 0, "pass": 0, "points": [], "answers": collections.Counter(), "after": collections.Counter(), "problems": []})
    s["runs"] += 1
    s["pass"] += r["pass"]
    s["points"].append(round(r["point_ms"]))
    last = r["attempts"][-1].get("result") or {}
    answer = last.get("status", "none") + (" (repeat)" if last.get("repeat") else "")
    s["answers"][answer] += 1
    after = [x.split(":")[0] for x in r.get("recovery", [])[1:] if not x.startswith("inspect")]
    s["after"][", ".join(after) or "nothing"] += 1
    s["problems"] += r.get("problems") or []
    if r["op"] == "restore" and last.get("watch"):
        watches.append(last["watch"])

print("| Operation | Fault | Points (ms after the call was sent) | Pass | Answer after reconnect | Primary did after |")
print("| --- | --- | --- | --- | --- | --- |")
for (op, mode), s in rows.items():
    answers = "; ".join(f"{k} ×{v}" for k, v in s["answers"].items())
    after = "; ".join(f"{k} ×{v}" for k, v in s["after"].items())
    print(f"| {op} | {mode} | {', '.join(map(str, s['points']))} | {s['pass']}/{s['runs']} | {answers} | {after} |")
for (op, mode), s in rows.items():
    for p in s["problems"]:
        print(f"problem: {op} {mode}: {p}")
print()
print("Restore: the record sampled every 2 ms (first three runs that returned samples):")
for w in watches[:3]:
    print("  " + " -> ".join(w))
