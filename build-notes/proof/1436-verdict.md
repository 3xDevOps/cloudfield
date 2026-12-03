PASS

Pull request #1436, branch `mm-1a-store` at ad0be9854, on a one-machine
Cloudfield server for session VMs (`<server>`), mock agents, 2026-12-03.
Main build: b3207e1d2 (the branch's merge base), so the update held only the
pull request's four files.

Shown:
- Update from main (schema 125) to the branch (schema 126) the way a build is
  replaced: database copied with the server stopped, server and client
  binaries replaced, unit started. `schema_migrations` has 126 once.
- `runs` gained `machine TEXT NOT NULL DEFAULT ''` and
  `vm_generation INTEGER NOT NULL DEFAULT 0`; `visible_runs` shows both
  without a change to the view (`SELECT rowid, *`).
- `select count(*) from runs where machine <> '' or vm_generation <> 0`:
  column absent on main ("no such column: machine"); 0 after the update and
  0 after the drive, in `runs` and in `visible_runs`.
- Every session kept its state across the update and 3 restarts: W working
  with its terminal output going on (ticks 554 to 559 over 5 s), S asleep
  and it woke (`cloudfield resume`, then `cloudfield ssh` answered), C1
  closed and it reopened as C2 had on main.
- On the branch: a new launch, its sleep after 330 s idle (as on main), a
  wake, a close. `cloudfield sessions` and `cloudfield-server status` read
  as on main.
- Journal: no WARN or ERROR line on the branch that main did not print.
- Restore: server stopped, database copy and main binaries put back, started,
  active, schema 125, sessions as in the copy.

Restart timings (systemctl to a client call answered / to the journal line
`scheduler: recovery: sessions done`, with 2 sessions to recover):
- main:   0.21/0.14, 0.19/0.14, 0.19/0.13 s
- branch: first start with the migration 0.16/0.10 s; restarts 0.18/0.13,
  0.18/0.12, 0.16/0.12 s
- after restore on main: 0.15/0.10 s

Not shown:
- A migration log line: the server prints none; the database shows it.
- Nothing person-visible was expected new; nothing new was seen.
- Whether the drive's session N (launched on the branch, after the database
  copy) left files under the data directory after the restore beyond
  `checkouts/`, where none were found; the restored database does not know it.
- Recovery with many sessions: 2 active sessions only.

Left on the server: main build b3207e1d2 and the database copy; this proof's
sessions closed; the spike's results under ~cf/spike/ untouched.
