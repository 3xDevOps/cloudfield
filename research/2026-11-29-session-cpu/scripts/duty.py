#!/usr/bin/env python3
"""Spin for `on` seconds, sleep for `off` seconds, for `total` seconds."""
import sys
import time

total, on, off = (float(a) for a in sys.argv[1:4])
end = time.monotonic() + total
while time.monotonic() < end:
    stop = time.monotonic() + on
    while time.monotonic() < stop:
        pass
    time.sleep(off)
