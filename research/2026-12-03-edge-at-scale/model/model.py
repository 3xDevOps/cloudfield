#!/usr/bin/env python3
"""Growth and cost model of the Cloudfield edge. Standard library only.

    python3 model.py [assumptions.json] [--scenario low|expected|high]
                     [--set name=value ...] [--hurts] [--check]

Prints Markdown. README.md beside this file explains the inputs.
"""

import argparse
import functools
import json
import os
import random
import sys

KIB, MIB, GIB, TIB = 2**10, 2**20, 2**30, 2**40
SCENARIOS = ("low", "expected", "high")
SSH_ACTIVITIES = ("terminal", "dashboard", "agent transcript", "git", "sync daemon", "file transfer")
BULK_ACTIVITIES = ("git", "file transfer")
SEARCH_MAX = 1e8
REDIAL_SAMPLES = 20000
SCOPE_WORDS = {"host": "each host", "pooled": "each host, pooled", "account": "the whole account"}
COST_PRESETS = ("hetzner_eu", "digitalocean", "aws_ec2")


def load(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def pick(doc, scenario, overrides):
    """One number per input for a scenario; overrides win in every scenario."""
    values = {}
    for name, spec in doc["inputs"].items():
        values[name] = spec["value"] if "value" in spec else spec[scenario]
    for name, value in overrides.items():
        if name not in values:
            raise SystemExit(f"--set {name}: no such input in the assumptions file")
        values[name] = value
    return values


def tier_cost(gb, tiers):
    cost = 0.0
    for size, price in tiers:
        part = gb if size is None else min(gb, size)
        cost += part * price
        gb -= part
        if gb <= 0:
            break
    return cost


def provider_cost(p, edge_bytes, relay_bytes, relay_hosts):
    """Monthly cost of one edge host and relay_hosts relay hosts, or None."""
    if p["status"] == "not established" or p["tiers"] is None or p["vm_month"] is None:
        return None
    hosts = 1 + relay_hosts
    per_host = [edge_bytes] + [relay_bytes / max(relay_hosts, 1)] * relay_hosts
    gbs = [b / p["gb_bytes"] for b in per_host]
    included = p["included_gb"]
    if included is None:
        billable = [0.0]
    elif p["included_scope"] == "host":
        billable = [max(0.0, g - included) for g in gbs]
    elif p["included_scope"] == "pooled":
        billable = [max(0.0, sum(gbs) - included * hosts)]
    else:
        billable = [max(0.0, sum(gbs) - included)]
    egress = sum(tier_cost(g, p["tiers"]) for g in billable)
    return {"vm": p["vm_month"] * hosts, "egress": egress, "total": p["vm_month"] * hosts + egress}


@functools.lru_cache(maxsize=None)
def redial(restart_s, drain, min_b, max_b, retry_after, jitter):
    """When servers dropped together dial again, after internal/edge/agent/agent.go:192-223.

    Every server had been connected over a minute, so its backoff starts at
    min_b. A dial before the edge listens again (restart_s) fails at once and
    doubles the backoff. Returns the largest share of servers whose first
    dial that finds the edge listening falls in one second, the time by which
    90% have made it and the time the last has, in seconds from the stop.
    """
    rng = random.Random(1)
    times = []
    for _ in range(REDIAL_SAMPLES):
        backoff = min_b
        t = min_b + rng.random() * backoff
        if drain:
            t = max(t, retry_after + rng.random() * jitter)
        while t < restart_s:
            backoff = min(backoff * 2, max_b - min_b)
            t += min_b + rng.random() * backoff
        times.append(t)
    times.sort()
    peak, j = 0, 0
    for i, t in enumerate(times):
        while times[j] <= t - 1.0:
            j += 1
        peak = max(peak, i - j + 1)
    return peak / len(times), times[int(0.9 * len(times)) - 1], times[-1]


def write_seconds(v):
    return v["fsync_seconds"] + v["sqlite_write_overhead_seconds"]


def enroll_commits(v):
    return v["db_commits_per_enrollment"] + v["edge_records_origins"]


def storm_measured(v):
    """Online servers at which the measured restart recovered, and at which it did not."""
    return (v["storm_recovered_online_servers"], v["storm_failed_online_servers"])


def storm_verdict(v, online):
    recovered, failed = storm_measured(v)
    if online <= recovered:
        return "yes"
    if online >= failed:
        return "no"
    return "not measured"


def compute(v, servers):
    """Every model output for `servers` claimed servers. servers may be a float."""
    o = {}
    month_s = v["days_per_month"] * 86400
    regional = v["share_ssh_bytes_on_regional_relays"]
    relay_hosts = int(v["regional_relay_hosts"]) if regional > 0 else 0
    peak = v["peak_to_mean_ratio"]
    wsec = write_seconds(v)

    o["servers"] = servers
    o["members"] = servers * v["members_per_server"]
    o["devices"] = o["members"] * v["devices_per_member"]
    o["control"] = servers * v["share_servers_online"]

    active_per_server = v["members_per_server"] * v["share_members_active_peak"]
    o["active_members"] = o["control"] * active_per_server
    demand_per_server = (
        active_per_server * v["active_devices_per_active_member"] * v["ssh_conns_per_active_device"]
        + v["members_per_server"] * v["devices_per_member"]
        * v["share_devices_online_peak"] * v["share_devices_with_sync_daemon"]
    )
    o["ssh_demand_per_server"] = demand_per_server
    o["ssh_per_server"] = min(demand_per_server, v["max_ssh_conns_per_server"])
    o["ssh_conns"] = o["control"] * o["ssh_per_server"]
    o["spliced_edge"] = o["ssh_conns"] * (1 - regional)
    o["carried"] = o["ssh_conns"] * regional
    o["conns_per_active_device"] = v["ssh_conns_per_active_device"] + v["share_devices_with_sync_daemon"]

    m = o["members"]
    by = {
        "terminal": m * v["terminal_hours_per_member_month"] * v["terminal_bytes_per_hour"],
        "dashboard": m * v["dashboard_hours_per_member_month"] * v["dashboard_bytes_per_hour"],
        "agent transcript": m * v["agent_stream_hours_per_member_month"] * v["agent_stream_bytes_per_hour"],
        "git": m * (v["git_clones_per_member_month"] * v["git_clone_bytes"]
                    + v["git_small_ops_per_member_month"] * v["git_small_op_bytes"]),
        "sync daemon": o["devices"] * v["share_devices_with_sync_daemon"] * v["sync_daemon_bytes_per_device_month"],
        "file transfer": m * v["file_transfer_bytes_per_member_month"],
        "connector": m * v["connector_calls_per_member_month"] * v["connector_bytes_per_call"],
    }
    o["bytes_by_activity"] = by
    ssh_bytes = sum(by[a] for a in SSH_ACTIVITIES)
    bulk_bytes = sum(by[a] for a in BULK_ACTIVITIES)
    o["relayed_total"] = ssh_bytes + by["connector"]
    o["relayed_per_member"] = o["relayed_total"] / m if m else 0.0
    o["relayed_edge"] = ssh_bytes * (1 - regional) + by["connector"]
    o["relayed_relays"] = ssh_bytes * regional
    o["bulk_edge"] = bulk_bytes * (1 - regional)
    o["interactive_edge"] = o["relayed_edge"] - o["bulk_edge"]
    o["control_bytes"] = o["control"] * v["control_bytes_per_conn_hour"] * v["days_per_month"] * 24
    o["egress_edge"] = o["relayed_edge"] * v["wire_overhead_factor"] + o["control_bytes"]
    o["egress_relays"] = o["relayed_relays"] * v["wire_overhead_factor"]
    o["relay_hosts"] = relay_hosts

    o["mean_relayed_per_s"] = o["relayed_total"] / month_s
    o["peak_edge_bytes_per_s"] = o["relayed_edge"] / month_s * peak
    o["peak_edge_bits_per_s"] = o["peak_edge_bytes_per_s"] * v["wire_overhead_factor"] * 8
    o["connector_per_s"] = by["connector"] / v["connector_bytes_per_call"] / month_s * peak if by["connector"] else 0.0
    o["connector_in_progress"] = o["connector_per_s"] * v["connector_call_seconds"]
    o["connector_in_progress_per_server"] = o["connector_in_progress"] / o["control"] if o["control"] else 0.0
    o["setups_per_s"] = o["active_members"] * v["ssh_setups_per_active_member_hour"] / 3600

    s = v["share_spliced_streaming_peak"]
    spl = o["spliced_edge"]
    o["mem_process"] = (
        v["mem_base_bytes"]
        + o["control"] * v["mem_bytes_per_control_conn"]
        + spl * ((1 - s) * v["mem_bytes_per_spliced_conn"] + s * v["mem_bytes_per_streaming_conn"])
        + o["carried"] * v["mem_bytes_per_carried_conn"]
        + o["connector_in_progress"] * v["mem_bytes_per_connector_request"]
    )
    o["mem_kernel"] = (
        o["control"] * v["mem_kernel_bytes_per_control_conn"]
        + spl * ((1 - s) * v["mem_kernel_bytes_per_spliced_conn"] + s * v["mem_kernel_bytes_per_streaming_conn"])
    )
    o["memory"] = o["mem_process"] + o["mem_kernel"]

    to_peak = peak / month_s / GIB
    o["cpu_interactive"] = o["interactive_edge"] * to_peak * v["cpu_seconds_per_gib_interactive"]
    o["cpu_bulk"] = o["bulk_edge"] * to_peak * v["cpu_seconds_per_gib_bulk"]
    o["cpu_cores"] = (
        o["cpu_interactive"] + o["cpu_bulk"]
        + o["setups_per_s"] * v["cpu_seconds_per_ssh_setup"]
        + o["connector_per_s"] * v["cpu_seconds_per_connector_call"]
        + o["control"] * v["cpu_seconds_per_control_conn_hour"] / 3600
    )
    o["fds"] = o["control"] + 2 * o["spliced_edge"] + 2 * o["connector_in_progress"]
    o["proxy_conns"] = 2 * o["fds"]

    o["setup_supply_cpu"] = v["threshold_host_cores"] / v["cpu_seconds_per_ssh_setup"]
    o["setup_supply_disk"] = 1 / (v["db_commits_per_ssh_open"] * wsec)
    o["setup_supply"] = min(o["setup_supply_cpu"], o["setup_supply_disk"])

    o["accounts"] = m
    o["signins_per_s"] = o["devices"] * v["logins_per_device_month"] / month_s * peak
    o["signin_scan_s"] = o["accounts"] * v["signin_scan_seconds_per_account"]
    o["signin_hold_s"] = o["signin_scan_s"] + wsec
    o["db_writes_per_s"] = (
        o["setups_per_s"] * v["db_commits_per_ssh_open"]
        + m * v["api_calls_per_member_day"] / 86400 * peak * v["db_writes_per_api_call"]
        + o["signins_per_s"] * v["db_writes_per_login"]
        + o["control"] * v["server_reconnects_per_day"] / 86400 * enroll_commits(v)
        + 1 / 60
    )
    o["writer_busy"] = o["db_writes_per_s"] * wsec + o["signins_per_s"] * o["signin_scan_s"]
    o["db_bytes"] = (
        m * (v["db_bytes_per_account"] + v["db_bytes_per_directory_entry"] + v["db_bytes_per_reach_pair"])
        + o["devices"] * v["db_bytes_per_device"] + servers * v["db_bytes_per_server"]
    )

    # Restart: demand (when servers dial) apart from supply (what the edge enrolls).
    r = v["restart_seconds"]
    args = (v["reconnect_min_backoff_s"], v["reconnect_max_backoff_s"], v["drain_retry_after_s"], v["drain_jitter_s"])
    drain_share, drain_p90, drain_last = redial(r, True, *args)
    crash_share, crash_p90, crash_last = redial(r, False, *args)
    o["storm_demand_drain"] = o["control"] * drain_share
    o["storm_demand_crash"] = o["control"] * crash_share
    o["storm_dir_rows_wanted"] = o["storm_demand_drain"] * v["members_per_server"]
    o["enroll_supply_cpu"] = v["enrollments_per_second_per_core"] * v["threshold_host_cores"]
    tail = v["client_redial_seconds"] + o["ssh_conns"] / o["setup_supply"]
    o["storm_reopen_writes"] = o["ssh_conns"] * v["db_commits_per_ssh_open"]
    o["storm_reopen_s"] = o["ssh_conns"] / o["setup_supply"]
    c = enroll_commits(v)
    o["enroll_supply"] = min(o["enroll_supply_cpu"], 1 / (c * wsec)) if c else o["enroll_supply_cpu"]
    enroll_s = o["control"] / o["enroll_supply"]
    o["storm_writes_wanted"] = o["storm_demand_drain"] * c
    o["enroll_all_s"] = enroll_s
    o["recover_planned_s"] = max(drain_last, r + enroll_s) + tail
    o["recover_crash_s"] = max(crash_last, r + enroll_s) + tail
    o["recover_host_loss_s"] = (v["control_idle_timeout_s"] + v["host_rebuild_minutes"] * 60
                                + v["reconnect_max_backoff_s"] + enroll_s + tail)
    # The updater rolls back unless 90% of the claimed servers are back in time.
    o["updater_needs_s"] = max(drain_p90, r + 0.9 * enroll_s)

    affected = o["active_members"] * (1 - v["share_members_with_direct_path"])
    o["blast_edge_conns"] = o["control"] + o["ssh_conns"] + o["connector_in_progress"]
    o["blast_edge_people"] = affected
    o["blast_edge_locked_out"] = o["members"] * (1 - v["share_members_with_direct_path"])
    o["blast_relay_conns"] = o["carried"] / relay_hosts if relay_hosts else 0.0
    o["blast_relay_people"] = affected * regional / relay_hosts if relay_hosts else 0.0
    o["conn_drops_per_month"] = v["edge_restarts_per_month"] * (o["control"] + o["ssh_conns"])

    o["throttled_share"] = min(1.0, v["throttled_rate_bytes_per_s"] / o["mean_relayed_per_s"]) if o["mean_relayed_per_s"] else 1.0
    return o


def crossing(v, metric, threshold):
    """Smallest server count at which metric(compute(v, n)) reaches threshold.

    A (low, high) threshold is a measured bound and gives a (low, high) pair.
    """
    if threshold is None:
        return None
    if isinstance(threshold, tuple):
        return tuple(crossing(v, metric, t) for t in threshold)
    if metric(compute(v, 1.0)) >= threshold:
        return 1.0
    if metric(compute(v, SEARCH_MAX)) < threshold:
        return float("inf")
    lo, hi = 1.0, SEARCH_MAX
    for _ in range(200):
        mid = (lo * hi) ** 0.5
        if metric(compute(v, mid)) >= threshold:
            hi = mid
        else:
            lo = mid
    return hi


def n(x, digits=0):
    if x is None:
        return "not established"
    if x == float("inf"):
        return "never"
    if digits == 0:
        return f"{round(x):,}"
    return f"{x:,.{digits}f}"


def sig(x):
    """Three significant figures, for rates that span many magnitudes."""
    if x == 0:
        return "0"
    if x == float("inf"):
        return "no limit"
    if abs(x) >= 100:
        return f"{round(x):,}"
    return f"{x:.3g}"


def size(b):
    for unit, name in ((TIB, "TiB"), (GIB, "GiB"), (MIB, "MiB"), (KIB, "KiB")):
        if abs(b) >= unit:
            return f"{b / unit:,.1f} {name}"
    return f"{b:,.0f} B"


def duration(s):
    if s >= 3600:
        return f"{s / 3600:.1f} h"
    if s >= 120:
        return f"{s / 60:.0f} min"
    return f"{s:.0f} s"


def scale_at(x):
    if isinstance(x, tuple):
        return " to ".join(scale_at(y) for y in x)
    if x is None:
        return "not established"
    if x == float("inf"):
        return f"not below {SEARCH_MAX:,.0f}"
    if round(x) <= 1:
        return "first server"
    return f"{round(x):,}"


def table(header, rows):
    out = ["| " + " | ".join(header) + " |", "| " + " | ".join("---" for _ in header) + " |"]
    out += ["| " + " | ".join(str(c) for c in row) + " |" for row in rows]
    return "\n".join(out) + "\n"


def checks(v, doc):
    """Each resource: label, threshold words, metric, threshold, what binds, confidence."""
    usable = v["threshold_host_ram_bytes"] * v["threshold_ram_usable_share"]
    ms = v["fsync_seconds"] * 1000
    recovered, failed = storm_measured(v)
    rows = [
        ("Edge memory, process and kernel", f"{size(usable)} usable of {size(v['threshold_host_ram_bytes'])} RAM",
         lambda o: o["memory"], usable, "hardware", "measured; kernel part estimate; streaming share assumption"),
        ("Edge CPU", "1 core busy at peak", lambda o: o["cpu_cores"], 1.0,
         "hardware", "measured on loopback (a floor)"),
        ("Edge CPU", f"all {v['threshold_host_cores']:g} cores busy at peak", lambda o: o["cpu_cores"], v["threshold_host_cores"],
         "hardware", "measured on loopback (a floor)"),
        ("Peak bit rate", f"{v['threshold_port_bits_per_s'] / 1e6:,.0f} Mbit/s port", lambda o: o["peak_edge_bits_per_s"],
         v["threshold_port_bits_per_s"], "hardware", "port speed assumed"),
        ("Sockets of the edge process", f"{v['threshold_fd_limit']:,.0f} open files", lambda o: o["fds"], v["threshold_fd_limit"],
         "coded limit (systemd unit)", "from code; 2 per splice measured"),
        ("nginx in front, left at its default", f"{v['threshold_proxy_connections']:,.0f} worker_connections",
         lambda o: o["proxy_conns"], v["threshold_proxy_connections"], "configuration", "from docs; whether nginx fronts the hosted edge not established"),
        ("SSH set-ups at peak", f"the set-up rate the disk and CPU allow, {sig(compute(v, 1)['setup_supply'])}/s at fsync {ms:g} ms",
         lambda o: o["setups_per_s"] / o["setup_supply"], 1.0, "disk", "measured (2 commits each)"),
        ("edge.db writer, steady peak", "the one writer busy all the time (queues and 5 s timeouts before that)",
         lambda o: o["writer_busy"], 1.0, "disk", f"measured; {enroll_commits(v):g} commits per reconnect, measured per call"),
        ("Sign-in scan of the accounts table", f"one browser sign-in holds the write lock {v['threshold_signin_hold_s']:g} s",
         lambda o: o["signin_hold_s"], v["threshold_signin_hold_s"], "coded (no index)", "measured"),
        (f"Restart, computed: {enroll_commits(v):g} commits per reconnect",
         f"writing every online server's reconnect takes over the {v['handshake_timeout_s']:g} s handshake and directory deadline",
         lambda o: o["enroll_all_s"], v["handshake_timeout_s"], "disk",
         "computed from measured writes, assuming nothing piles up; the measured row wins"),
        ("Restart, measured on 2 CPUs", f"recovered at {recovered:,.0f} servers online, not within 3 min at {failed:,.0f}; between not measured",
         lambda o: o["control"], (recovered, failed), "SQLite write lock (contention, not only the disk)",
         "measured on loopback; whether more CPUs help not established"),
        ("Updater check after a switch, computed", f"90% of servers back takes over {v['updater_server_wait_s']:g} s, so a good release rolls back",
         lambda o: o["updater_needs_s"], v["updater_server_wait_s"], "coded limit (updater)",
         "computed; restart time placeholder; the measured row wins"),
        ("Updater check after a switch, measured on 2 CPUs", f"passed at {recovered:,.0f} servers online, failed at {failed:,.0f}",
         lambda o: o["control"], (recovered, failed), "coded limit (updater)", "measured on loopback; whether more CPUs help not established"),
        ("People cut off by one restart", f"{v['threshold_people_per_restart']:g} people mid-work, so a restart needs a window and an announcement",
         lambda o: o["blast_edge_people"], v["threshold_people_per_restart"], "a person (operator)", "assumption on activity; threshold a choice"),
        ("Pace of a spent egress budget, only if one is set (default none)",
         "mean demand above 256 KiB/s shared by everyone", lambda o: o["mean_relayed_per_s"], v["throttled_rate_bytes_per_s"],
         "coded limit, once an operator sets a budget", "from code; traffic assumption"),
    ]
    if v["egress_budget_bytes"] > 0:
        rows.append(("The configured egress budget", size(v["egress_budget_bytes"]) + " a month", lambda o: o["relayed_total"],
                     v["egress_budget_bytes"], "configuration", "from code; traffic assumption"))
    providers = {k: p for k, p in doc["providers"].items() if not k.startswith("_")}
    hosting = doc["hosting_provider"]["value"]
    for name, p in providers.items():
        if p["included_gb"] is None:
            continue
        mark = " (the hosting provider)" if name == hosting else ""
        if p["included_scope"] == "host":
            sent = lambda o: o["egress_edge"]
        elif p["included_scope"] == "pooled":
            sent = lambda o: (o["egress_edge"] + o["egress_relays"]) / (1 + o["relay_hosts"])
        else:
            sent = lambda o: o["egress_edge"] + o["egress_relays"]
        rows.append((f"Outbound transfer included at `{name}`{mark}", f"{p['included_gb']:,} GB, {SCOPE_WORDS[p['included_scope']]}",
                     sent, p["included_gb"] * p["gb_bytes"], "the provider's bill", "price read 2026-12-03; traffic assumption"))
    return rows


def crossings(v, doc):
    alt = dict(v, fsync_seconds=v["fsync_alt_seconds"])
    out = []
    for (label, words, metric, thr, binds, conf), alt_row in zip(checks(v, doc), checks(alt, doc)):
        out.append((label, words, crossing(v, metric, thr), crossing(alt, alt_row[2], alt_row[3]), binds, conf))
    return out


def placeholders(doc, overrides):
    return sorted(k for k, s in doc["inputs"].items() if s.get("placeholder") and k not in overrides)


def hurts(doc, overrides):
    per = {sc: crossings(pick(doc, sc, overrides), doc) for sc in SCENARIOS}
    v = pick(doc, "expected", overrides)
    alt_ms = v["fsync_alt_seconds"] * 1000
    w = sys.stdout.write
    w(f"Servers claimed at which each resource first crosses its threshold. Columns low / expected / high are the three scenarios at fsync {v['fsync_seconds'] * 1000:g} ms; "
      f"the next column is the same three at fsync {alt_ms:g} ms, shown where it differs. "
      "A measured row gives a range: the restart recovered at the first count and did not at the second; between was not measured.\n\n")
    rows = []
    for i, (label, words, _, _, binds, conf) in enumerate(per["expected"]):
        if "Outbound transfer" in label and not any(f"`{p}`" in label for p in COST_PRESETS):
            continue
        base = [per[sc][i][2] for sc in SCENARIOS]
        alt = [per[sc][i][3] for sc in SCENARIOS]
        alt_cell = "same" if alt == base else " / ".join(scale_at(x) for x in alt)
        rows.append([label, words, binds, *[scale_at(x) for x in base], alt_cell, conf])
    w(table(["Resource", "Hurts when", "Binding", "low", "expected", "high", f"at fsync {alt_ms:g} ms", "Confidence"], rows))
    o = compute(v, 1)
    per_member = o["ssh_demand_per_server"] / v["members_per_server"]
    w(f"\nOn team size, not fleet size: the {v['max_ssh_conns_per_server']:g} SSH connections per server "
      f"(coded, internal/edge/proto/limits.go:12) bind at "
      + " / ".join(f"{pick(doc, sc, overrides)['max_ssh_conns_per_server'] / (compute(pick(doc, sc, overrides), 1)['ssh_demand_per_server'] / pick(doc, sc, overrides)['members_per_server']):,.0f}"
                   for sc in SCENARIOS)
      + f" members on one server (low / expected / high); expected demand is {per_member:.2f} connections per member at peak.\n")


def report(doc, scenario, overrides, path):
    v = pick(doc, scenario, overrides)
    scales = doc["scales_servers"]["value"]
    outs = [compute(v, s) for s in scales]
    cols = [f"{s:,} servers" for s in scales]
    providers = {k: p for k, p in doc["providers"].items() if not k.startswith("_")}
    marked = placeholders(doc, overrides)
    w = sys.stdout.write
    ms = v["fsync_seconds"] * 1000

    def row(label, fn):
        return [label] + [fn(o) for o in outs]

    w(f"## Model output: scenario `{scenario}`\n\n")
    w(f"Inputs: `{os.path.basename(path)}`.")
    w(" Overrides: " + (", ".join(f"`{k}={val:g}`" for k, val in overrides.items()) or "none") + ".\n\n")
    if marked:
        w("Rows marked (P) rest on placeholder numbers nobody has measured: "
          + ", ".join(f"`{p}`" for p in marked) + ".\n")
    w(f"Disk rows use fsync {ms:g} ms (the sandbox disk).\n\n")

    w("### Population and connections at peak\n\n")
    w(table(["", *cols], [
        row("Members", lambda o: n(o["members"])),
        row("Devices", lambda o: n(o["devices"])),
        row("Control connections (servers online)", lambda o: n(o["control"])),
        row("Members active at peak", lambda o: n(o["active_members"])),
        row("SSH connections wanted per server", lambda o: n(o["ssh_demand_per_server"], 1)),
        row("SSH connections per server after the limit of 48", lambda o: n(o["ssh_per_server"], 1)),
        row("SSH connections at peak, all servers", lambda o: n(o["ssh_conns"])),
        row("of them spliced by the edge", lambda o: n(o["spliced_edge"])),
        row("of them carried by regional relays", lambda o: n(o["carried"])),
        row("SSH set-ups per second", lambda o: sig(o["setups_per_s"])),
        row("Connector calls per second", lambda o: sig(o["connector_per_s"])),
        row("Connector calls in progress per server (limit 8)", lambda o: sig(o["connector_in_progress_per_server"])),
    ]))
    w("\n### Bytes relayed per month, by activity\n\n")
    acts = list(outs[0]["bytes_by_activity"])
    w(table(["Activity", *cols], [row(a, lambda o, a=a: size(o["bytes_by_activity"][a])) for a in acts] + [
        row("**All relayed** (what `aether_edge_egress_month_bytes` counts)", lambda o: size(o["relayed_total"])),
        row("Relayed per member", lambda o: size(o["relayed_per_member"])),
        row("Relayed by the edge's host", lambda o: size(o["relayed_edge"])),
        row("of it bulk (git, file transfer)", lambda o: size(o["bulk_edge"])),
        row("Relayed by regional relays", lambda o: size(o["relayed_relays"])),
        row("Control connection keepalives (not counted by the edge)", lambda o: size(o["control_bytes"])),
        row("Sent by the edge's host as a provider meters it", lambda o: size(o["egress_edge"])),
        row("Mean relayed rate", lambda o: size(o["mean_relayed_per_s"]) + "/s"),
        row("Peak rate at the edge's host", lambda o: f"{o['peak_edge_bits_per_s'] / 1e6:,.2f} Mbit/s"),
    ]))
    w("\n### Edge host resources at peak\n\n")
    w(table(["", *cols], [
        row("Memory of the edge process (P: connector, carried)", lambda o: size(o["mem_process"])),
        row("Kernel socket memory (estimate)", lambda o: size(o["mem_kernel"])),
        row("Memory, both", lambda o: size(o["memory"])),
        row("CPU cores, interactive bytes (1 KiB-write figure)", lambda o: sig(o["cpu_interactive"])),
        row("CPU cores, bulk bytes (32 KiB-write figure)", lambda o: sig(o["cpu_bulk"])),
        row("CPU cores, all (P: connector, control pings)", lambda o: sig(o["cpu_cores"])),
        row("Sockets held by the edge process", lambda o: n(o["fds"])),
        row("Connections at an nginx in front", lambda o: n(o["proxy_conns"])),
    ]))
    w(f"\n### edge.db at fsync {ms:g} ms\n\n")
    w(table(["", *cols], [
        row("SSH set-ups per second at peak", lambda o: sig(o["setups_per_s"])),
        row("Set-ups per second the disk allows (2 commits each)", lambda o: sig(o["setup_supply_disk"])),
        row("Set-ups per second the CPU allows", lambda o: sig(o["setup_supply_cpu"])),
        row("Committed writes per second at peak, steady state", lambda o: sig(o["db_writes_per_s"])),
        row("Writer time wanted at peak, share of the one writer", lambda o: f"{o['writer_busy']:.1%}"),
        row("Accounts scanned per browser sign-in", lambda o: n(o["accounts"])),
        row("Write-lock hold of one browser sign-in", lambda o: f"{o['signin_hold_s'] * 1000:,.1f} ms"),
        row("Size", lambda o: size(o["db_bytes"])),
    ]))
    w("\n### Restart: demand against supply\n\n")
    recovered, failed = storm_measured(v)
    w("Demand is when servers dial again, from the agent's real backoff. Supply is what the edge enrolls per second, "
      f"computed at {enroll_commits(v):g} committed writes per reconnect, assuming nothing piles up. "
      f"Measured on 2 CPUs: the edge recovered with {recovered:,.0f} servers online and not within 3 minutes with {failed:,.0f}; "
      "where the computed rows say more, the measurement wins.\n\n")
    w(table(["", *cols], [
        row("Servers that redial", lambda o: n(o["control"])),
        row("Enrollments wanted per second at peak, clean stop (demand)", lambda o: sig(o["storm_demand_drain"])),
        row("Enrollments wanted per second at peak, crash (demand, P)", lambda o: sig(o["storm_demand_crash"])),
        row("Writes wanted per second, clean stop (demand)", lambda o: sig(o["storm_writes_wanted"])),
        row("Directory rows wanted per second, clean stop (demand)", lambda o: sig(o["storm_dir_rows_wanted"])),
        row("Enrollments per second the edge can do, computed (supply)", lambda o: sig(o["enroll_supply"])),
        row("Time to enroll all, computed (deadline 10 s per handshake and per directory store)", lambda o: duration(o["enroll_all_s"])),
        row(f"Recovers, measured on 2 CPUs (yes up to {recovered:,.0f} online, no from {failed:,.0f})", lambda o: storm_verdict(v, o["control"])),
        row("Writes as clients open their connections again", lambda o: n(o["storm_reopen_writes"])),
        row("Time for those set-ups at the set-up supply", lambda o: duration(o["storm_reopen_s"])),
    ]))
    w("\n### Monthly cost per provider preset (hosts plus outbound transfer)\n\n")
    relay_hosts = outs[0]["relay_hosts"]
    w(f"Hosts: 1 edge and {relay_hosts} regional relays.\n\n")
    rows = []
    for name, p in providers.items():
        cells = []
        for o in outs:
            c = provider_cost(p, o["egress_edge"], o["egress_relays"], relay_hosts)
            cells.append("not established" if c is None else f"{c['total']:,.2f} ({c['egress']:,.2f} transfer)")
        rows.append([f"`{name}` ({p['currency']}; {p['vm']})", *cells])
    w(table(["Preset", *cols], rows))
    w("\n### One host fails, or one release is bad\n\n")
    w(table(["", *cols], [
        row("Edge host: connections dropped", lambda o: n(o["blast_edge_conns"])),
        row("Edge host: people cut off mid-work", lambda o: n(o["blast_edge_people"])),
        row("Edge host: people who cannot connect or sign in until it is back", lambda o: n(o["blast_edge_locked_out"])),
        row("One regional relay host: connections dropped", lambda o: n(o["blast_relay_conns"])),
        row("One regional relay host: people cut off mid-work", lambda o: n(o["blast_relay_people"])),
        row("Connections ended per month by planned restarts", lambda o: n(o["conn_drops_per_month"])),
        row("Recovery, planned restart, computed if nothing piles up (P)", lambda o: duration(o["recover_planned_s"])),
        row("Recovery, process crash, computed if nothing piles up (P)", lambda o: duration(o["recover_crash_s"])),
        row("Recovery, host lost and rebuilt from backup, computed", lambda o: duration(o["recover_host_loss_s"])),
        row("Time for 90% of servers to be back after an update, computed (P); the updater allows 120 s", lambda o: duration(o["updater_needs_s"])),
        row(f"Updater check passes, measured on 2 CPUs (yes up to {recovered:,.0f} online, no from {failed:,.0f})", lambda o: storm_verdict(v, o["control"])),
    ]))

    alt_ms = v["fsync_alt_seconds"] * 1000
    w("\n### Where each resource crosses its threshold\n\n")
    w(table(["Resource", "Threshold", f"Crossed at, fsync {ms:g} ms (servers)", f"Crossed at, fsync {alt_ms:g} ms (servers)"],
            [[label, words, scale_at(a), scale_at(b)] for label, words, a, b, _, _ in crossings(v, doc)]))
    hosting = doc["hosting_provider"]["value"]
    if hosting not in providers:
        w(f"\nHosting provider: {hosting}. Every preset's allowance is listed.\n")

    w("\nLimits that do not move with the number of servers:\n\n")
    o = outs[0]
    per_member = o["ssh_demand_per_server"] / v["members_per_server"]
    w(table(["Coded limit", "Value", "Demand in this scenario", "Binds at"], [
        ["SSH connections per server", n(v["max_ssh_conns_per_server"]), f"{o['ssh_demand_per_server']:.1f} at peak",
         f"{v['max_ssh_conns_per_server'] / per_member:,.0f} members on one server"],
        ["Connections per device", n(v["max_conns_per_device"]), f"{o['conns_per_active_device']:.1f} on an active device",
         "a device holding more than 16"],
        ["Connector requests in progress per server", n(v["max_http_conns_per_server"]), f"{sig(o['connector_in_progress_per_server'])} at peak",
         "8 at once; the next waits up to 15 s, then 503"],
        ["Pace once an egress budget is set and spent (default: no budget)", "256 KiB/s, all together",
         f"mean {size(o['mean_relayed_per_s'])}/s at {scales[0]:,} servers, {size(outs[-1]['mean_relayed_per_s'])}/s at {scales[-1]:,}",
         f"carries {outs[-1]['throttled_share']:.1%} of mean demand at {scales[-1]:,} servers"],
    ]))

    w("\n### The three scenarios side by side\n\n")
    rows = []
    for sc in SCENARIOS:
        sv = pick(doc, sc, overrides)
        so = [compute(sv, s) for s in scales]
        rows.append([f"`{sc}`: relayed per month", *[size(x["relayed_total"]) for x in so]])
        rows.append([f"`{sc}`: relayed per member per month", *[size(x["relayed_per_member"]) for x in so]])
        rows.append([f"`{sc}`: SSH connections at peak", *[n(x["ssh_conns"]) for x in so]])
        rows.append([f"`{sc}`: edge memory, process and kernel", *[size(x["memory"]) for x in so]])
        rows.append([f"`{sc}`: edge CPU cores at peak", *[sig(x["cpu_cores"]) for x in so]])
        rows.append([f"`{sc}`: edge.db writer time wanted at peak",*[f"{x['writer_busy']:.1%}" for x in so]])
        for name in COST_PRESETS:
            if name in providers:
                cs = [provider_cost(providers[name], x["egress_edge"], x["egress_relays"], x["relay_hosts"]) for x in so]
                rows.append([f"`{sc}`: monthly cost at `{name}` ({providers[name]['currency']})",
                             *["not established" if c is None else f"{c['total']:,.2f}" for c in cs]])
    w(table(["", *cols], rows))


def check():
    """Hand-computed cases. Each expected value is worked out in the comment."""
    count = [0]

    def close(got, want, what, tol=1e-6):
        count[0] += 1
        if abs(got - want) > tol * max(1.0, abs(want)):
            raise SystemExit(f"check failed: {what}: got {got!r}, want {want!r}")

    v = {
        "members_per_server": 10, "devices_per_member": 2, "share_servers_online": 0.5,
        "share_members_active_peak": 0.2, "active_devices_per_active_member": 1, "share_devices_online_peak": 0.5,
        "share_devices_with_sync_daemon": 0.5, "ssh_conns_per_active_device": 3,
        "ssh_setups_per_active_member_hour": 36, "share_members_with_direct_path": 0.0,
        "terminal_hours_per_member_month": 10, "terminal_bytes_per_hour": MIB,
        "dashboard_hours_per_member_month": 0, "dashboard_bytes_per_hour": 0,
        "agent_stream_hours_per_member_month": 0, "agent_stream_bytes_per_hour": 0,
        "git_clones_per_member_month": 1, "git_clone_bytes": 100 * MIB,
        "git_small_ops_per_member_month": 0, "git_small_op_bytes": 0,
        "sync_daemon_bytes_per_device_month": 0, "file_transfer_bytes_per_member_month": 0,
        "connector_calls_per_member_month": 0, "connector_bytes_per_call": 1024, "connector_call_seconds": 1,
        "control_bytes_per_conn_hour": 0, "wire_overhead_factor": 1.0, "peak_to_mean_ratio": 1,
        "days_per_month": 30,
        "mem_base_bytes": 100 * MIB, "mem_bytes_per_control_conn": MIB, "mem_kernel_bytes_per_control_conn": 0,
        "mem_bytes_per_spliced_conn": MIB, "mem_kernel_bytes_per_spliced_conn": 0,
        "mem_bytes_per_streaming_conn": 3 * MIB, "mem_kernel_bytes_per_streaming_conn": 0,
        "share_spliced_streaming_peak": 0.0,
        "mem_bytes_per_carried_conn": 0, "mem_bytes_per_connector_request": 0,
        "cpu_seconds_per_gib_interactive": 10, "cpu_seconds_per_gib_bulk": 1,
        "cpu_seconds_per_ssh_setup": 0.1, "cpu_seconds_per_connector_call": 0,
        "cpu_seconds_per_control_conn_hour": 0, "enrollments_per_second_per_core": 1000,
        "fsync_seconds": 0.010, "fsync_alt_seconds": 0.001, "sqlite_write_overhead_seconds": 0.0005,
        "db_commits_per_ssh_open": 2, "db_commits_per_enrollment": 2, "edge_records_origins": 0,
        "storm_recovered_online_servers": 1000, "storm_failed_online_servers": 2000,
        "signin_scan_seconds_per_account": 6e-7, "db_writes_per_login": 14, "db_writes_per_api_call": 1,
        "db_bytes_per_account": 184, "db_bytes_per_directory_entry": 129, "db_bytes_per_reach_pair": 53,
        "db_bytes_per_device": 369, "db_bytes_per_server": 185,
        "api_calls_per_member_day": 0, "logins_per_device_month": 0, "server_reconnects_per_day": 0,
        "restart_seconds": 2, "handshake_timeout_s": 10,
        "reconnect_min_backoff_s": 1, "reconnect_max_backoff_s": 60, "drain_retry_after_s": 3, "drain_jitter_s": 5,
        "control_idle_timeout_s": 60, "carried_grace_s": 30, "client_redial_seconds": 5,
        "host_rebuild_minutes": 60, "backup_interval_hours": 24, "edge_restarts_per_month": 4,
        "updater_server_wait_s": 120,
        "share_ssh_bytes_on_regional_relays": 0.0, "regional_relay_hosts": 2, "egress_budget_bytes": 0,
        "max_ssh_conns_per_server": 48, "max_conns_per_device": 16, "max_http_conns_per_server": 8,
        "throttled_rate_bytes_per_s": 262144, "threshold_host_cores": 4,
    }
    o = compute(v, 100)
    close(o["members"], 1000, "members = 100 x 10")
    close(o["devices"], 2000, "devices = 1000 x 2")
    close(o["control"], 50, "control connections = 100 x 0.5")
    # Per server: 10 x 0.2 active x 1 device x 3 = 6, plus 10 x 2 x 0.5 on x 0.5 daemon = 5.
    close(o["ssh_demand_per_server"], 11, "SSH connections wanted per server")
    close(o["ssh_conns"], 550, "SSH connections = 50 x 11")
    # 1000 members x (10 h x 1 MiB + 1 clone x 100 MiB) = 110,000 MiB, of which 100,000 bulk.
    close(o["relayed_total"], 110000 * MIB, "bytes relayed per month")
    close(o["bulk_edge"], 100000 * MIB, "bulk bytes")
    # 100 MiB base + 50 control x 1 MiB + 550 spliced x 1 MiB = 700 MiB.
    close(o["memory"], 700 * MIB, "edge memory")
    # Half the splices streaming at 3 MiB, kernel 0.5 MiB per control connection:
    # 100 + 50 x 1.5 + 550 x (0.5 x 1 + 0.5 x 3) = 100 + 75 + 1,100 = 1,275 MiB.
    stream = compute(dict(v, share_spliced_streaming_peak=0.5, mem_kernel_bytes_per_control_conn=MIB / 2), 100)
    close(stream["memory"], 1275 * MIB, "edge memory with streaming and kernel")
    # 100 active members x 36 per hour / 3600 = 1 set-up per second.
    close(o["setups_per_s"], 1.0, "SSH set-ups per second")
    # (10,000 MiB x 10 + 100,000 MiB x 1) / 1024 / 2,592,000 s, plus 1 set-up/s x 0.1.
    close(o["cpu_cores"], (10000 * 10 + 100000 * 1) / 1024 / 2592000 + 0.1, "edge CPU cores")
    # Set-ups: CPU 4 cores / 0.1 = 40 per s; disk 1 / (2 x 10.5 ms) = 47.62 per s; the CPU binds.
    close(o["setup_supply_disk"], 1 / 0.021, "set-ups the disk allows")
    close(o["setup_supply"], 40, "set-up supply")
    # 1 set-up/s x 2 commits + 1/60 egress flush = 2.01667 writes/s; busy 2.01667 x 10.5 ms.
    close(o["db_writes_per_s"], 2 + 1 / 60, "edge.db writes per second")
    close(o["writer_busy"], (2 + 1 / 60) * 0.0105, "writer busy share")
    # 1000 accounts x 0.6 us = 0.6 ms of scan, plus one 10.5 ms write.
    close(o["signin_hold_s"], 0.0006 + 0.0105, "sign-in write-lock hold")
    # 864 reconnects a day on each of 50 online servers = 0.5 a second, 2 commits each: 1 more write a second;
    # with origins recorded, 3 commits each: 1.5.
    rec = dict(v, server_reconnects_per_day=864)
    close(compute(rec, 100)["db_writes_per_s"], 2 + 1 / 60 + 1, "writes per second with reconnects")
    close(compute(dict(rec, edge_records_origins=1), 100)["db_writes_per_s"], 2 + 1 / 60 + 1.5,
          "writes per second with reconnects, origins recorded")
    # 1000 x (184 + 129 + 53) + 2000 x 369 + 100 x 185 = 366,000 + 738,000 + 18,500.
    close(o["db_bytes"], 1122500, "edge.db size")
    # 2 commits per reconnect: 1 / (2 x 10.5 ms) = 47.619 enrollments/s; 50 servers take 1.05 s.
    close(o["enroll_supply"], 1 / 0.021, "enrollment supply")
    close(o["enroll_all_s"], 50 * 0.021, "time to enroll all")
    # Origins recorded, 3 commits: 1 / 31.5 ms = 31.746 a second.
    orig = compute(dict(v, edge_records_origins=1), 100)
    close(orig["enroll_supply"], 1 / 0.0315, "enrollment supply, origins recorded")
    # No commit at all: the CPU binds, 1000 x 4 cores.
    close(compute(dict(v, db_commits_per_enrollment=0), 100)["enroll_supply"], 4000, "enrollment supply, CPU")
    # Clean stop, edge back after 2 s: every server waits 3 s + random(5 s), so 1/5 dial in the busiest second.
    close(o["storm_demand_drain"] / o["control"], 0.2, "clean-stop demand share per second", tol=0.03)
    close(o["storm_writes_wanted"] / o["storm_demand_drain"], 2, "writes wanted per enrollment")
    close(orig["storm_writes_wanted"] / orig["storm_demand_drain"], 3, "writes wanted per enrollment, origins recorded")
    # Crash, edge back after 0.5 s: every server dials 1 s + random(1 s) later, all inside one second.
    crash = compute(dict(v, restart_seconds=0.5), 100)
    close(crash["storm_demand_crash"], 50, "crash demand: all 50 in one second")
    # Planned restart: last dial at 8 s (3 + 5), later than 2 + 1.05; then 5 s + 550 / 40 s = 26.75 s.
    close(o["recover_planned_s"], 26.75, "recovery after a planned restart", tol=1e-3)
    # Updater: 90% of clean-stop dials by 3 + 0.9 x 5 = 7.5 s, later than 2 + 0.9 x 1.05 = 2.945 s.
    close(o["updater_needs_s"], 7.5, "time for 90% back after an update", tol=0.01)
    # Measured restart: 50 online recovers (at most 1,000), 1,500 not measured, 2,000 does not.
    close(["yes", "not measured", "no"] == [storm_verdict(v, x) for x in (50, 1500, 2000)], True, "measured restart verdicts")

    # 25 members on a server want 27.5 connections; 50 want 55, over the 48.
    v50 = dict(v, members_per_server=50)
    close(compute(v50, 100)["ssh_per_server"], 48, "the limit of 48 per server binds")

    # Half the SSH bytes at relays: the edge keeps 55,000 MiB and 275 splices.
    half = compute(dict(v, share_ssh_bytes_on_regional_relays=0.5), 100)
    close(half["relayed_edge"], 55000 * MIB, "bytes on the edge with half at relays")
    close(half["spliced_edge"], 275, "splices on the edge with half at relays")

    # AWS-shaped tiers, 100 GB free, 20,000 GB sent from one host:
    # 19,900 billable = 10,240 x 0.09 + 9,660 x 0.085 = 921.60 + 821.10 = 1,742.70; plus the VM, 100.
    aws = {"status": "established", "vm_month": 100.0, "included_gb": 100, "included_scope": "account",
           "gb_bytes": 1e9, "tiers": [[10240, 0.09], [40960, 0.085], [None, 0.05]]}
    close(provider_cost(aws, 20000e9, 0, 0)["total"], 1842.70, "tiered transfer cost")
    # A per-host allowance of 20,000 GB: edge sends 25,000, each of 2 relays 5,000; only the edge pays, 5,000 x 0.001.
    flat = {"status": "established", "vm_month": 10.0, "included_gb": 20000, "included_scope": "host",
            "gb_bytes": 1e9, "tiers": [[None, 0.001]]}
    close(provider_cost(flat, 25000e9, 10000e9, 2)["total"], 35.0, "per-host allowance")

    # Memory is 100 MiB + servers x 0.5 x (1 + 11) MiB, so it reaches 700 MiB at 100 servers.
    close(crossing(v, lambda x: x["memory"], 700 * MIB), 100, "threshold crossing")
    # Enrolling all passes the 10 s deadline when servers x 0.5 x 21 ms = 10 s: 952.4 servers.
    close(crossing(v, lambda x: x["enroll_all_s"], 10), 10 / 0.5 / 0.021, "deadline crossing")
    # The updater passes 120 s when 2 + 0.9 x servers x 0.5 x 21 ms = 120: 12,486.8 servers.
    close(crossing(v, lambda x: x["updater_needs_s"], 120), 118 / 0.9 / 0.5 / 0.021, "updater crossing")
    # The measured bounds, 1,000 and 2,000 online, at half the servers online: 2,000 and 4,000 claimed.
    low, high = crossing(v, lambda x: x["control"], (1000, 2000))
    close(low, 2000, "measured restart bound, recovered")
    close(high, 4000, "measured restart bound, failed")
    print(f"check: ok ({count[0]} hand-computed values)")


def main():
    here = os.path.dirname(os.path.abspath(__file__))
    ap = argparse.ArgumentParser(description="Growth and cost model of the Cloudfield edge.")
    ap.add_argument("assumptions", nargs="?", default=os.path.join(here, "assumptions.json"))
    ap.add_argument("--scenario", choices=SCENARIOS, default="expected")
    ap.add_argument("--set", action="append", default=[], metavar="name=value",
                    help="override one input in every scenario; repeatable")
    ap.add_argument("--hurts", action="store_true", help="print the where-it-first-hurts table for all scenarios")
    ap.add_argument("--check", action="store_true", help="run the self-test and exit")
    args = ap.parse_args()
    if args.check:
        check()
        return
    overrides = {}
    for item in args.set:
        name, sep, value = item.partition("=")
        if not sep:
            raise SystemExit(f"--set {item}: want name=value")
        try:
            overrides[name] = float(value)
        except ValueError:
            raise SystemExit(f"--set {item}: {value!r} is not a number")
    doc = load(args.assumptions)
    if args.hurts:
        hurts(doc, overrides)
    else:
        report(doc, args.scenario, overrides, args.assumptions)


if __name__ == "__main__":
    main()
