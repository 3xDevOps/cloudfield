"""EXPLAIN QUERY PLAN of SignIn's login release (internal/edge/store/accounts.go:35-37)
on the accounts table of migration 1 (internal/edge/store/edgestore.go:157-168), in an
in-memory database with Python's own SQLite (not the modernc build the edge uses)."""
import sqlite3

db = sqlite3.connect(":memory:")
db.execute("""CREATE TABLE accounts (
	id INTEGER PRIMARY KEY, public_id TEXT NOT NULL UNIQUE, provider TEXT NOT NULL,
	subject TEXT NOT NULL, email TEXT NOT NULL, login TEXT NOT NULL, name TEXT NOT NULL,
	created_at INTEGER NOT NULL, identity_at INTEGER NOT NULL, UNIQUE (provider, subject))""")
db.executemany("INSERT INTO accounts VALUES (?,?,?,?,?,?,?,?,?)",
               [(i, "p%d" % i, "github", str(i), "e", "user%d" % i, "n", 0, 0) for i in range(1000)])
plan = lambda: [print(r) for r in db.execute("EXPLAIN QUERY PLAN UPDATE accounts SET login = '' WHERE provider = ? AND lower(login) = lower(?) AND subject <> ?", ("github", "user5", "5"))]
print("before ANALYZE (the edge never runs ANALYZE):"); plan()
db.execute("ANALYZE")
print("after ANALYZE:")
print("sqlite", sqlite3.sqlite_version)
for row in db.execute("EXPLAIN QUERY PLAN UPDATE accounts SET login = '' WHERE provider = ? AND lower(login) = lower(?) AND subject <> ?",
                      ("github", "user5", "5")):
    print(row)
