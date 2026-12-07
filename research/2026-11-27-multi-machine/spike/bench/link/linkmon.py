#!/usr/bin/env python3
"""Measures one SSH connection from this machine to another, as a host's
link would be: a line is sent every second through `ssh <target> cat` and
timed when it comes back. Writes one summary line a minute and one line per
event (connect, drop) to the log. Usage: linkmon.py <user@address> <log>"""
import os
import select
import subprocess
import sys
import time

target, log_path = sys.argv[1], sys.argv[2]
TIMEOUT = 10.0  # a third of the plan's 30 s grace period


def log(line):
    with open(log_path, "a") as f:
        f.write("%s %s\n" % (time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), line))


def connect():
    return subprocess.Popen(
        ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ServerAliveInterval=5",
         "-o", "ServerAliveCountMax=2", "-o", "ConnectTimeout=10", target, "cat"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0)


def session():
    p = connect()
    started = time.time()
    rtts, minute, seq, late = [], int(time.time() // 60), 0, 0
    first = True
    try:
        while True:
            seq += 1
            sent = time.monotonic()
            try:
                p.stdin.write(b"%d\n" % seq)
            except OSError:
                return "write failed", time.time() - started
            got = b""
            while not got.endswith(b"\n"):
                ready, _, _ = select.select([p.stdout], [], [], TIMEOUT - (time.monotonic() - sent))
                if not ready:
                    return "no answer in %.0f s" % TIMEOUT, time.time() - started
                chunk = os.read(p.stdout.fileno(), 64)
                if not chunk:
                    return "closed", time.time() - started
                got += chunk
            rtt = (time.monotonic() - sent) * 1000
            if first:
                log("connect first_rtt_ms=%.2f" % rtt)
                first = False
            rtts.append(rtt)
            if rtt > 1000:
                late += 1
            now_minute = int(time.time() // 60)
            if now_minute != minute:
                rtts.sort()
                log("minute n=%d min_ms=%.2f p50_ms=%.2f p99_ms=%.2f max_ms=%.2f over_1s=%d" % (
                    len(rtts), rtts[0], rtts[len(rtts) // 2],
                    rtts[min(len(rtts) - 1, int(len(rtts) * 0.99))], rtts[-1], late))
                rtts, minute, late = [], now_minute, 0
            time.sleep(max(0.0, 1.0 - (time.monotonic() - sent)))
    finally:
        p.kill()
        p.wait()


while True:
    reason, up = session()
    log("drop reason=%r up_s=%.0f" % (reason, up))
    time.sleep(2)
