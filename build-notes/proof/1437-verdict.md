PASS

Pull request #1437, branch `feat/host-store` at 7b29e136e, on a one-machine
Cloudfield server for session VMs (`<server>`, the second test server on the
machine "primary"), mock agents, 2026-12-03. Main build: 3155192ae (the
branch's merge base), so the update held only the pull request's 16 files.

Shown:
- Update from main (schema 126) to the branch (schema 127) the way a build is
  replaced: database copied with the server stopped, server and client
  binaries replaced, unit started. `schema_migrations` has 127 once.
- `hosts`, `host_join_codes`, `host_workspaces`, `host_members` and their
  indexes exist after the update (absent on main: "no such table"); all four
  have 0 rows after the update and after the drive.
- Every session kept its state across the update and 3 restarts: W working
  with its terminal output going on (ticks 1117 to 1122 over 5 s), S asleep
  and it woke (`cloudfield resume`, then `cloudfield ssh` answered), C1
  closed and it reopened as C2 had on main.
- On the branch: a new launch, its sleep after 315 s idle (340 s on main), a
  wake, a close. `cloudfield sessions` and `cloudfield-server status` read
  as on main.
- Journal: no WARN or ERROR line on the branch that main did not print.

Restart timings (systemctl to a client call answered / to the journal line
`scheduler: recovery: sessions done`, with 2 sessions to recover):
- main:   0.16/0.11, 0.16/0.12, 0.16/0.11 s
- branch: first start with the migration 0.14/0.09 s; restarts 0.16/0.11,
  0.17/0.12, 0.15/0.10 s

Not shown:
- A migration log line: the server prints none; the database shows it.
- Nothing person-visible was expected new; nothing new was seen.
- Restore to main (step 5): not done, by the lead's instruction; #1471 is
  proved on top of this build. The database copy taken before this update
  was overwritten by the #1471 update's copy (/var/lib/aether/verify/db-main
  now holds the #1437-build database).
- Recovery with many sessions: 2 active sessions only.

Seen on main, outside this pull request: the first S failed to boot on the
main build (`VM ... failed to boot: mount volumes: mount home 3 at
/root/.gemini/oauth_creds.json: interrupted system call`). A replacement S
launched on main ran normally. It happened before the update, so it is not
this pull request's; it is not filed as an issue (once, not reproduced).
