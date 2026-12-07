#!/usr/bin/env python3
"""Runs on host1. Heartbeat: sends a line every 2 s through one persistent `ssh <target> cat`
and logs every round trip as "<epoch_seconds> <rtt_ms>" (or "<epoch> timeout"/"closed").
It never reconnects, so a late answer is measured, not dropped; give up after 120 s.
Usage: hb.py <log> <ssh args...>   e.g. hb.py hb.log -i key cf@<primary>
Stop it with SIGTERM."""
import os
import select
import signal
import subprocess
import sys
import time

log = open(sys.argv[1], "a", buffering=1)
p = subprocess.Popen(["ssh", "-T", "-o", "BatchMode=yes"] + sys.argv[2:] + ["cat"],
                     stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0)
signal.signal(signal.SIGTERM, lambda *a: (p.kill(), sys.exit(0)))
seq = 0
while True:
    seq += 1
    sent = time.monotonic()
    wall = time.time()
    try:
        p.stdin.write(b"%d\n" % seq)
    except OSError:
        log.write("%.3f write_failed\n" % wall)
        break
    got = b""
    while not got.endswith(b"\n"):
        r, _, _ = select.select([p.stdout], [], [], max(0.0, 120 - (time.monotonic() - sent)))
        if not r:
            log.write("%.3f timeout\n" % wall)
            p.kill()
            sys.exit(1)
        chunk = os.read(p.stdout.fileno(), 64)
        if not chunk:
            log.write("%.3f closed\n" % wall)
            sys.exit(1)
        got += chunk
    log.write("%.3f %.2f\n" % (wall, (time.monotonic() - sent) * 1000))
    time.sleep(max(0.0, 2.0 - (time.monotonic() - sent)))
