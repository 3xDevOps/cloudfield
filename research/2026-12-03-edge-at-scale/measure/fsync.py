"""fsync cost of one 4 KiB write in each directory given; prints one JSON line per directory."""
import json, os, sys, time

n = 300
for d in sys.argv[1:]:
    p = os.path.join(d, "fsync-probe.%d" % os.getpid())
    fd = os.open(p, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    buf = b"\0" * 4096
    lat = []
    for i in range(n):
        os.pwrite(fd, buf, (i % 64) * 4096)
        t = time.perf_counter()
        os.fsync(fd)
        lat.append(time.perf_counter() - t)
    os.close(fd)
    os.unlink(p)
    lat.sort()
    print(json.dumps({"dir": d, "n": n, "nproc": os.cpu_count(), "mean_ms": 1000 * sum(lat) / n,
                      "p50_ms": 1000 * lat[n // 2], "p99_ms": 1000 * lat[int(n * 0.99)],
                      "loadavg": open("/proc/loadavg").read().strip()}))
