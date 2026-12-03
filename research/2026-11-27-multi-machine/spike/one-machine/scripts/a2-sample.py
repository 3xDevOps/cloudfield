#!/usr/bin/env python3
# A2. Runs ON the track A machine as root (python3 -I a2-sample.py <out> <stopfile>).
# Every 100 ms until <stopfile> exists, one line to <out>: the host clock,
# MemAvailable in MiB, /proc/pressure/memory "full avg10", the slice's
# cgroup.freeze, and for every aether-vm-*.service under aether.slice its
# cgroup.freeze / effective frozen (cgroup.events) / memory.current in MiB.
import glob
import os
import sys
import time

out, stop = sys.argv[1], sys.argv[2]
S = "/sys/fs/cgroup/aether.slice"


def read(p):
    try:
        with open(p) as f:
            return f.read()
    except OSError:
        return ""


with open(out, "a", buffering=1) as f:
    while not os.path.exists(stop):
        t = time.time()
        avail = next((int(l.split()[1]) // 1024 for l in read("/proc/meminfo").splitlines()
                      if l.startswith("MemAvailable:")), -1)
        full = next((l.split()[3].split("=")[1] for l in read("/proc/pressure/memory").splitlines()
                     if l.startswith("full")), "?")
        parts = ["%.3f avail_mib=%d full_avg10=%s slice=%s" % (t, avail, full, read(S + "/cgroup.freeze").strip())]
        for u in sorted(glob.glob(S + "/aether-vm-*.service")):
            name = u.rsplit("aether-vm-", 1)[1].split(".")[0]
            ev = next((l.split()[1] for l in read(u + "/cgroup.events").splitlines() if l.startswith("frozen")), "?")
            cur = read(u + "/memory.current").strip()
            parts.append("%s=%s/%s/%s" % (name, read(u + "/cgroup.freeze").strip() or "?", ev,
                                          int(cur) // 1048576 if cur.isdigit() else "?"))
        f.write(" ".join(parts) + "\n")
        time.sleep(max(0, 0.1 - (time.time() - t)))
