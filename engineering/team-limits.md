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
| `CapGuard.BeforeCap` | Acts on `Guard` for one team through the runtime's `VMs` callbacks: one paused VM stopped a call, then the VMs that grew since the last call frozen. It returns nil only when a reading taken in that call is under the line, and an error that is `ErrPending` otherwise. |
| `Held.Observe` | From the slice's `cpu.stat`: whether the quota stopped the slice in half of the last periods or more, since when, and once a stretch that it lasted `HeldAfter`. |

Both switches are off in the zero `Settings`. Keep `CPUQuota` off on any
machine where the measurement below has not passed: a quota under the vCPUs
of the VMs in a slice can stop every thread of a guest at once.

The guard exists because the machine has no swap. A slice at its hard cap
cannot reclaim, so the kernel ends a process in it. The guard frees memory
below the cap instead, and takes it only from the team that is at its limit.

Call `BeforeCap` before a cap is set or lowered, and on a timer with the cap
a slice has:

1. nil: set the cap. `teamslice.Manager.Apply` still refuses with
   `ErrOverCap` when the slice holds more than it at that moment.
2. `ErrPending`: keep the cap the slice has and call again. A step it took,
   a failed callback and a slice it could not read all end here.
3. It thaws what it froze once a reading is under the line.

It holds no lock while a callback runs, and refuses a second call for a
team while one acts.

`Guard` stops no VM marked `KeepPaused` and reads no other team's VMs.

## Measure both limits with test VMs

Two [VM tests](testing.md#vm-tests) boot real session VMs in the slice of a
made-up team and measure the limits on them. They skip unless
`AETHER_VM_TEST_TEAM_LIMIT` is set. Once it is set, anything they cannot
set or read fails the test.

Run them as root on a machine of its own with `/dev/kvm`, systemd, at least
8 CPUs and 8 GiB of free memory, after `make kernel`:

```sh
AETHER_VM_TEST_TEAM_LIMIT=1 make test-kvm KVM_RUN='^TestKVMTeam'
```

They take about 6 minutes after the first image build. `make test-kvm`
names the tools it needs and stops without them.

| Test | Passes when |
| -- | -- |
| `TestKVMTeamQuotaHoldsThreeBusyVMsWithoutAStall` | Three VMs of 4 vCPUs, all busy, under a quota of 4 cores with a 10 ms period: the slice uses 4.0 cores within 0.2 over 60 s, each guest's typing echo at the 95th percentile is under 50 ms above its idle one, no echo is missing or takes a second, no guest kernel reports a stall, and `Held` tells once. |
| `TestKVMTeamMemoryGuardStopsTheLongestPausedBeforeTheCap` | With two VMs paused and a third growing towards the cap, the guard stops the longest paused, then the other, then freezes the third. The kernel ends nothing for memory in the slice or on the machine, and the VM stopped first starts again with the file it wrote. |

The quota test fails, without a verdict, on a machine where the three VMs
use under 5 cores with no quota: nothing there shows the quota holding.

Both tests put the units in the team slice themselves and remove the slice
at the end. They change no other setting of the machine. Keep the test log
with the commit it ran on: it holds every figure.

## Measure a quota on a machine that runs sessions

`scripts/team-limit-measure.sh` measures one slice whose VMs something else
started. Use made-up repositories and logins only. Run it as root.

You need three session VMs in one team slice, each with all its vCPUs busy
(for example `sh -c 'while :; do :; done'` once a vCPU), and one command a
VM that types a line into the VM and returns when the echo arrives.

```sh
slice=/sys/fs/cgroup/aether.slice/aether-t.slice/aether-t-<key>.slice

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
