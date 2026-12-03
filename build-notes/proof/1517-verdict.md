PASS

Pull request #1517, branch `feat/host-calls` at 12fd609df (rebased; merge
base with main 14fb5e97e; pull request base `main`), merged with
`origin/main` 85ed6cddd on the machine in the local branch `verify-1517`
(merge 694d6268f, clean, never pushed), `go build` of server and client.
Baseline: `origin/main` 85ed6cddd rebuilt and installed (main had moved
from 276d2a449 by #1469 and #1518). The first try, on 2604539f2 before the
rebase, conflicted with main (raw/merge-tree-before-rebase.txt).

Shown (transcript.md, raw/out/):
- Migration ran once: `schema_migrations` 126|1, 127|1, 128|1 after the
  update and after the drive; `host_ops` exists (table and its two
  indexes, as in the diff) with 0 rows after the update and after the
  drive; no other schema change (`runs` schema identical, host tables
  otherwise identical); `pragma integrity_check` ok.
- `select machine, vm_generation from runs order by created_at desc limit
  3`: '' and 0 for all three, after the update and after the drive (whose
  new session N is the newest row); 0 runs with a machine or generation.
- Journal since the update: 0 lines matching
  `host.?call|host_ops|host op|hostcall|hostproto`; no new warning or error
  line against main's journal (`comm -13` empty).
- One machine as before: W kept working across the update (ticks
  continuing), S asleep then woke, C1 closed then reopened, a new session
  launched, slept (335 s; 340 s on main), woke and closed.

Restart timings (client_answers / recovery_done; recovery took):
- main restarts: 0.24/0.18 (39ms), 0.18/0.13 (26ms), 0.18/0.13 (28ms)
- branch first start 0.16/0.11 (22ms); restarts 0.17/0.12 (21ms),
  0.18/0.13 (26ms), 0.18/0.12 (29ms)
- restore start on main: 0.16/0.11 (32ms)

Restore: server back on main 85ed6cddd with the database copy taken right
before the update (schema 127, no `host_ops`), W and S closed.

Not shown / differences:
- The server writes no journal line when it migrates, so "ran once" rests
  on `schema_migrations` (one row for 128), not on the journal.
- The runner, journal and protocol themselves: nothing calls them on a
  server; shown only that they stay unused.
- One warning in every journal, main's too: `build the browser's disk
  image=aether/browser:test ... No such image`.
