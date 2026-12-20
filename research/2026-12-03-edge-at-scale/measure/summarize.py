#!/usr/bin/env python3
"""Prints min / median / max over runs of every number in out/*.jsonl."""
import glob
import json
import os
import statistics
import sys
from collections import defaultdict

out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "out")


def spread(vals):
    vals = [v for v in vals if isinstance(v, (int, float))]
    if not vals:
        return "-"
    return "%.4g / %.4g / %.4g (n=%d)" % (min(vals), statistics.median(vals), max(vals), len(vals))


def load(path):
    recs = []
    with open(path) as f:
        for line in f:
            line = line.strip()
            if line:
                recs.append(json.loads(line))
    return recs


def table(title, groups, fields):
    print("\n## " + title + "   (min / median / max)")
    for key in sorted(groups, key=lambda k: [str(type(x)) + str(x).zfill(12) for x in k]):
        print("  " + " ".join(str(k) for k in key))
        for name, get in fields:
            vals = []
            for r in groups[key]:
                try:
                    vals.append(get(r))
                except (KeyError, TypeError, IndexError):
                    pass
            print("    %-34s %s" % (name, spread(vals)))


for path in sorted(glob.glob(os.path.join(out, "*.jsonl"))):
    name = os.path.basename(path)[: -len(".jsonl")]
    recs = load(path)
    print("\n# " + name)
    for r in recs:
        if r["kind"] == "env":
            print("  env:", json.dumps(r["v"]))
        if r["kind"] in ("seeded", "nofile", "pragmas", "disk_fsync", "total"):
            print("  %s: %s" % (r["kind"], json.dumps(r["v"])[:600]))
    by = defaultdict(list)
    for r in recs:
        by[r["kind"]].append(r["v"])

    if "idle" in by:
        g = defaultdict(list)
        for v in by["idle"]:
            g[(v["servers"],)].append(v)
        table("idle servers: totals", g, [
            ("rss raw MiB", lambda v: v["raw"]["RSS"] / 2**20),
            ("rss after GC MiB", lambda v: v["gc"]["RSS"] / 2**20),
            ("heap alloc after GC MiB", lambda v: v["gc"]["HeapAlloc"] / 2**20),
            ("heap inuse after GC MiB", lambda v: v["gc"]["HeapInuse"] / 2**20),
            ("stack inuse MiB", lambda v: v["gc"]["StackInuse"] / 2**20),
            ("Go Sys MiB", lambda v: v["gc"]["Sys"] / 2**20),
            ("goroutines", lambda v: v["gc"]["Goroutines"]),
            ("enroll seconds", lambda v: v["enroll_seconds"]),
        ])
        table("idle servers: per server, against the same run at 0", g, [
            (k, (lambda k: lambda v: v["per_server"][k])(k)) for k in
            ["rss_raw_bytes", "rss_after_gc_bytes", "heap_alloc_gc_bytes", "heap_inuse_gc_bytes", "stack_inuse_bytes", "go_sys_bytes", "goroutines"]
        ])
    for kind in ("splice", "regional_mem"):
        if kind in by:
            g = defaultdict(list)
            for v in by[kind]:
                g[(v["conns"],)].append(v)
            fields = []
            for phase in ("per_conn_idle_gc", "per_conn_idle_raw", "per_conn_streaming_raw", "per_conn_streaming_gc"):
                for k in ("rss_bytes", "heap_alloc_bytes", "heap_inuse_bytes", "stack_inuse", "go_sys_bytes", "goroutines"):
                    fields.append((phase[9:] + " " + k, (lambda p, k: lambda v: v[p][k])(phase, k)))
            fields.append(("GiB relayed while streaming", lambda v: v["relayed_gib_during_stream"]))
            table(kind + ": per connection", g, fields)
    for kind in ("cpu", "regional_cpu"):
        if kind in by:
            g = defaultdict(list)
            for v in by[kind]:
                g[("conns", v["conns"], "chunk", v["chunk"], v["dir"], "tls" if v["tls"] else "plain")].append(v)
            table(kind, g, [(k, (lambda k: lambda v: v[k])(k)) for k in
                            ["cpu_seconds_per_gib", "user_seconds_per_gib", "sys_seconds_per_gib", "mib_per_second", "edge_cpus_busy", "wall_seconds", "driver_cpu_seconds"]])
    if "setup" in by:
        g = defaultdict(list)
        for v in by["setup"]:
            g[("conc", v["conc"], "background", v["background_splices"])].append(v)
        table("setup", g, [(k, (lambda k: lambda v: v[k])(k)) for k in
                           ["setups_per_second", "edge_cpu_ms_per_setup", "edge_user_ms_per_setup", "edge_sys_ms_per_setup", "edge_cpus_busy", "p50_ms", "p90_ms", "p99_ms", "errors"]])
    if "enroll" in by:
        g = defaultdict(list)
        for v in by["enroll"]:
            g[("servers", v["servers"], "conc", v["conc"])].append(v)
        table("enroll", g, [(k, (lambda k: lambda v: v[k])(k)) for k in
                            ["enrollments_per_second", "edge_cpu_ms_per_enrollment", "edge_cpus_busy", "wall_seconds"]])
    if "storm" in by:
        g = defaultdict(list)
        for v in by["storm"]:
            g[(v["mode"], "down", v["down_seconds"], "servers", v["servers"])].append(v)
        table("storm", g, [
            ("s from listening to 50%", lambda v: v["seconds_from_listening"]["p50"]),
            ("s from listening to 90%", lambda v: v["seconds_from_listening"]["p90"]),
            ("s from listening to 99%", lambda v: v["seconds_from_listening"]["p99"]),
            ("s from listening to all", lambda v: v["seconds_from_listening"]["all"]),
            ("s from stop to all", lambda v: v["seconds_from_stop_to_all"]),
            ("edge cpu s until all", lambda v: v["edge_cpu_seconds_since_start"]),
            ("failed dials", lambda v: v["failed_dials"]),
            ("enrollments", lambda v: v["enrollments"]),
            ("peak goroutines sampled", lambda v: v["edge_peak_goroutines_sampled"]),
            ("edge VmHWM MiB", lambda v: v["edge_vm_hwm_bytes"] / 2**20),
            ("peak enrollments per second", lambda v: max(b - a for a, b in zip(v["enrolled_every_100ms"][:-10], v["enrolled_every_100ms"][10:])) if len(v["enrolled_every_100ms"]) > 10 else None),
        ])
    if "rows" in by:
        print("\n## rows")
        for v in by["rows"]:
            print("  %-70s file %.1f B/row; dbstat %s; %.0f ns/insert (p50 %.2f ms, p99 %.2f ms)" % (
                v["what"], v["file_bytes_per_row"], json.dumps({k: round(x, 1) for k, x in v["dbstat_bytes_per_row"].items()}), v["ns_per_insert"], v["p50_ms"], v["p99_ms"]))
    if "op" in by:
        g = defaultdict(list)
        for v in by["op"]:
            g[(v["op"],)].append(v)
        table("store operations, one caller", g, [(k, (lambda k: lambda v: v[k])(k)) for k in ["ns_per_op", "ops_per_second", "p50_ms", "p99_ms"]])
    if "sustained" in by:
        g = defaultdict(list)
        for v in by["sustained"]:
            g[(v["op"],)].append(v)
        table("store writes, 8 callers", g, [(k, (lambda k: lambda v: v[k])(k)) for k in ["writes_per_second", "errors"]])
    if "backup" in by:
        g = defaultdict(list)
        for v in by["backup"]:
            g[("backup",)].append(v)
        table("backup", g, [(k, (lambda k: lambda v: v[k])(k)) for k in
                            ["source_bytes", "seconds", "writer_p50_ms_quiet", "writer_p99_ms_quiet", "writer_max_ms_quiet", "writer_p50_ms_during", "writer_p99_ms_during", "writer_max_ms_during"]])
