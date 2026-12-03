# Root tests for feat/host-freeze on the test server machine "primary"

Commit: be4a14542 (`feat(server): freeze a host's session VMs when it loses its primary`), detached worktree `f1-wt` under the build directory, removed afterwards. Raw outputs: /tmp/mm/verify/F1/raw/. Scripts: /tmp/mm/verify/F1/scripts/.

## Safety read of the kvm tests (before running)

Files: `internal/hostfreeze/kvm_freeze_test.go`, `internal/serversetup/hostunit_kvm_test.go`.

- No line touches `aether.slice`, the nft table `inet aether_vm`, or the unit `aether-server`. `aether-server.service` in `kvm_freeze_test.go:31` is a path in `t.TempDir()`.
- Slice `cffreezetest.slice`, units `aether-vm-ftest-a/b` (inside that slice), `cf-freezetest.{timer,service}`.
- `TestKVMFenceLoadsAndLifts` (`kvm_freeze_test.go:111-135`) loads nft table `inet aether_host_fence` (freeze.go:32, `fence()` at freeze.go:235): chains at priority -400 that drop every packet whose interface matches `aethervm*` (all VM taps, not only test ones), then deletes the table. `TestKVMGroupFreezeHoldsThroughAUnitKill` reaches the same `fence()` on its failure path (a freeze not confirmed in time).
- At the time of the run the machine had 2 live session VMs (`aether-vm-run-*.service`, 2 `cloudfield`-server cloud-hypervisor processes, taps `aethervm25`, `aethervm26`), one 35 minutes old. The fence would cut their network while it is loaded.

Decision: the lead's condition (no touch of aether.slice, aether_vm, aether-server) is not triggered, but "must not fence it" is: the fence test and the freeze test (fence on its failure path) were NOT run. Only `TestKVMFreezeTimerFiresThirtySecondsAfterTheLastPush` ran as root. To run the other two, the two live VMs must be gone (or the lead accepts the fence) and the command below with `-run '^TestKVM' ./internal/hostfreeze ./internal/serversetup` used.

## Commands

1. `sudo env PATH=$PATH GOCACHE=<scratch> go test -count=1 -v -tags kvm -run '^TestKVMFreezeTimer' ./internal/serversetup` x3
2. `sudo env PATH=$PATH GOCACHE=<scratch> go test -count=1 -race -v ./internal/hostfreeze ./internal/serversetup` x1

## Run results (command 1)

| Run | Test | Result | Seconds | Note |
| --- | --- | --- | --- | --- |
| 1 | TestKVMFreezeTimerFiresThirtySecondsAfterTheLastPush | PASS | 52.43 | fired 30.061s after the last push |
| 2 | same | PASS | 52.44 | fired 30.061s |
| 3 | same | PASS | 52.44 | fired 30.014s |

Not run (see above): TestKVMGroupFreezeHoldsThroughAUnitKill, TestKVMFenceLoadsAndLifts.

## Unit tests with -race (command 2)

`ok internal/hostfreeze 3.970s`, `ok internal/serversetup 1.108s`: 46 tests PASS, 0 FAIL, 1 SKIP (`TestWriteConfigKeepsTheGroup`: "needs a second group", `writeconfig_test.go:125`). Full list in raw/race.txt.

## State before and after

Same before, after each of the 3 runs, and after cleanup (diff of raw/before.txt against raw/after-N.txt and raw/final.txt is empty):
- `aether-server` active; `aether.slice` `cgroup.freeze` 0, `cgroup.events` `populated 1` / `frozen 0`.
- nft tables: ip security, ip filter, ip nat, ip6 nat, ip6 filter, ip raw, inet aether_vm (no `aether_host_fence`).
- No `cf-freezetest*`, `cffreezetest*` or `aether-vm-ftest*` unit, no `/run/cf-freezetest*` file; 2 `aethervm` links and 2 `aether-vm-*` units before and after.

## Left behind

Nothing. The worktree, its `git worktree` entry and its Go build cache were removed. (The Go module download cache `gomod` already existed under the build directory.)

## host1

The lead moved the fence and freeze tests here: no `aethervm*` link, `aether-server` and `aether-host` inactive, so the fence (`iifname`/`oifname "aethervm*" drop`, freeze.go:33 and :243) matches nothing. Same commit be4a14542, worktree under the build directory (removed afterwards, Go cache removed). Command, three times:
`sudo env PATH=$PATH GOCACHE=<scratch> go test -count=1 -v -tags kvm -run '^TestKVM' ./internal/hostfreeze ./internal/serversetup`
Raw: raw/host1/.

| Run | TestKVMGroupFreezeHoldsThroughAUnitKill | TestKVMFenceLoadsAndLifts | TestKVMFreezeTimerFiresThirtySecondsAfterTheLastPush |
| --- | --- | --- | --- |
| 1 | PASS 1.33s (frozen in 8ms) | PASS 0.06s | PASS 52.46s (fired 30.056s after last push) |
| 2 | PASS 1.43s (frozen in 105ms) | PASS 0.06s | PASS 52.49s (30.061s) |
| 3 | PASS 1.40s (frozen in 77ms) | PASS 0.06s | PASS 52.45s (30.061s) |

All three runs: group frozen 1 in `cgroup.events` after the unit kill (true), no test failed or skipped.

State before, after each run and after cleanup: identical except new per-minute linkmon lines. `linkmon` active throughout, 0 `drop` lines in `link.log` before and after. `aether.slice` `cgroup.freeze` 0, nft tables unchanged (ip security, ip filter, inet aether_vm; no `aether_host_fence`), no `cf-freezetest*`/`cffreezetest*`/`aether-vm-ftest*` unit, no `/run` leftovers. Nothing left behind.
