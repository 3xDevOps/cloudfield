#!/usr/bin/env python3
# Hold GIB GiB of locked memory until killed, so the private proof server has no room.
import ctypes, signal, sys, time

gib = float(sys.argv[1])
ctypes.CDLL("libc.so.6", use_errno=True).mlockall(3)  # MCL_CURRENT | MCL_FUTURE
held = b"x" * int(gib * (1 << 30))
print("holding %.1f GiB" % gib, flush=True)
signal.pause()
