#!/usr/bin/env python3
"""Sample the whole sandbox every 10 s for as long as the session works.

usage: sampler.py <out.csv>

One row per sample: UTC time, seconds of busy / iowait / steal / idle since
the previous row (from /proc/stat), the gap between wall time and what
/proc/stat accounted for (time the VM did not run), and MemAvailable in MiB.
Rows that fall outside a measurement show what the agent program and its
sub-agents use while they wait for the model.
"""
import os
import sys
import time

HZ = os.sysconf("SC_CLK_TCK")


def stat():
    with open("/proc/stat") as f:
        v = [int(x) / HZ for x in f.readline().split()[1:9]]
    return {"busy": v[0] + v[1] + v[2] + v[5] + v[6], "idle": v[3], "iowait": v[4], "steal": v[7]}


def avail():
    with open("/proc/meminfo") as f:
        for line in f:
            if line.startswith("MemAvailable:"):
                return int(line.split()[1]) // 1024
    return -1


new = not os.path.exists(sys.argv[1])
with open(sys.argv[1], "a") as out:
    if new:
        out.write("utc,wall,busy,iowait,steal,idle,not_running,mem_available_mib\n")
    prev, t0 = stat(), time.monotonic()
    while True:
        time.sleep(10)
        cur, t1 = stat(), time.monotonic()
        d = {k: cur[k] - prev[k] for k in cur}
        wall = t1 - t0
        gap = wall - sum(d.values()) / os.cpu_count()
        out.write(f"{time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())},{wall:.1f},{d['busy']:.2f},{d['iowait']:.2f},{d['steal']:.2f},{d['idle']:.2f},{gap:.1f},{avail()}\n")
        out.flush()
        prev, t0 = cur, t1
