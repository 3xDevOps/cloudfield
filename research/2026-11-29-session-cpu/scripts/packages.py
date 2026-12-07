#!/usr/bin/env python3
"""Per-package run times from a `go test -json` log, and what they allow.

usage: packages.py <go-test-json.log> [top]

Prints the packages by elapsed time and a projection: with N workers each
running one package at a time (go test -p N), longest package first, the
run phase cannot finish before max(longest package, sum/N). It is a model:
it assumes a package takes as long on a shared core as it did alone here,
which is optimistic for packages that use several cores themselves and
pessimistic for packages that mostly sleep.
"""
import heapq
import json
import sys

elapsed, failed = {}, []
with open(sys.argv[1]) as f:
    for line in f:
        if not line.startswith("{"):
            continue
        e = json.loads(line)
        if e.get("Test") or e.get("Action") not in ("pass", "fail"):
            continue
        elapsed[e["Package"]] = e.get("Elapsed", 0.0)
        if e["Action"] == "fail":
            failed.append(e["Package"])

top = int(sys.argv[2]) if len(sys.argv) > 2 else 12
total = sum(elapsed.values())
ranked = sorted(elapsed.items(), key=lambda kv: -kv[1])
print(f"packages with tests: {len(elapsed)}, failed: {len(failed)} {failed}")
print(f"sum of package run times: {total:.0f} s")
for name, t in ranked[:top]:
    print(f"  {t:7.1f} s  {100 * t / total:4.1f}%  {name.split('cloudfield/')[-1]}")
for n in (1, 2, 4, 8):
    workers = [0.0] * n
    heapq.heapify(workers)
    for _, t in ranked:
        heapq.heappush(workers, heapq.heappop(workers) + t)
    print(f"workers={n}: run phase at least {max(workers):.0f} s")
