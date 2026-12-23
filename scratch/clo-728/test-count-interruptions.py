#!/usr/bin/env python3
"""Check count-interruptions.py against a database made by a checkout's migrations.

Usage: python3 test-count-interruptions.py [checkout]   (default /workspace, only read)

Every expected number below was worked out by hand from the rows.
"""
import hashlib
import json
import os
import re
import sqlite3
import subprocess
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = sys.argv[1] if len(sys.argv) > 1 else "/workspace"
MIGRATE = '''package main

import (
	"os"

	"github.com/3xDevOps/cloudfield/internal/store"
)

func main() {
	db, err := store.Open(os.Args[1])
	if err == nil {
		err = db.Close()
	}
	if err != nil {
		panic(err)
	}
}
'''
PANIC = "Guest kernel panic stopped the VM"
HOST_OOM = "Host out-of-memory killer (oom-kill); Cloud Hypervisor killed by signal 9 (SIGKILL)"
AGENT_OOM = "Agent killed: session memory limit reached (signal 9)"
CONNECTION = "The agent connection closed. Its exit status is unknown."
CODEX = "The connection to the Codex app-server closed. The cause is unknown."
QUIT = "The agent exited with code 0."
FAILED = "The agent exited with code 1."
SECRET = "PRIVATE-TEXT"
SESSION = "private-session-"
ENDED = "enhanced session ended: the agent stopped"
MINUTE, DAY = 60 * 10**9, 86400 * 10**9
NOW = time.time_ns()

# (days ago, minutes after that, session, loss) or (..., session, status, reason).
ROWS = [
    # Rule 1: revived at 0, dies again at 30 and ends. The panic needed nobody.
    (10, 0, "twice", PANIC + "\nKernel panic - not syncing: " + SECRET),
    (10, 30, "twice", HOST_OOM), (10, 31, "twice", "run.status", "Sandbox stopped: " + HOST_OOM),
    # Revived, and no status ends it.
    (9, 0, "revived", PANIC), (9, 1, "revived", "run.status", "turn ended"),
    # The end came more than an hour later, for another reason.
    (9, 0, "later", PANIC), (9, 61, "later", "run.status", "server restarted"),
    # The session ends three minutes after its agent's connection drops: one loss.
    (8, 0, "cut", CONNECTION), (8, 0.1, "cut", "run.status", ENDED),
    (8, 3, "cut", PANIC), (8, 4, "cut", "run.status", "server restarted: container exited 255"),
    (8, 0, "cut-codex", CODEX), (8, 1, "cut-codex", PANIC),
    # Rule 2: the memory kill at 40 is a loss of its own; the VM's death at 44 is
    # what left the agent down, so the kill needed nobody.
    (7, 40, "oom", AGENT_OOM + "\nMemory cgroup out of memory: Killed process 7 (" + SECRET + ")"),
    (7, 43.9, "oom", CONNECTION), (7, 43.95, "oom", "run.status", ENDED), (7, 44, "oom", PANIC),
    # A dropped connection with a living sandbox stays a loss.
    (7, 0, "dropped", CONNECTION), (7, 0.1, "dropped", "run.status", ENDED),
    # Rule 3: a person quits a terminal agent; an Enhanced agent exits with 0 and stays down.
    (6, 0, "quit", QUIT), (6, 0.1, "quit", "run.status", "agent not running: the agent exited with code 0"),
    (6, 0, "zero", QUIT), (6, 0.1, "zero", "run.status", ENDED),
    # Rule 4: three failed starts are three losses and one session.
    *[row for m in (0, 1, 2) for row in (
        (5, m, "starts", FAILED), (5, m + 0.1, "starts", "run.status", "enhanced session failed: open"))],
    # A cause the script does not know is counted and never shown.
    (4, 0, "unknown", "New cause " + SECRET), (4, 1, "unknown", "New cause " + SECRET),
    # Outside the default 30 days.
    (35, 0, "old", PANIC), (35, 1, "old", "run.status", "Sandbox stopped: " + PANIC),
]
SANDBOX = {  # cause: sessions, needed a person, losses, moments
    PANIC: (6, 1, 6, 4),  # twice, revived, later, cut, cut-codex, oom; days 10, 9, 8, 7
    HOST_OOM: (1, 1, 1, 1),
    "TOTAL": (6, 2, 7, 5),
}
AGENT = {
    AGENT_OOM: (1, 0, 1, 1),
    CONNECTION: (1, 1, 1, 1),
    QUIT: (1, 1, 1, 1),
    FAILED: (1, 1, 3, 1),
    "TOTAL": (4, 3, 6, 4),
}


def fill(path):
    db = sqlite3.connect(path)
    seq = 0

    def event(ts, run, kind, payload, actor=""):
        nonlocal seq
        seq += 1
        db.execute("INSERT INTO events (seq, id, ts, workspace_id, run_id, actor_id, type, payload)"
                   " VALUES (?, ?, ?, 'ws', ?, ?, ?, ?)", (seq, f"e{seq}", ts, SESSION + run, actor, kind, json.dumps(payload)))

    events = [(NOW - days * DAY + int(m * MINUTE), *rest) for days, m, *rest in ROWS]
    for ts, run, *rest in sorted(events, key=lambda e: e[0]):
        if len(rest) == 2:
            event(ts, run, "run.status", {"to": "needs_attention", "reason": rest[1], "status_seq": 1})
        else:
            event(ts, run, "workspace.timeline", {"kind": "note", "message": "Session interrupted: " + rest[0], "agent_named": True})
    # An agent's report cannot pass for a loss.
    event(NOW - DAY, "report", "workspace.timeline", {"kind": "report", "summary": "Session interrupted: " + PANIC,
                                                      "message": "Session interrupted: " + PANIC})
    # Rule 5: one session a person deleted, two spares the server removed.
    for run, actor in (("gone", "member"), ("spare1", ""), ("spare2", "")):
        event(NOW - DAY, run, "run.deleted", {"extra_workspace_ids": []}, actor)
    # Rule 7: three started in the period; a spare and an older session are not.
    for run, days, spare in (("a", 1, 0), ("b", 2, 0), ("c", 29, 0), ("d", 1, 1), ("e", 31, 0)):
        required = {name: 0 if kind == "INTEGER" else "" for _, name, kind, notnull, default, _ in
                    db.execute("PRAGMA table_info(runs)") if notnull and default is None}
        row = required | {"id": SESSION + run, "created_at": NOW - days * DAY, "spare": spare}
        db.execute(f"INSERT INTO runs ({', '.join(row)}) VALUES ({', '.join('?' * len(row))})", list(row.values()))
    db.commit()
    return db


def table(out, title):
    lines = out.split("\n" + title, 1)[1].split("\n\n", 1)[0].splitlines()[2:]
    rows = [re.fullmatch(r" +(\d+) +(\d+) +(\d+) +(\d+)  \d{4}-\d\d-\d\d  (.+)", line).groups() for line in lines]
    return {cause: tuple(map(int, numbers)) for *numbers, cause in rows}


def digest(path):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


with tempfile.TemporaryDirectory() as tmp:
    source, overlay, path = f"{tmp}/main.go", f"{tmp}/overlay.json", f"{tmp}/cloudfield.db"
    with open(source, "w") as f:
        f.write(MIGRATE)
    # An overlay lets the program import internal/store without a file in the checkout.
    with open(overlay, "w") as f:
        json.dump({"Replace": {f"{REPO}/internal/store/cmd/count-test/main.go": source}}, f)
    subprocess.run(["flock", "/tmp/build.lock", "go", "run", "-overlay", overlay, "./internal/store/cmd/count-test", path],
                   cwd=REPO, check=True)
    server = fill(path)  # held open, as the running server holds it

    def count(*args):
        return subprocess.run([sys.executable, f"{HERE}/count-interruptions.py", *args, path],
                              capture_output=True, text=True, check=True).stdout

    before = digest(path), os.listdir(tmp)
    out = count()
    print(out)
    assert (digest(path), os.listdir(tmp)) == before, "the database or its directory changed"
    assert table(out, "Sandbox died") == SANDBOX, table(out, "Sandbox died")
    assert table(out, "Agent died") == AGENT, table(out, "Agent died")
    for line in ("Sessions a dead sandbox left waiting for a person: 2\n", "Sessions started: 3 (1 in 200 is 0.015)\n",
                 ": 1 were deleted.\n", "no number above: 2 losses in 1 sessions.", "not counted as losses: 1."):
        assert line in out, line
    assert SECRET not in out and SESSION not in out
    longer = count("--days", "42")
    assert table(longer, "Sandbox died")[PANIC] == (7, 2, 7, 5) and "Sessions started: 4 " in longer
    server.close()
print("ok")
