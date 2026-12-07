#!/usr/bin/env python3
# A2. Runs ON the track A machine (python3 -I a2-hog.py <target MiB> <stopfile>),
# outside aether.slice. Takes host memory 256 MiB at a time, writing every
# page, until MemAvailable is below <target MiB>, then holds it until
# <stopfile> exists and exits, which frees it at once. Prints what it holds.
import os
import sys
import time

target, stop = int(sys.argv[1]), sys.argv[2]
held = []


def avail():
    with open("/proc/meminfo") as f:
        for l in f:
            if l.startswith("MemAvailable:"):
                return int(l.split()[1]) // 1024
    return -1


while avail() > target and not os.path.exists(stop):
    held.append(b"\x01" * (256 << 20))
print("%.3f holding %d MiB, MemAvailable %d MiB" % (time.time(), len(held) * 256, avail()), flush=True)
while not os.path.exists(stop):
    time.sleep(0.2)
print("%.3f released" % time.time(), flush=True)
