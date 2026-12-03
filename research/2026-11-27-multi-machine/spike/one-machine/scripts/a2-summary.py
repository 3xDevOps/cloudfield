#!/usr/bin/env python3
# A2. Runs anywhere (python3 -I a2-summary.py <raw/a2>). Digest of one
# a2-brake.sh run: per part, MemAvailable's lowest value and the time spent
# under the brake's floor, when each VM's freeze flag and effective frozen
# state changed, the slowest and failed control calls and sshd banner
# reads, and the kernel's OOM lines.
import gzip
import os
import re
import sys

d = sys.argv[1]
ev = [l.split(" ", 1) for l in open(os.path.join(d, "events.log")).read().splitlines()]
floor = int(re.search(r"floor .* (\d+) MiB", ev[0][1]).group(1))
marks = {text: float(t) for t, text in ev}
p1 = next(float(t) for t, x in ev if x.startswith("part 1: fill"))
p2 = next(float(t) for t, x in ev if x.startswith("part 2: hog"))
end = float(ev[-1][0])
print("floor %d MiB" % floor)
for t, x in ev:
    print("event %+8.1f s  %s" % (float(t) - p1, x))

rows = []
with gzip.open(os.path.join(d, "mem.log.gz"), "rt") as f:
    for line in f:
        parts = line.split()
        t = float(parts[0])
        avail = int(parts[1].split("=")[1])
        vms = dict(p.split("=", 1) for p in parts[4:])
        rows.append((t, avail, parts[3], vms))


def part(name, a, b):
    sel = [r for r in rows if a <= r[0] < b]
    if not sel:
        return
    lo = min(sel, key=lambda r: r[1])
    under = sum(1 for r in sel if r[1] < floor) * 0.1
    print("%s: lowest MemAvailable %d MiB at %+.1f s; %.1f s under the floor; %d samples" % (
        name, lo[1], lo[0] - p1, under, len(sel)))
    prev = {}
    for t, avail, sl, vms in sel:
        state = {k: v.rsplit("/", 1)[0] for k, v in vms.items()}
        state["slice"] = sl
        for k, v in state.items():
            if prev.get(k) != v:
                print("  %+8.1f s  %-16s %-5s (freeze flag/effective frozen) MemAvailable %d MiB" % (t - p1, k, v, avail))
        for k in prev:
            if k not in state:
                print("  %+8.1f s  %-16s gone" % (t - p1, k))
        prev = state


part("part 1 (fill)", p1 - 5, p2)
part("part 2 (hog, slice)", p2, end + 1)


def timed(name, pat):
    worst, fails, n = (0, 0), [], 0
    for line in open(os.path.join(d, name)):
        m = re.match(pat, line)
        if not m:
            continue
        n += 1
        t, ok, took = float(m.group(1)), m.group(2), float(m.group(3))
        worst = max(worst, (took, t))
        if not ok:
            fails.append(t - p1)
    print("%s: %d calls, slowest %.3f s at %+.1f s, failed %d %s" % (
        name, n, worst[0], worst[1] - p1, len(fails), ["%+.0f" % f for f in fails[:20]]))


timed("control.log", r"(\S+) rc=(0)?\d* took=(\S+)")
timed("sshd.log", r"(\S+) banner=\[(SSH-2.0)?.*\] took=(\S+)")
oom = [l for l in open(os.path.join(d, "kernel.log")) if re.search(r"out of memory|oom-kill|invoked oom", l, re.I)]
print("kernel OOM lines: %d" % len(oom))
for l in oom[:5]:
    print("  " + l.strip())
