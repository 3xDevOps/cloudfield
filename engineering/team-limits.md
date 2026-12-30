# Team limits on one machine

A team is the group of people whose session VMs share one systemd slice on a
machine (`internal/teamslice`). `internal/teamlimit` decides what that slice
is set to from the team's vCPU and memory limits, and what to do when the
team reaches them. Nothing calls it yet, so no server behaves differently.

## What the package decides

| Call | Result |
| -- | -- |
| `Settings.Shape` | The `teamslice.Shape` for the slice: the reserved weight always, a CPU quota only with `CPUQuota`, a memory cap only with `MemoryCap`. |
| `Settings.Guard` | With `MemoryCap`, at `GuardPercent` of the memory limit: the team's paused VMs to stop, the longest paused first, then its VMs that grew, to freeze. `Over` holds the team's starts and wakes. |
| `CapGuard` | Acts on `Guard` for one team through the runtime's `VMs` callbacks. `BeforeCap` prepares a cap, `AfterCap` records it, `Check` guards it on a timer. |
| `Held.Observe` | From the slice's `cpu.stat`: whether the quota stopped the slice in half of the last periods or more, since when, and once a stretch that it lasted `HeldAfter`. |

Both switches are off in the zero `Settings`. Keep `CPUQuota` off on any
machine where the measurement below has not passed: a quota under the vCPUs
of the VMs in a slice can stop every thread of a guest at once.

The guard exists because the machine has no swap. A slice at its hard cap
cannot reclaim, so the kernel ends a process in it. The guard frees memory
below the cap instead, and takes it only from the team that is at its limit.

To set, change or lift a team's cap:

1. Call `BeforeCap` with the new cap. It stops one paused VM a call, then
   freezes the VMs that grew since the last reading, and returns an error
   that is `ErrPending` until a reading of its own is under the new cap's
   line. It never thaws: the slice still has its old cap.
2. On nil, call `teamslice.Manager.Apply`. On error, check the slice's
   `cgroup.freeze` and the `frozen` entry in `cgroup.events`. Resolve a
   failed thaw with the slice owner before resuming starts or wakes.
   - `ErrOverCap` means the write was refused. Restore the old settings
     and use the old cap in step 3. The guard excludes inactive file cache
     from its working set. The kernel charges that cache in `memory.current`,
     which `Apply` checks. Compare it with `inactive_file` in `memory.stat`.
     Retry from step 1 once the charge falls below the proposed cap, or
     choose a cap with room for the cache.
   - For any other error, read `memory.max`. A thaw can fail after the new
     cap was written. Use the actual cap and its settings in step 3. If
     the cap is unknown, keep starts and wakes on hold until verified.
3. Call `AfterCap` with the cap now on the slice, 0 for `max`. It thaws what
   the guard froze when the cap is off or a reading is under its line. It
   stops and freezes nothing.

On a timer, call `Check`. It guards the cap `AfterCap` was last told of:
a step as in `BeforeCap` at the line, a thaw under it. Between steps 1 and
3 it thaws nothing that is over the line of the cap being prepared, so the
three steps need no lock against the timer. A failed callback or a slice it
cannot read is `ErrPending`, and the next call tries again.

Each cap keeps the settings in effect when it was reported. Turning the
guard off in the settings still leaves the applied cap guarded until
`AfterCap` confirms its removal. Serialize changes to `Settings` with
calls that read it.

The guard rechecks both caps before each action. No lock is held during
a callback. If a cap changes during a callback, the guard returns
`ErrPending` before taking another action. A failed freeze is retried
while the VM remains eligible and the team stays over the line.

`Guard` stops no VM marked `KeepPaused` and reads no other team's VMs.

## Measure both limits with test VMs

Two [VM tests](testing.md#vm-tests) boot real session VMs in the slice of a
made-up team and measure the limits on them. They skip unless
`CLOUDFIELD_VM_TEST_TEAM_LIMIT` is set. Once it is set, anything they cannot
set or read fails the test.

Run them as root on a machine of its own with `/dev/kvm`, systemd, at least
8 CPUs and 8 GiB of free memory, after `make kernel`:

```sh
GOFLAGS=-v CLOUDFIELD_VM_TEST_TEAM_LIMIT=1 make test-kvm KVM_RUN='^TestKVMTeam(Quota|Memory)'
```

They take about 6 minutes after the first image build. `make test-kvm`
names the tools it needs and stops without them.

| Test | Passes when |
| -- | -- |
| `TestKVMTeamQuotaHoldsThreeBusyVMsWithoutAStall` | Three VMs of 4 vCPUs, all busy, under a quota of 4 cores with a 10 ms period: the slice uses 4.0 cores within 0.2 over 60 s, each guest's typing echo at the 95th percentile is under 50 ms above its idle one, no echo is missing or takes a second, no guest kernel reports a stall, and `Held` tells once. |
| `TestKVMTeamMemoryGuardStopsTheLongestPausedBeforeTheCap` | With two VMs paused and a third growing towards the cap, the guard stops the longest paused, then the other, then freezes the third. The kernel ends nothing for memory in the slice or on the machine, and the VM stopped first starts again with the file it wrote. |

The quota test fails, without a verdict, on a machine where the three VMs
use under 5 cores with no quota: nothing there shows the quota holding.

Both tests remove the team slice at the end. If the host's
`shmem_enabled` policy is `deny`, the tests leave both huge page settings
alone. Otherwise they set `khugepaged/max_ptes_none` to 0 and change
`shmem_enabled` only from `never` to `advise`. These changes last until
reboot. Keep the verbose test log with the commit it ran on.

## Measure a quota on a machine that runs sessions

`scripts/team-limit-measure.sh` measures one slice whose VMs something else
started. Use made-up repositories and logins only. Run it as root.

You need three session VMs in one team slice, each with all its vCPUs busy
(for example `sh -c 'while :; do :; done'` once a vCPU), and one command a
VM that types a line into the VM and returns when the echo arrives.
Use the same commands in the same order for both samples. Each command
must reach the same VM each time. If either sample lacks probe IDs, take
both samples again.

```sh
slice=/sys/fs/cgroup/cloudfield.slice/cloudfield-t.slice/cloudfield-t-<key>.slice

# 1. No quota, guests idle.
sh scripts/team-limit-measure.sh sample --cgroup "$slice" --seconds 60 \
  --out idle.txt -- "<echo VM 1>" "<echo VM 2>" "<echo VM 3>"

# 2. Set the quota to 4 cores, start the load in each guest, then:
sh scripts/team-limit-measure.sh sample --cgroup "$slice" --seconds 60 \
  --out busy.txt --stall "<print VM 1's kernel log>" \
  --stall "<print VM 2's kernel log>" --stall "<print VM 3's kernel log>" \
  -- "<echo VM 1>" "<echo VM 2>" "<echo VM 3>"

# 3. The verdict.
sh scripts/team-limit-measure.sh cpu --limit 4 --idle idle.txt --busy busy.txt
```

`cpu` exits 0 only when all of these hold, and prints each line:

- The slice used 4.0 cores, within 0.2, over the sample.
- Each VM's echo at the 95th percentile is under 50 ms above its idle one.
- No echo is missing, and no kernel log gained a stall report.

Keep `idle.txt`, `busy.txt` and the verdict with the commit they were
measured on.

## Measure the memory cap

Set the cap on the slice, pause two VMs at known times, then grow a third
until the slice passes the guard line. Sample across it:

```sh
sh scripts/team-limit-measure.sh sample --cgroup "$slice" --seconds 120 \
  --out memory.txt -- "<echo VM 3>"
sh scripts/team-limit-measure.sh memory --run memory.txt
```

`memory` exits 0 only when the kernel ended no process for memory, in the
slice (`memory.events`) or on the machine (`/proc/vmstat`). Record by hand
which VM stopped first, and that it starts again on the same disks.

## Recover

A sample changes nothing on the machine. To undo a quota or a cap, apply a
`Shape` with that field 0.

## Check a split across two machines

Run `go test ./internal/teamlimit -run '^TestSplit' -count=1` for the
synthetic cases. The server does not apply these allocations.

Use one serialized plan per team, verified policy and ordered pair of
workers in the same cluster. Start only from a fenced snapshot with no
other live shares. Keep the pending pair and revision durably before
dispatch. Both workers must confirm that revision and the effective limits,
even when one part stays unchanged. Reject older writes and conflicting
writes at the same revision. Retry lost replies with the same allocation.
If authority, membership or recovery state is uncertain, stop transfers
until the old grants are fenced.

Use workers with 4 KiB pages. Each finite memory share has at least one
page. Round each floor up to whole pages and leave any partial page in
the total unassigned. Include guard headroom in the memory floor.
Count a waiting start or wake in `Want` and raise its reservation only
after confirmation. An increase can use room released in an earlier
revision even when the same update asks for another reduction.
If rising use has put a worker over its guard line, confirm its unchanged
memory cap by reading it back. Keep the guard active while the other
worker releases room. Do not reapply an unchanged cap.

Use `SplitJournal.Start` once on a new path in an existing durable directory.
After restart, call `Pending` to retry the saved pair. Pass both effective
readings in worker order to `Advance` before dispatching its result. Stop on
a storage error or suspected rollback. Never recreate a missing journal
from partial readings. The planner supplies no transport
or worker enforcement.

For a later two-host test with enforcement enabled in a test harness,
use synthetic teams and disable the Assistant. Give one team eight cores
across both hosts. Keep a second team runnable at its reserved floor on
each host. Saturate the first team on both hosts, shift all busy work
to one host, then reverse. Keep the quiet reservation at most half a core.
Record each slice's cpu.stat usage_usec and monotonic time every second,
starting before each shift. Divide each usage delta by elapsed microseconds.

At 30 seconds after each shift, require the two busy-team rates to sum
to 7.5 through 8.5 cores over the preceding second. Require each neighbour
to retain at least 95% of its floor throughout contention. Fail missing
samples. Record applied CPU and memory parts at every transition and check
both sums against policy while delaying one reduction acknowledgement
and replaying the previous allocation. Verify neither worker grows until
both reductions are confirmed. Restore the test slices after the run.
