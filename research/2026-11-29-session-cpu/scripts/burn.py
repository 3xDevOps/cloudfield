#!/usr/bin/env python3
"""Spin one thread for N seconds of wall time. With measure.py this shows how
much of one vCPU the host really gives: user+sys over wall, and steal."""
import sys
import time

end = time.monotonic() + float(sys.argv[1])
n = 0
while time.monotonic() < end:
    n += 1
print(n)
