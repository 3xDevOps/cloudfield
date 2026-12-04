PASS

Pull request #1660, branch `feat/host-holds` at c86cf52762805f31 (main
merged in by the builder), merged onto `origin/main` 84ea0fb1bec6c371 on the
machine as cefa609245a1 (clean; diff: docs/machines.md, internal/hostvm
two files, internal/runtime/vm four files). Main build: 84ea0fb1b rebuilt
from source (schema 128 before and after). One-machine test server for
session VMs (`<server>`), mock agents, 2026-12-04 04:17-05:03 UTC. Details
in transcript.md, outputs in raw/out/ and raw/kvm/1660/. The first attempt
(branch at bbfa7ef78, which conflicted with main) is in attempt1/; its two
main runs are used below for main's spread.

The lead changed two rules for this run: no 25% bar (a finding is a step
slower in every run by more than main's spread), and the server's VM units
stopped before the KVM tests.

## Shown

- Steps 1-3: no migration (schema 128 on both, `.schema runs` identical, no
  migration line). W kept working through the update (tick 1132 to 1138 in
  5 s), S stayed asleep and woke, C1 stayed closed and reopened. Restarts
  below. Journal WARN/ERROR: only the missing `aether/browser:test` image
  warning (22 on main, 19 on the branch), plus 2 recovery warnings for W at
  05:02:09, after the KVM step had stopped W's VM unit (expected; see
  "Not shown").
- hostvm is not in the server: 0 internal/hostvm, internal/hostcall and
  `runtime/vm.(*Host)` symbols in the branch's binary (`go tool nm`, sha256
  1c51a3fdadd0...), as in main's. 0 server journal lines naming hostvm or
  hostcall on either build. No generations or journal file. The data
  directory's new paths after the branch's drive are only session refs,
  git objects, run-terminal and development-closed sidecars, and the
  per-build `runtime/bin/aether-server-<sha>` and `vm/images/helpers/<sha>`
  any new server binary gets (11 and 22 already there from older builds).
- Local VM sessions, seconds, three sessions per step (main run of this
  attempt; main's spread over it and attempt 1's two runs on 4aeec00f5):

| Step | main 84ea0fb1b | main spread (3 runs) | branch |
| --- | --- | --- | --- |
| launch call | 1.97 2.28 2.66 3.15 3.71 4.40 | 1.97-7.56 | 2.35 3.53 3.40 4.21 5.40 5.71 |
| command (`cloudfield ssh echo`) | 0.51 0.51 0.81 1.11 0.92 1.01 | 0.35-1.69 | 0.70 0.65 1.04 1.17 1.63 2.32 |
| sleep: save, memory saved | 16.98 12.96 16.74 12.97 14.96 18.87 | 10.88-19.93 | 14.90 14.87 14.91 12.84 15.85 15.86 |
| wake (resume call) | 1.84 2.08 1.77 | 1.69-2.23 | 1.88 2.08 1.64 |
| close a sleeping one, to Closed | 5.33 5.33 5.11 | 4.07-5.79 | 4.73 5.21 4.82 |
| reopen, to `ssh` answering | 5.50 5.91 5.86 | 4.53-6.65 | 5.67 [failed, #1509] 5.31 |
| close 0.1 s after launch, to Closed | 3.58 3.49 3.61 | 3.49-5.31 | 3.65 3.47 3.49 |

  Every save said "saved to disk with every process". No step is slower in
  every run by more than main's spread. The branch's launches and commands
  sit at the top of main's range (one command, 2.32 s, above it); both
  tend to grow with the number of VMs running as the six launch one after
  another, on both builds.
- Close while booting, both builds the same: `cloudfield close` 0.1 s after
  the launch (status Provisioning) is refused, `rpc error -32002: ...
  session run-<id> is still provisioning`, 9-10 times at 0.2 s; it is then
  accepted and the session is Closed 3.5-3.7 s after the first try. Then:
  unit active (the closed VM's 10-minute linger), VM directory and checkout
  present, at +5 s, +30 s and 2 min, on both builds. Nothing of the branch
  changes the server's close path; `end` is used only by `vm.Host`.
- One reopen on the branch failed to boot: `mount home 3 at
  /root/.gemini/oauth_creds.json: interrupted system call`, the known
  #1509 (the same fault failed a main launch in attempt 1).
- KVM, as root, server stopped and its 9 VM units stopped first (0 left,
  `aether.slice` with no VM cgroup and an empty `cgroup.subtree_control`),
  three runs on cefa609245a1: 9 tests matched
  (TestKVMGuestConsoleFloodStaysBounded, TestKVMEndKillsAFrozenVMAtOnce,
  TestKVMEndCutsABootStuckInItsSetupScript,
  TestKVMColdMemoryReturnsToTheHost,
  TestKVMABootedVMHoldsUnderAStartsMemory,
  TestKVMSaveOfAFullVMNeverReachesTheUnitsMemoryLimit,
  TestKVMAResumeAfterASnapshotGivesTheUnitItsMemoryLimitBack,
  TestKVMASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain,
  TestKVMGuestFullOfMemoryKeepsItsVM); 9 pass, 0 fail each run. Frozen VM
  `end took` 8.6 / 8.6 / 8.0 ms, then exited 137; stuck boot `end took`
  981 / 960 / 911 ms and the boot returned `stopped while booting` 1 ms
  later. (In attempt 1, with the server's VM units left in the slice,
  `TestKVMASaveKeeps...` failed on main for that reason.)
- `go test -count=1 -race -v ./internal/hostvm/... ./internal/hostcall/...`
  on cefa609245a1, three times: 53 pass, 0 fail, 0 races, exit 0.

## Not shown

- `vm.Host` and the holds: nothing in the server calls them, so the real
  server shows only that it behaves as main; the KVM and unit tests drive
  them.
- The KVM tests on main in this attempt (attempt 1 ran 8 on 4aeec00f5).
- W after the restore: the KVM step stopped every VM unit, W's included, so
  in the restored database W was interrupted ("its sandbox is gone"); the
  after-restore check closed it and S. This was the cost of the clean slice.

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.39 s | 0.27 s | 67 ms |
| main | restart 2 | 0.50 s | 0.32 s | 41 ms |
| main | restart 3 | 0.35 s | 0.21 s | 36 ms |
| branch | first start | 0.33 s | 0.18 s | 44 ms |
| branch | restart 1 | 0.44 s | 0.24 s | 42 ms |
| branch | restart 2 | 0.44 s | 0.25 s | 43 ms |
| branch | restart 3 | 0.44 s | 0.25 s | 43 ms |
| main | restore start | 0.33 s | 0.16 s | 8 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back (`cmp` equal), source at 84ea0fb1b,
clean, started, active, schema 128. 0 open sessions.
