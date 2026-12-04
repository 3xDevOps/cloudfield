# #1660 on the test server: transcript (second attempt)

Branch `feat/host-holds` at c86cf5276, `origin/main` 84ea0fb1b, test
server `<server>`, 2026-12-04 04:17-05:03 UTC. Run from the lead's sandbox
with `/tmp/mm/verify/1660-scripts/run-1660e.sh <outdir> 84ea0fb1b...`;
every step is `unit.sh <outdir> <step>` (remote.sh on the machine as `cf`
in a transient unit) and stops the run if the unit fails. Full output in
raw/out/<step>/, the runner's log in raw/runner-e.log.

## Step 1: baseline, main rebuilt

`remote.sh baseline 84ea0fb1b...` (raw/out/baseline/steps.log):

```
schema before the main rebuild: 128
rebuilt and installed main at 84ea0fb1bec6...; schema now 128
W Working; S asleep; C1, C2 closed, C2 reopened on main and closed
main-drive: N asleep, woke (ssh: awake), closed
main-restart-1 restart client_answers=0.39s recovery_done=0.27s recovery_took=67ms
main-restart-2 restart client_answers=0.50s recovery_done=0.32s recovery_took=41ms
main-restart-3 restart client_answers=0.35s recovery_done=0.21s recovery_took=36ms
```

## Local VM sessions on main

`remote.sh vmlife main` (raw/out/vmlife-main/results.txt). V1-3: launch,
command, sleep, wake. Z1-3: launch, command, sleep, close asleep, reopen.

```
V1-main launch_call=1.97s command=0.51s save=16.98s memory_saved=1 wake resume_call=1.84s ssh=0.77s
Z1-main launch_call=2.28s command=0.51s save=12.96s memory_saved=1 close_asleep closed_after=5.33s reopen ssh_answers_after=5.50s
V2-main launch_call=2.66s command=0.81s save=16.74s memory_saved=1 wake resume_call=2.08s
Z2-main launch_call=3.15s command=1.11s save=12.97s memory_saved=1 close_asleep closed_after=5.33s reopen 5.91s
V3-main launch_call=3.71s command=0.92s save=14.96s memory_saved=1 wake resume_call=1.77s
Z3-main launch_call=4.40s command=1.01s save=18.87s memory_saved=1 close_asleep closed_after=5.11s reopen 5.86s
```

`save` is the VM unit's `Deactivated successfully` time less the session's
`asleep since` (set when the sleep starts, before the save).

## Close within 2 s of the launch, main

`remote.sh bootclose main`: the launch runs in the background, the new id
is read from the database, the close is retried every 0.2 s.

```
K1-main close_issued=0.10s status_at_close=[Provisioning] refused_tries=9
  first_refusal=[cloudfield: rpc error -32002: scheduler: invalid session state transition:
  session run-<id> is still provisioning] closed_after=3.58s reason=[closed; retained container]
K2-main 0.09s, 9 refusals, closed_after=3.49s
K3-main 0.10s, 10 refusals, closed_after=3.61s
+5 s and +30 s: unit active, VM directory present, checkout present
```

## Before the update

```
newfiles main: 280 paths written since the baseline (run ids folded); generations/journal files 0; hostvm/hostcall journal lines 0
datadir before-update: path list kept
```

## Step 2: update to the branch

`remote.sh update feat/host-holds` (raw/out/update/):

```
branch feat/host-holds at c86cf52762805f31... merged onto main 84ea0fb1bec6...: cefa609245a1...
 docs/machines.md 17, internal/hostvm/hostvm.go 150, hostvm_test.go 248,
 internal/runtime/vm/host.go 41, host_test.go 68, kvm_host_test.go 50, lifecycle.go 32
server stopped; database copied to /var/lib/aether/verify/db-main/
branch-first-start start client_answers=0.33s recovery_done=0.18s recovery_took=44ms
branch-restart-1 restart client_answers=0.44s recovery_done=0.24s recovery_took=42ms
branch-restart-2 restart client_answers=0.44s recovery_done=0.25s recovery_took=43ms
branch-restart-3 restart client_answers=0.44s recovery_done=0.25s recovery_took=43ms
migration lines: none; schema 128; .schema runs identical
```

`nm.sh` (raw/nm.txt):

```
main-bin/aether-server  sha256 d9883601ab13...: internal/hostvm 0, internal/hostcall 0, runtime/vm.(*Host) 0
installed (branch)      sha256 1c51a3fdadd0...: internal/hostvm 0, internal/hostcall 0, runtime/vm.(*Host) 0
```

## Step 3: drive on the branch

`remote.sh drive branch-drive noN` (N's launch, sleep, wake and close are
in vmlife):

```
W working: ticks.log tick 1132 then 5 s later tick 1138
wake S: session run-<S> needs-attention; S after wake: Waiting; ssh: awake
reopen C1: session run-<C1> running; C1 after reopen: Working; closed again
```

## Local VM sessions on the branch

```
V1-branch launch_call=2.35s command=0.70s save=14.90s memory_saved=1 wake resume_call=1.88s
Z1-branch launch_call=3.53s command=0.65s save=14.87s memory_saved=1 close_asleep 4.73s reopen 5.67s
V2-branch launch_call=3.40s command=1.04s save=14.91s memory_saved=1 wake resume_call=2.08s
Z2-branch launch_call=4.21s command=1.17s save=12.84s memory_saved=1 close_asleep 5.21s
  reopen: rpc error -32603: runtime: the host could not start the container now: vm runtime:
  VM run-<Z2> failed to boot: mount volumes: mount home 3 at /root/.gemini/oauth_creds.json:
  interrupted system call   (#1509)
V3-branch launch_call=5.40s command=1.63s save=15.85s memory_saved=1 wake resume_call=1.64s
Z3-branch launch_call=5.71s command=2.32s save=15.86s memory_saved=1 close_asleep 4.82s reopen 5.31s
```

## Close within 2 s of the launch, branch

```
K1-branch close_issued=0.11s Provisioning, 10 refusals, closed_after=3.65s
K2-branch 0.10s, 9 refusals, closed_after=3.47s
K3-branch 0.10s, 9 refusals, closed_after=3.49s
+5 s, +30 s, and 2 min later (leftovers-branch): unit active, VM directory present, checkout present
```

## After the branch's drive

```
newfiles branch: 264 paths written since the update; generations/journal files 0; hostvm/hostcall journal lines 0
datadir diff before-update -> after-branch: only session refs and reflogs, git objects,
  scheduler/run-terminals and development-closed sidecars, runtime/bin/aether-server-1c51a3fd...
  and vm/images/helpers/1c51a3fd... (named by the new server binary's sha256)
```

## KVM and -race tests, as root

`kvm-1660.sh cefa609245a1...` through bg.sh (raw/kvm/1660/steps.log):

```
tests matching the pattern: TestKVMGuestConsoleFloodStaysBounded TestKVMEndKillsAFrozenVMAtOnce
  TestKVMEndCutsABootStuckInItsSetupScript TestKVMColdMemoryReturnsToTheHost
  TestKVMABootedVMHoldsUnderAStartsMemory TestKVMSaveOfAFullVMNeverReachesTheUnitsMemoryLimit
  TestKVMAResumeAfterASnapshotGivesTheUnitItsMemoryLimitBack
  TestKVMASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain TestKVMGuestFullOfMemoryKeepsItsVM
vm units before stop: 9
aether-server stopped: inactive
server's VM units stopped; active left: 0; cgroups in aether.slice: []; cgroup.subtree_control: []
kvm run 1 in 213s: 9 pass, 0 fail, 0 skip; exit=0
kvm run 2 in 219s: 9 pass, 0 fail, 0 skip; exit=0
kvm run 3 in 216s: 9 pass, 0 fail, 0 skip; exit=0
  kvm_host_test.go:39: end took 8.64ms / 8.60ms / 8.05ms
  kvm_host_test.go:47: after end: unit active false, exited true, exit code 137
  kvm_host_test.go:81: end took 980.9ms / 960.0ms / 911.0ms
  kvm_host_test.go:87: boot returned vm runtime: VM run-host-stuck stopped while booting
race run 1 in 62s: 53 pass, 0 fail, 0 skip, 0 races; ok internal/hostvm 3.469s ok internal/hostcall 50.010s
race run 2 in 51s: 53 pass, 0 fail, 0 skip, 0 races
race run 3 in 50s: 53 pass, 0 fail, 0 skip, 0 races
aether-server started again: active after 1s; scratch XFS and worktree removed
```

## Step 5: restore and check

```
database copy and main binaries restored; source at 84ea0fb1bec6...
restore-start start client_answers=0.33s recovery_done=0.16s recovery_took=8ms
schema 128; server and client cmp equal to main-bin; source clean
W ticks.log: cloudfield: ssh into run-<W>: scheduler: the session has no live environment:
  the session is interrupted and its sandbox is gone      (its VM unit was stopped for the KVM tests)
warnings since restore: the aether/browser:test image warning only
W and S closed; open sessions: 0
```
