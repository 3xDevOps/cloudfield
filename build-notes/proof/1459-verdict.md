PASS

Pull request #1459, branch `mm-1a-scheduler` at 086d82893, merged onto
`origin/main` b38b32453 on the machine (merge c62542649, tree 75bd9a0a8; the
diff main..built is the pull request's 8 files in `internal/scheduler`). Main
build: b38b32453. Main had moved past the merge base by #1255 (a breaking VM
change), so the branch alone would have rolled that back; merging onto main
tests the change as it would land. One-machine server for session VMs
(`<server>`), mock agents, 2026-12-03 06:15-06:43 UTC.

Shown (BRIEF.md steps 1-5):
- Baseline on main: W working, S asleep, C1/C2 closed (C2 reopened on
  main), launch/sleep (330 s)/wake/close, 3 timed restarts.
- Update: database copied with the server stopped, server and client
  replaced (client differs only by its build), unit started. No migration
  line; schema stays 126 (one row per version); `.schema runs` identical.
- After the update and 3 restarts: W working with output going on
  (tick 760 to 766 over 5 s), S asleep and it woke, C1 closed and reopened;
  new launch, sleep after 335 s, wake, close. Status and session list read
  as on main. Journal: no WARN/ERROR line on the branch that main lacked
  (both print the same missing `aether/browser:test` image warning).
- Restore: server stopped, database copy and main binaries put back, source
  at b38b32453, started, active, schema 126; after-restore check clean.

Shown (brief items a-c):
- a. Same commands, same outcome on main and on the branch:
  `cloudfield kill` on a working session ends it (`abandoned|killed`); a
  subsession started from inside its parent (`aether-internal subsession
  start --harness fake --mode standard`) ends `completed` with `stopped by
  parent session <id>` 5 s after `cloudfield kill <parent>`; a session closed
  with its sandbox kept survives a restart (`Closed (asleep)`, `retained
  container`) and reopens (`Working`, `cloudfield ssh` answers).
- b. `select count(*) from runs where machine <> ''` was 0 in every snapshot
  and step on both builds, except while (c) had set it on purpose (1, then 2),
  and 0 after each put-back.
- c. Branch, ended row C2 (machine='host-a', server stopped): `recovery:
  sessions done sessions=2` printed; the row equal apart from machine; the
  sidecar checksum (1403acab...) and checkout metadata checksum unchanged;
  no journal line names it. Branch, working row A: still `running` and
  listed `Working`; its VM unit active, not frozen; recovery counted 2
  sessions (W, S) and never named A; one tick a second throughout;
  `cloudfield kill` refused with
  `aether: rpc error -32603: stop session run-6wx3r916d4: it is on machine "host-a", and this server cannot stop a session on another machine`
  (exit 1), row and VM unchanged after it. Both rows put back with the
  server stopped: C2 `Closed (asleep)` with `retained container`, A
  `Working` with ticks continuing, W working.
- Main, same ended-row case: main ignores the column; row, sidecar,
  checkout and VM were unchanged after its start and it listed the row
  `Closed (asleep)` as before. Main's in-memory adoption of the row is not
  visible from outside, so "main treats it as its own" was not shown
  beyond that listing.

Observed difference, not a failure: while machine was set on the branch,
`cloudfield sessions` listed C2 as `Closed` instead of `Closed (asleep)`
(main listed `Closed (asleep)`); after the put-back the branch lists
`Closed (asleep)` again. I read it as the branch not taking the row up, but
did not trace where the label comes from.

Not shown:
- A's checkout is the running VM's `disk.qcow2` overlay; its metadata
  checksum changed because the guest kept writing, so "checkout unchanged"
  is shown for the ended row only, as the brief asks.
- The sweeps that run on a period (checkout hold sweep, spare removal) were
  not waited for beyond 60 s after each start; only what a start runs was
  observed.

Restart timings (systemctl to a client call answered / to `scheduler:
recovery: sessions done` / the server's took=), 2 sessions to recover:

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.27 s | 0.18 s | 38 ms |
| main | restart 2 | 0.20 s | 0.13 s | 34 ms |
| main | restart 3 | 0.21 s | 0.14 s | 33 ms |
| branch | first start | 0.18 s | 0.12 s | 36 ms |
| branch | restart 1 | 0.21 s | 0.14 s | 23 ms |
| branch | restart 2 | 0.22 s | 0.15 s | 39 ms |
| branch | restart 3 | 0.21 s | 0.12 s | 27 ms |
| branch | start, ended row elsewhere | 0.20 s | 0.12 s | 35 ms |
| branch | start, working row elsewhere | 0.20 s | 0.10 s | 34 ms |

Machine left on main b38b32453 with the database copy from before the
update; lock released; see /tmp/mm/host2.state.
