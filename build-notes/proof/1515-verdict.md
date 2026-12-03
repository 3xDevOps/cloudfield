PASS

Pull request #1515, branch `feat/vm-host-api`. Part 1 (KVM tests) ran on
95c01ded1 and again on bbeb43fd6, which the branch moved to during the
proof. Part 2 (the proof on the real server) ran on bbeb43fd6 merged onto
`origin/main` a3e8036d5. a3e8036d5 is also the merge base, so the merge
was a fast-forward and the build held only the pull request's five files
in `internal/runtime/vm`. Main build: a3e8036d5. One-machine test server
for session VMs (`<server>`), mock agents, 2026-12-03 07:25-09:05 UTC.

Part 1, KVM (details in kvm.md; the test server was stopped for each run
because the engine tests share its VM subnet, tap prefix, proxy link and
nft table; it was started again after and answered in 1 s):
- `TestKVMEndKillsAFrozenVMAtOnce` passed 3 of 3 times on 95c01ded1 (0.61,
  0.61, 0.66 s for the whole test) and 3 of 3 on bbeb43fd6 (0.62, 0.61,
  0.61 s). The test fails if `End` of a frozen VM takes over 3 s or the
  state after it is not unit gone, exited, code 137. It prints neither
  number, so "under 3 s, exited 137" is shown by its pass, and the whole
  test (boot, freeze, end) took under 0.7 s.
  `TestKVMFreezeStopsABurstBeforeTheHostRunsOut` passed every time.
- Whole `TestKVM` set: 95c01ded1 56 PASS / 1 FAIL / 11 SKIP; main
  a3e8036d5 55 / 1 / 11; bbeb43fd6 57 / 0 / 11. The only differences are
  the new test and `TestKVMCheckoutLivesOnTheVMDisk`. That test failed on
  95c01ded1 and on main at the same line, a host `git clone` of the
  engine's bare repository (`fatal: failed to copy file to ... No such
  file or directory`), and passed on bbeb43fd6. It is intermittent and not
  caused by the branch; the cause was not traced. No test fails on the
  branch that passes on main.

Part 2, BRIEF.md steps 1-5 (details in transcript.md):
- Baseline on main: W working, S asleep, C1/C2 closed (C2 reopened), and
  N launched, asleep after 335 s, woken, closed. A kill ended K's unit in
  1 s. A parent's kill ended its subsession (`stopped by parent session`).
  A session closed with its sandbox kept survived a restart and reopened.
  Three timed restarts.
- Update: database copied with the server stopped, server and client
  replaced (the client differs only by its build), started. No migration
  line; schema 126, one row per version; `.schema runs` identical.
  `cloudfield-server status` differs only in free memory, free disk and
  the time of its count.
- After the update and 3 restarts: W working (tick 657 to 663 in 5 s), S
  asleep and it woke, C1 closed and it reopened. A new launch went to
  sleep after 315 s, woke and closed. Kill, the parent ending its
  subsession, and keep-sandbox / restart / reopen gave the same outcomes
  as on main; K's and P's units ended 1 s after their kills, as on main.
- `systemctl list-units 'aether-vm-*'` shows the same set on both builds:
  the working session plus closed sessions within main's 10-minute linger
  (`lingerTimeout`), all `populated 1 frozen 0`. Sleeping sessions have no
  unit. Each closed session's unit went 10 min after its close on both
  builds.
- Journal: the only WARN/ERROR line in either period is the same missing
  `aether/browser:test` image warning (`vm runtime: build the browser's
  disk`): 16 times on main, 12 on the branch. There is no new line, and no
  other `vm runtime` line.
- Restore: server stopped, database copy and main binaries put back,
  source at a3e8036d5, started, active, schema 126. The after-restore
  check is clean. Nothing is left of the branch-only sessions (no VM
  directory, checkout, sidecar or unit), and W and S are closed.

Not shown:
- `Host` and `end` have no caller in the server, so the only drive of
  them is the KVM test; the real server shows only that nothing changed.
- The cause of the intermittent `TestKVMCheckoutLivesOnTheVMDisk`
  failure. Main's set was run once.
- `TestKVMASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain`
  ran without `AETHER_VM_TEST_DAEMON_RELOAD` (as docs/testing.md advises on
  a host that runs sessions), on both builds alike.

Restart timings: systemctl to the first answered client call, to
`scheduler: recovery: sessions done`, and the server's own took=. Two
sessions recovered.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.25 s | 0.19 s | 34 ms |
| main | restart 2 | 0.21 s | 0.13 s | 26 ms |
| main | restart 3 | 0.19 s | 0.13 s | 38 ms |
| main | restart (paths) | 0.22 s | 0.15 s | 36 ms |
| branch | first start | 0.18 s | 0.11 s | 32 ms |
| branch | restart 1 | 0.22 s | 0.13 s | 34 ms |
| branch | restart 2 | 0.20 s | 0.13 s | 36 ms |
| branch | restart 3 | 0.21 s | 0.13 s | 29 ms |
| branch | restart (paths) | 0.21 s | 0.17 s | 40 ms |
| main | restore start | 0.19 s | 0.14 s | 56 ms |

The machine is left on main a3e8036d5 with the database copy from before
the update. Lock released; see /tmp/mm/host2.state.
