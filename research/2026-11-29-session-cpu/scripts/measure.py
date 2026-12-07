#!/usr/bin/env python3
"""Run one command and record how it used the machine.

usage: measure.py <label> <out-dir> -- <command...>

Writes <out-dir>/<label>.json (summary), <label>.csv (one sample every 2 s)
and <label>.log (the command's output). Wall time is a monotonic clock;
user/sys are the rusage of the command and every child it waited for;
the /proc/stat and pressure figures are whole-machine deltas, so anything
else that ran during the measurement is in them.
"""
import json
import os
import resource
import subprocess
import sys
import threading
import time

HZ = os.sysconf("SC_CLK_TCK")
FIELDS = ["user", "nice", "system", "idle", "iowait", "irq", "softirq", "steal"]


def stat():
    with open("/proc/stat") as f:
        parts = f.readline().split()[1:9]
    return {k: int(v) / HZ for k, v in zip(FIELDS, parts)}


def psi(kind):
    out = {}
    try:
        with open(f"/proc/pressure/{kind}") as f:
            for line in f:
                name, *rest = line.split()
                out[name] = int(dict(p.split("=") for p in rest)["total"]) / 1e6
    except OSError:
        pass
    return out


def snapshot():
    return {"stat": stat(), "cpu": psi("cpu"), "io": psi("io"), "memory": psi("memory")}


def delta(a, b):
    return {k: round(b[k] - a[k], 2) for k in a if k in b}


def main():
    label, out = sys.argv[1], sys.argv[2]
    cmd = sys.argv[sys.argv.index("--") + 1:]
    os.makedirs(out, exist_ok=True)
    base = os.path.join(out, label)
    stop = threading.Event()

    def sample():
        prev, t0 = stat(), time.monotonic()
        with open(base + ".csv", "w") as f:
            f.write("t,busy,iowait,steal,idle\n")
            while not stop.wait(2):
                cur = stat()
                d = delta(prev, cur)
                busy = d["user"] + d["nice"] + d["system"] + d["irq"] + d["softirq"]
                f.write(f"{time.monotonic() - t0:.0f},{busy:.2f},{d['iowait']:.2f},{d['steal']:.2f},{d['idle']:.2f}\n")
                f.flush()
                prev = cur

    started = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    before = snapshot()
    r0 = resource.getrusage(resource.RUSAGE_CHILDREN)
    t0 = time.monotonic()
    th = threading.Thread(target=sample, daemon=True)
    th.start()
    with open(base + ".log", "w") as log:
        code = subprocess.call(cmd, stdout=log, stderr=subprocess.STDOUT)
    wall = time.monotonic() - t0
    stop.set()
    r1 = resource.getrusage(resource.RUSAGE_CHILDREN)
    after = snapshot()
    user, system = r1.ru_utime - r0.ru_utime, r1.ru_stime - r0.ru_stime
    summary = {
        "label": label,
        "started_utc": started,
        "command": cmd,
        "exit": code,
        "nproc": os.cpu_count(),
        "env": {k: os.environ[k] for k in ("GOMAXPROCS", "GOFLAGS", "GOCACHE") if k in os.environ},
        "wall_s": round(wall, 1),
        "user_s": round(user, 1),
        "sys_s": round(system, 1),
        "cpu_over_wall": round((user + system) / wall, 2) if wall else None,
        "max_rss_mib": round(r1.ru_maxrss / 1024),
        "machine_stat_delta_s": delta(before["stat"], after["stat"]),
        "psi_cpu_delta_s": delta(before["cpu"], after["cpu"]),
        "psi_io_delta_s": delta(before["io"], after["io"]),
        "psi_memory_delta_s": delta(before["memory"], after["memory"]),
    }
    with open(base + ".json", "w") as f:
        json.dump(summary, f, indent=1)
    print(json.dumps(summary))
    sys.exit(0)


if __name__ == "__main__":
    main()
