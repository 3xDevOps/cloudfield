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
| `Held.Observe` | From the slice's `cpu.stat`: whether the quota stopped the slice in half of the last periods or more, since when, and once a stretch that it lasted `HeldAfter`. |

Both switches are off in the zero `Settings`. Keep `CPUQuota` off on any
machine where the measurement below has not passed: a quota under the vCPUs
of the VMs in a slice can stop every thread of a guest at once.

The guard exists because the machine has no swap. A slice at its hard cap
cannot reclaim, so the kernel ends a process in it. The guard frees memory
below the cap instead, and takes it only from the team that is at its limit.

The caller applies each decision:

1. Read the slice with `teamslice.Manager.Usage` and pass `MemoryBytes` and
   the machine's VMs to `Guard`.
2. Stop the first VM of `Stop` with its disks kept, then read and ask again.
3. With `Stop` empty, freeze each VM of `Freeze`.
4. Thaw them when a later reading has `Over` false.
5. Lower a cap only after the team holds less than it:
   `teamslice.Manager.Apply` refuses with `ErrOverCap` otherwise.

`Guard` stops no VM marked `KeepPaused` and reads no other team's VMs.

## Measure a quota before switching it on

`scripts/team-limit-measure.sh` measures one slice on a test machine. Use
made-up repositories and logins only. Run it as root.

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
