"""Reads out/<dir>/*.jsonl (the run lines of edgescale lg) and prints one markdown table."""
import glob
import json
import os
import sys

d = sys.argv[1]
rows = []
for f in sorted(glob.glob(os.path.join(d, "*.jsonl"))):
    for line in open(f):
        j = json.loads(line)
        if j["kind"] == "run":
            rows.append(j["v"])


def num(x, nd=0):
    if isinstance(x, (int, float)):
        return ("%." + str(nd) + "f") % x
    return "not within limit" if x == "not within limit" else str(x)


def f1(x):
    try:
        return "%.0f" % float(x)
    except (TypeError, ValueError):
        return "-"


print("| Servers | Members | Clients/server | edge.db | Origins recorded | Restart | Run | To 90% (s) | To 100% (s) | Servers back at end | To all clients (s) | Clients back at end | Enrollments refused | Control closed by edge | Client connect failures | Peak RSS (MiB) | Killed at RSS guard | CPU (s) | fsync p50 (ms) | Updater rule | Load machine CPU mean / peak |")
print("|" + " --- |" * 21)
for v in sorted(rows, key=lambda v: (v["clients_per_server"] > 0, v["disk"] != "data", v["origins_recorded"], v["restart"], v["members"], v["servers"], v["run"])):
    if "error" in v:
        print("| %d | %d | %s | %s | - | %s | %d | error: %s |" % (v["servers"], v["members"], v["clients_per_server"], v["disk"], v["restart"], v["run"], v["error"][:80]))
        continue
    rss = f1(float(v["edge_peak_rss_kb"] or 0) / 1024)
    print("| %d | %d | %s | %s | %s | %s | %d | %s | %s | %d | %s | %s | %d | %d | %d | %s | %s | %s | %.1f | %s | %.0f%% / %.0f%% |" % (
        v["servers"], v["members"], v["clients_per_server"] or "off", v["disk"], "yes" if v["origins_recorded"] else "no", v["restart"], v["run"],
        num(v["seconds_to_90pct_servers"], 1), num(v["seconds_to_all_servers"], 1), v["servers_enrolled_at_end"],
        num(v.get("seconds_to_all_clients", "-"), 1) if "seconds_to_all_clients" in v else "-",
        "%d of %d" % (v["clients_connected_at_end"], v["clients"]) if v["clients"] else "-",
        v["enrollments_refused"], v["control_closed_by_edge"], v["client_connect_failures"], rss, "yes" if v["edge_killed_by_rss_guard"] == "1" else "no",
        v["edge_cpu_seconds"], float(v["fsync_p50_ms"]), "pass" if v["updater_rule_90pct_within_120s"] else "fail",
        100 * v["load_machine_cpu_mean"], 100 * v["load_machine_cpu_peak_1s_window"]))
