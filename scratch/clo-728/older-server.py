import os, sqlite3, sys, time
p = next(p for p in (*sys.argv[1:], "/var/lib/aether/cloudfield.db", "/var/lib/aether/aether.db", "/var/lib/cloudfield/cloudfield.db") if os.path.exists(p))
db = sqlite3.connect("file:" + p + "?mode=ro", uri=True)
day = lambda t: time.strftime("%Y-%m-%d %H:%M", time.gmtime((t or 0) / 1e9))
print(p, "newest event", day(db.execute("SELECT ts FROM events ORDER BY seq DESC LIMIT 1").fetchone()[0]))
since = time.time_ns() - 30 * 86400 * 10**9
rows = db.execute("SELECT run_id, ts, json_extract(payload, '$.reason') FROM events INDEXED BY idx_events_type WHERE type = 'run.status' AND ts >= ?", (since,)).fetchall()
print("status changes", len(rows))
for k in ("agent exited 255", "agent exited 137", "agent exited ", "server restarted", "agent not running: ", "enhanced session ended: ", "enhanced session failed: ", "Sandbox stopped: "):
    hit = [(r, t) for r, t, why in rows if (why or "").startswith(k)]
    print(f"{len({r for r, _ in hit}):6} sessions  last {day(max((t for _, t in hit), default=0))}  {k}")
