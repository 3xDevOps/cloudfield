#!/usr/bin/env python3
"""Runs on host1 (needs ~/b2/key admitted on the primary and hb.py next to this file; no data files).
Usage: run_slow.py <profile> <idle|one|two> <run> <primary-private-address> <port> <rate-mbit>
IDLE: heartbeat alone for 60 s. ONE/TWO: heartbeat starts 10 s before the load and stops 10 s after.
Load: four streams at once through ssh on <port>, incompressible (urandom), nothing written to disk:
primary->host1 and host1->primary, each direction a 3/4 stream ("pack") and a 1/4 stream ("image"),
the two together sized to last 180 s at <rate-mbit> Mbit/s per direction.
TWO: heartbeat on its own ssh connection, the streams are channels of a second one (ControlMaster).
ONE: heartbeat and streams are channels of one connection.
Output in ~/b2/raw/slow/<profile>-<case>-<run>/: hb.log, result.json."""
import json, os, subprocess, sys, time

prof, case, n, addr, port, rate = sys.argv[1:7]
home = os.path.expanduser("~/b2")
here = os.path.dirname(os.path.abspath(__file__))
out = "%s/raw/slow/%s-%s-%s" % (home, prof, case, n)
os.makedirs(out, exist_ok=True)
sock = "%s/ctl-%s-%s-%s" % (home, prof, case, n)
base = ["-i", home + "/key", "-o", "UserKnownHostsFile=" + home + "/known_hosts", "-o", "StrictHostKeyChecking=accept-new",
        "-o", "BatchMode=yes", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=6", "-p", port]
target = "cf@" + addr
total = int(float(rate) * 1e6 / 8 * 180)
sizes = {"pack": total * 3 // 4, "image": total // 4}
master = None
if case in ("one", "two"):
    if os.path.exists(sock):
        os.unlink(sock)
    master = subprocess.Popen(["ssh", "-N", "-M", "-S", sock] + base + [target])
    for _ in range(300):
        if os.path.exists(sock):
            break
        time.sleep(0.1)
mux = ["-S", sock]
hb_args = (mux if case == "one" else base) + [target]
hb = subprocess.Popen([sys.executable, here + "/hb.py", out + "/hb.log"] + hb_args)
res = {"profile": prof, "case": case, "run": int(n), "rate_mbit": float(rate)}
if case == "idle":
    time.sleep(60)
else:
    time.sleep(10)
    t0 = time.time()
    jobs = []
    for kind, size in sizes.items():
        m = time.monotonic()
        jobs.append(("down-" + kind, size, m, subprocess.Popen(["ssh"] + mux + [target, "head -c %d /dev/urandom" % size], stdout=subprocess.DEVNULL)))
        gen = subprocess.Popen(["head", "-c", str(size), "/dev/urandom"], stdout=subprocess.PIPE)
        jobs.append(("up-" + kind, size, m, subprocess.Popen(["ssh"] + mux + [target, "cat > /dev/null"], stdin=gen.stdout)))
        gen.stdout.close()
    res["transfers"] = {}
    pending = list(jobs)
    while pending:
        for j in list(pending):
            rc = j[3].poll()
            if rc is not None:
                pending.remove(j)
                el = time.monotonic() - j[2]
                res["transfers"][j[0]] = {"rc": rc, "seconds": round(el, 2), "bytes": j[1], "MBps": round(j[1] / el / 1e6, 3)}
        time.sleep(0.2)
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
