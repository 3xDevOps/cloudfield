import collections
import glob
import os
import re
import statistics

# Pools the RUN lines of every round of an arm: logs/<what>-<tree>-b<busy>-r<round>.log.
arms = collections.defaultdict(lambda: collections.defaultdict(list))
rounds = collections.defaultdict(list)
for path in sorted(glob.glob(os.path.join(os.path.dirname(os.path.abspath(__file__)), "logs", "*-r[0-9].log"))):
    m = re.match(r"(launch|wake)-(\w+)-b(\d+)-r(\d+)\.log", os.path.basename(path))
    if not m:
        continue
    arm = "%s %s busy=%s" % (m.group(1), m.group(2), m.group(3))
    text = open(path, errors="replace").read()
    per = collections.defaultdict(list)
    for line in re.findall(r"RUN \d+ (.*)", text):
        for k, v in re.findall(r"(\w+_ms)=([\d.]+)", line):
            arms[arm][k].append(float(v))
            per[k].append(float(v))
    key = "ready_ms" if m.group(1) == "launch" else "total_ms"
    if per[key]:
        rounds[arm].append("r%s:%d" % (m.group(4), statistics.median(per[key])))
for arm in sorted(arms):
    print(arm, "rounds(median %s)" % ("ready" if arm.startswith("launch") else "total"), " ".join(rounds[arm]))
    for k, v in arms[arm].items():
        print("   %-22s n=%-3d min=%-6d median=%-6d max=%-6d" % (k, len(v), min(v), statistics.median(v), max(v)))
