#!/usr/bin/env python3
"""Prints one line per restart in out/storm-*.jsonl."""
import glob
import json
import os
import sys

out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "out")
for path in sorted(glob.glob(os.path.join(out, "*storm-*.jsonl"))):
    name = os.path.basename(path)[:-6]
    for line in open(path):
        r = json.loads(line)
        v = r["v"]
        if r["kind"] == "storm-first":
            print("%s first enrollment at %d/s: recovered=%s seconds=%s enrolled=%s" % (
                name, v["ramp_per_second"], v["recovered"], v.get("seconds"), v.get("enrolled", v["servers"])))
        if r["kind"] == "storm":
            m = v["seconds_from_listening"]
            per_minute = v["enrolled_every_second"][59::60]
            print("%s run %d %s record=%s: recovered=%s enrolled %d of %d; from listening p50 %s p90 %s p99 %s all %s s; "
                  "edge CPU %.1f s; peak RSS %.0f MiB, threads %d, fds %d; failed dials %d; enrolled at each minute %s" % (
                      name, v["run"], v["mode"], v.get("record", False), v["recovered"], v["enrolled_at_end"], v["servers"],
                      *["%.1f" % m[k] if k in m else "-" for k in ("p50", "p90", "p99", "all")],
                      v["edge_cpu_seconds_since_start"], v["edge_peak_rss_bytes"] / 2**20, v["edge_peak_threads"], v["edge_peak_fds"],
                      v["failed_dials"], per_minute))
