#!/usr/bin/env python3
"""Runs on host1 (needs ~/b2/key admitted on the primary, hb.py next to this file, and the four
data files from prep_data.sh). Usage: [REPEAT=n] run_case.py <idle|one|two> <run-number> <primary-private-address>
REPEAT runs the four transfers n times back to back (default 1); output dir gets a -long suffix when REPEAT>1.
idle: heartbeat alone for 120 s.
two:  heartbeat on its own ssh connection; four transfers as channels of a second connection.
one:  heartbeat and the four transfers as channels of ONE connection.
Transfers, all at once: primary->host1 of the 4 GiB and 1 GiB files, host1->primary of two other
files of the same sizes. Heartbeat starts 10 s before the transfers and stops 10 s after the last ends.
Output in ~/b2/raw/<case>-<n>/: hb.log, result.json."""
import json
import os
import subprocess
import sys
import time

case, n, addr = sys.argv[1], sys.argv[2], sys.argv[3]
home = os.path.expanduser("~/b2")
here = os.path.dirname(os.path.abspath(__file__))
out = "%s/raw/%s-%s%s" % (home, case, n, "-long" if int(os.environ.get("REPEAT", "1")) > 1 else "")
os.makedirs(out, exist_ok=True)
D = "/var/lib/aether/spike-b2"
sock = "%s/ctl-%s-%s" % (home, case, n)
base = ["-i", home + "/key", "-o", "UserKnownHostsFile=" + home + "/known_hosts", "-o", "BatchMode=yes",
        "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=6"]
target = "cf@" + addr
master = None
if case in ("one", "two"):
    master = subprocess.Popen(["ssh", "-N", "-M", "-S", sock] + base + [target])
    for _ in range(100):
        if os.path.exists(sock):
            break
        time.sleep(0.1)
mux = ["-S", sock]
hb_args = (mux if case == "one" else base) + [target]
hb = subprocess.Popen([sys.executable, here + "/hb.py", out + "/hb.log"] + hb_args)
res = {"case": case, "run": int(n)}
if case == "idle":
    time.sleep(120)
else:
    time.sleep(10)
    t0 = time.time()
    res["transfers"] = {}
    for rep in range(int(os.environ.get("REPEAT", "1"))):
        jobs = []
        for name, f in [("down4", "p4"), ("down1", "p1")]:
            fh = open("%s/%s" % (D, name), "wb")
            jobs.append((name, time.monotonic(), subprocess.Popen(["ssh"] + mux + [target, "cat %s/%s" % (D, f)], stdout=fh), "%s/%s" % (D, name)))
        for name, f in [("up4", "h4"), ("up1", "h1")]:
            fh = open("%s/%s" % (D, f), "rb")
            jobs.append((name, time.monotonic(), subprocess.Popen(["ssh"] + mux + [target, "cat > %s/%s" % (D, name)], stdin=fh), "%s/%s" % (D, f)))
        pending = list(jobs)
        while pending:
            for j in list(pending):
                rc = j[2].poll()
                if rc is not None:
                    pending.remove(j)
                    el = time.monotonic() - j[1]
                    size = os.path.getsize(j[3])
                    res["transfers"]["%s-%d" % (j[0], rep)] = {"rc": rc, "seconds": round(el, 2), "bytes": size, "MBps": round(size / el / 1e6, 1)}
            time.sleep(0.05)
    t1 = time.time()
    res["load_start"], res["load_end"] = t0, t1
    time.sleep(10)
hb.terminate()
hb.wait()
if master:
    subprocess.run(["ssh", "-S", sock, "-O", "exit", target], capture_output=True)
    master.wait()
json.dump(res, open(out + "/result.json", "w"), indent=1)
print(json.dumps(res))
