#!/usr/bin/env python3
"""Count sessions that lost their agent or sandbox, by cause.

Usage: sudo python3 count-interruptions.py [--days 30] [database]

Opens the server's database read-only while the server runs. Prints counts
and dates only: no session, member, workspace or project is named, and a
cause this script does not know is counted, never printed.
"""
import argparse
import json
import os
import re
import sqlite3
import sys
import time
from collections import defaultdict
from pathlib import Path

NOTE = "Session interrupted: "
SIG = r"signal \d+( \(SIG[A-Z0-9]+\))?"
SANDBOX = re.compile(
    r"(Host out-of-memory killer \(oom-kill\); )?(VM file service stopped; |VM powered off; )?"
    rf"(VM stopped; cause unknown|Cloud Hypervisor killed by {SIG}|Cloud Hypervisor exited with code \d+"
    rf"|VM monitor killed by {SIG}|VM monitor exited with code \d+; cause unknown)"
    r"|Guest requested a reboot; cause unknown|Guest kernel panic stopped the VM"
    r"|Remote VM or main process exited with code 255; cause unknown"
    r"|Docker recorded an out-of-memory kill \(exit code -?\d+, OOMKilled=true\)\."
    r"|Docker reported exit code -?\d+\. The cause is unknown\."
    r"|The runtime reported status -?\d+\. The cause is unknown\."
    r"|The sandbox disappeared without an exit status\. The cause is unknown\.")
AGENT = re.compile(
    r"The agent connection closed\. Its exit status is unknown\."
    r"|The agent exited with code -?\d+\."
    r"|The agent was killed by signal \d+\. The cause is unknown\."
    r"|Agent killed: (guest ran out of memory|session memory limit reached) \(signal 9\)"
    r"|Cloudfield could not reattach to the agent after (the server restarted|the session woke)\."
    r"|Another process attached to the agent's keeper"
    r"|The connection to the Codex app-server closed\. The cause is unknown\.")
# All a dead sandbox can leave as a loss of the agent's own.
CUT_OFF = ("The agent connection closed. Its exit status is unknown.",
           "The connection to the Codex app-server closed. The cause is unknown.")
QUIT = "The agent exited with code 0."
SANDBOX_ENDED = ("Sandbox stopped: ", "server restarted")
NOT_RUNNING = "agent not running: "  # only a terminal agent, which a person can quit
AGENT_DOWN = (NOT_RUNNING, "enhanced session ended: ", "enhanced session failed: ", "codex app-server unavailable: ")
MINUTE = 60 * 10**9
SAME_LOSS = 5 * MINUTE  # one VM death also cuts the agent's connection
BATCH = 50_000  # events per read, so no read holds up the server's checkpoints


def first_seq(db, since, top):
    """The first event at or after since; events are stored in time order."""
    lo, hi = 1, top + 1
    while lo < hi:
        mid = (lo + hi) // 2
        row = db.execute("SELECT ts FROM events WHERE seq >= ? ORDER BY seq LIMIT 1", (mid,)).fetchone()
        if row is None or row[0] >= since:
            hi = mid
        else:
            lo = mid + 1
    return lo


def read(db, start, top):
    """Losses {kind: [(run, ts, cause)]} and the statuses that end a session or its agent {run: [(ts, reason)]}."""
    losses, status = defaultdict(list), defaultdict(list)
    for lo in range(start, top + 1, BATCH):
        span = (lo, min(lo + BATCH - 1, top))
        notes = db.execute(
            "SELECT run_id, ts, payload FROM events INDEXED BY idx_events_type"
            " WHERE type = 'workspace.timeline' AND seq BETWEEN ? AND ?"
            " AND instr(payload, 'Session interrupted: ') ORDER BY seq", span).fetchall()
        for run, ts, payload in notes:
            p = json.loads(payload)
            text = p.get("message", "")
            if p["kind"] != "note" or not text.startswith(NOTE):
                continue
            cause = text[len(NOTE):].split("\n", 1)[0]
            if SANDBOX.fullmatch(cause):
                losses["sandbox"].append((run, ts, cause))
            elif m := AGENT.match(cause):
                losses["agent"].append((run, ts, m[0]))
            else:
                losses["unknown"].append((run, ts, ""))
        changes = db.execute(
            "SELECT run_id, ts, payload FROM events INDEXED BY idx_events_type"
            " WHERE type = 'run.status' AND seq BETWEEN ? AND ? ORDER BY seq", span).fetchall()
        for run, ts, payload in changes:
            reason = json.loads(payload).get("reason", "")
            if reason.startswith(SANDBOX_ENDED + AGENT_DOWN):
                status[run].append((ts, reason))
    return losses, status


def fold(agent, sandbox):
    """Drop the lost connection a dead sandbox caused: that is one loss."""
    deaths = defaultdict(list)
    for run, ts, _ in sandbox:
        deaths[run].append(ts)
    return [(run, ts, cause) for run, ts, cause in agent
            if cause not in CUT_OFF or not any(abs(ts - at) <= SAME_LOSS for at in deaths[run])]


def followed(losses, status, reasons, within):
    """The losses such a status follows in time, before the session's next loss."""
    out, later = set(), {}
    for loss in reversed(losses):
        run, ts, _ = loss
        until = min(ts + within, later.get(run, ts + within))
        if any(ts <= at < until and why.startswith(reasons) for at, why in status[run]):
            out.add(loss)
        later[run] = ts
    return out


def day(ts):
    return time.strftime("%Y-%m-%d", time.gmtime(ts / 1e9))


def moments(times):
    """Losses with no 5 minute gap between them are one moment: one host fault can end many VMs."""
    times = sorted(times)
    return sum(1 for i, t in enumerate(times) if i == 0 or t - times[i - 1] > SAME_LOSS)


def sessions(losses):
    return len({run for run, _, _ in losses})


def table(title, losses, needed):
    print(f"\n{title}")
    if not losses:
        print("  none")
        return
    by = defaultdict(list)
    for e in losses:
        by[e[2]].append(e)
    rows = sorted(by.items(), key=lambda kv: -sessions(kv[1])) + [("TOTAL", losses)]
    print("  sessions  needed a person  losses  moments  last        cause")
    for cause, es in rows:
        print(f"  {sessions(es):8}  {sessions(needed.intersection(es)):15}  {len(es):6}"
              f"  {moments(e[1] for e in es):7}  {day(max(e[1] for e in es))}  {cause}")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--days", type=int, default=30)
    ap.add_argument("database", nargs="?")
    args = ap.parse_args()
    path = args.database or next(
        (p for p in ("/var/lib/aether/cloudfield.db", "/var/lib/aether/aether.db", "/var/lib/cloudfield/cloudfield.db")
         if os.path.exists(p)), None)
    if path is None:
        sys.exit("no database found; run with sudo, or name the file: count-interruptions.py <data-dir>/cloudfield.db")
    db = sqlite3.connect(Path(path).resolve().as_uri() + "?mode=ro", uri=True, timeout=5, isolation_level=None)
    db.execute("PRAGMA query_only = 1")
    now = time.time_ns()
    since = now - args.days * 86400 * 10**9
    top = db.execute("SELECT COALESCE(MAX(seq), 0) FROM events").fetchone()[0]
    start = first_seq(db, since, top)
    losses, status = read(db, start, top)
    started = db.execute("SELECT COUNT(*) FROM runs WHERE spare = 0 AND created_at >= ?", (since,)).fetchone()[0]
    # The server removes an unused spare session with no actor.
    deleted = db.execute("SELECT COUNT(DISTINCT run_id) FROM events INDEXED BY idx_events_type"
                         " WHERE type = 'run.deleted' AND seq BETWEEN ? AND ? AND actor_id <> ''", (start, top)).fetchone()[0]
    db.close()

    sandbox, unknown = losses["sandbox"], losses["unknown"]
    agent = fold(losses["agent"], sandbox)
    # A dead sandbox also ends its agent, so it closes an earlier agent loss's wait for a status.
    both = sorted(losses["agent"] + sandbox, key=lambda e: e[1])
    quits = {e for e in followed(both, status, NOT_RUNNING, SAME_LOSS) if e[2] == QUIT}
    agent = [e for e in agent if e not in quits]
    ended = followed(sandbox, status, SANDBOX_ENDED, 60 * MINUTE)
    first = min((e[1] for es in losses.values() for e in es), default=None)

    print(f"{day(since)} to {day(now)} UTC. First recorded cause: {day(first) if first else 'none'}.")
    print(f"\nSessions a dead sandbox left waiting for a person: {sessions(ended)}")
    print(f"Sessions started: {started} (1 in 200 is {started / 200:g})")
    print("  A session started before this period that died in it is in the first number only.")
    print("  A subsession inside its parent's sandbox is in the second number only.")
    print(f"  Deleted sessions are in neither: {deleted} were deleted.")
    table("Sandbox died (VM or container)", sandbox, ended)
    table("Agent died, its sandbox did not (failed starts included, one loss per try)", agent,
          followed(both, status, AGENT_DOWN, SAME_LOSS))
    print(f"\nCauses this script does not know, in no number above: {len(unknown)} losses in {sessions(unknown)} sessions."
          + (" Add them to its list before using the numbers." if unknown else ""))
    print(f"Terminal agents that exited with code 0, not counted as losses: {len(quits)}. Usually a person quit them.")


if __name__ == "__main__":
    main()
