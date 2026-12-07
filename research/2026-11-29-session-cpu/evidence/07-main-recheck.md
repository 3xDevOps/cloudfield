# 07 - README and 01 checked again against current `main`

All line numbers are at `origin/main` = `f03716870bb7f00845fdeae680aa48b1191cb259`
(2026-11-29), read with `git show` / `git grep`; no build, test or server
query. `01` cited `d7dc9aad9`; 50 commits lie between the two.

## 1. README's established items and 01's key claims

| Claim | Verdict on `f03716870` | Where |
| --- | --- | --- |
| README 1: a session gets `min(8, NumCPU)`, 8 GiB, 4096 pids unless `--run-cpus`, saved session limits or the launch's limits say otherwise | Still true; lines moved by one | `internal/scheduler/capacity.go:79-85` (`ResolveRunLimits`), `87-90` (`resolveRunBudgets`), `95-105` (`runLimits`: override, then stored, then flag/automatic, per field) |
| README 1: VM gets that many vCPUs rounded up, capped at the server's `NumCPU`, and a `CPUQuota` of the limit | Still true; lines moved | `internal/runtime/vm/engine.go:320-326` (`vcpus`), `296` and `303` (stored in the record), `661-663` (`CPUQuota=ceil(limit*100)%`), `569` (`--cpus boot=N,nested=off`) |
| README 1: only the dashboard dialog can carry a launch limit; CLI, connector, subsessions cannot | Still true. #1230 added waiting to the CLI launch, not limits; `internal/ops/write.go` and `internal/children/dispatch.go` changed but grep finds no `Limits` in either; `cmd/aether/run.go` has no `limits` | `git grep Limits origin/main -- internal/ops/write.go internal/children/dispatch.go cmd/aether/run.go`: no hit |
| 01 §1.5: guest RAM `limit + limit/32 + 432 MiB`, unit `MemoryMax` +512 MiB, `MemorySwapMax=0`, `--memory size=..,shared=on`, `--balloon size=0,free_page_reporting=on` | Still true | `engine.go:67-76` (overheads), `332-334` (`guestMiB`), `337-339` (`unitMemoryMiB`), `570-571` (args), `658` (`MemoryMax`, `MemorySwapMax=0`) |
| 01 §1.5: no `CPUWeight`, `AllowedCPUs`, affinity, `Nice` on a VM unit | Still true | `engine.go:652-667`; no `cpu` in `internal/runtime/vm/sandbox.go` or `unit.go` (grep) |
| 01 §1.6: Docker gets `NanoCPUs` and `Memory` only | Still true (file unchanged) | `internal/runtime/docker.go:339-343`, `502-504` |
| 01 §3: `aether.slice` `CPUWeight=50`, server `CPUWeight=10000` | Still true (file unchanged) | `internal/serversetup/unit.go:52-56`, `103-111` |
| README 3: a launch's limits have no ceiling and no role check | Still true | `internal/sshd/handlers.go:253-257` (only `ValidateRunBudgets`), `497-502` (copied into the launch); `capacity.go:65-76` (finite, `>= 0`, `< MaxInt64/1e9`). Setting server limits still needs `requireSuperAdmin` (`internal/sshd/run_limits.go:27`) |
| README 3: admission counts 512 MiB whatever was asked | Still true for a launch. New: a spare session's start claims 1 GiB above twice the floor (section 2) | `capacity.go:45-47` (`startupMemoryBytes`), `185-191` (`reserveLaunch`); `docs/failure-handling.md:650-651` ("Memory ceilings (`--run-memory`) are never counted"), `:1212` ("Every launch needs the same room") |
| README 4: nothing in the server looks at CPU (admission, memory guard, capacity view, multi-machine placement) | Still true. The only `NumCPU()` reads are the default, `vcpus`, the browser count and dictation threads; `loadavg` and `/proc/pressure/cpu` are read for display | `capacity.go:81`, `engine.go:321`, `internal/scheduler/development_lifecycle.go:29`, `internal/dictation/engine.go:352`; `internal/sysstats/host.go:82-83`, `190`; `internal/scheduler/machine.go:19-46` (memory, stalls, disk only) |
| README 4: contended CPU split per unit, no share per member | Still true: no `CPUWeight` on any VM unit or Docker container | `engine.go:652-667`; `docker.go:339-343` |
| README 5: a VM never shows it was held back; no code reads `cpu.stat` | Still true | `internal/runtime/vm/stats.go:126-137` (no throttling fields); grep for `cpu.stat`, `nr_throttled`, `throttled_usec` in `internal`, `cmd` (non-test): no hit |
| README 6: idle VM saved after 5 min unless one 1 s sample is above 50% of one core | Still true; lines moved. Changed around it: a subagent that still works now also holds a VM awake (`st.SubagentWorking`) | `internal/scheduler/sleep.go:24-27` (`DefaultVMSleepAfter = 5 * time.Minute`), `734-749` (script and `guestBusyPercent = 50`), `753-768` (`guestBusy`), `814-827` (probe in `sleepLive`), `596` (busy facts incl. `SubagentWorking`) |
| README 6 detail: what counts as busy in the probe | Not in README, matters: iowait is counted as idle and steal as neither | `sleep.go:742-743`: `busy = user+nice+system+irq+softirq`, `idle = idle+iowait`. A test run that mostly waits on disk (README item 8) reads as idle |
| README 6 detail: an agent's background tasks | For a VM, live background tasks the run does not wait for (`st.Tasks`) do not hold it awake; tasks the run waits for (`st.Background`) do | `sleep.go:596` (`!saving && len(st.Tasks) > 0`); field meanings `internal/acphost/session.go:141-146` |
| 01 §5: admission = disk, memory (`MemAvailable >= floor + claim + claimed`, floor `max(2 GiB, total/10)`), server-cgroup stall `some avg60 >= 10` refuses | Still true; lines moved | `capacity.go:108-110` (floor), `285-293` (`fitMemory`), `401-412` (disk), `431-447` (stall), `52-54` (`maxMemoryPressure = 10.0`) |
| 01 §5: on shortage one pass saving idle VMs | Changed: spares are removed first, then idle VMs are saved | `capacity.go:273-278` |
| 01 §5: brake every 500 ms freezes VM units below the floor | Still true; also starts removing spares; never freezes a spare | `internal/scheduler/vm_freeze.go:19`, `74-84`, `132-133` |
| 01 §5: guard every 5 s, host `full avg10 >= 60` for 30 s, saves one VM per check under `2*floor` | Still true; new first step drops spares | `internal/scheduler/vm_memory.go:19-24`, `89-92`, `93-115`; `internal/sysstats/host.go:326-328` |
| 01 §7: VM CPU is the guest's `/proc/stat`; no throttle | Still true (files unchanged) | `stats.go:126-137` |
| 01 §1.4 doc drift: `docs/failure-handling.md:1589` `--run-cpus` row | Moved to `docs/failure-handling.md:1893`; text unchanged | |

No claim of README 1, 3, 4, 5, 6 or of 01's sections checked here is wrong
on current `main`. Every cited line number in `capacity.go`, `engine.go`
(after line 300) and `sleep.go` (after line 49) has moved.

## 2. Commits since `d7dc9aad9` that matter for CPU or memory per session

`git log d7dc9aad9..origin/main -- internal/runtime/vm internal/guest internal/scheduler internal/server internal/sysstats docs/ cmd/aether-server`
lists 39 commits. Those that touch CPU, memory or admission:

- **#1234 `edd266085` perf(scheduler): keep a started spare session VM for a
  member who launched recently.** With the VM runtime, after a member's
  spare-able launch (Enhanced Claude Code, own default login, one repo, base
  commit; `internal/scheduler/spare.go:76-80`) the server boots one hidden
  extra VM with a started agent and no task for that member, kept 15 minutes
  after their last launch (`spare.go:24`). It copies the launch's
  workspace, agent, permission tier and limits (`internal/scheduler/launch.go:356`,
  `406`), so it has the same vCPUs and `CPUQuota`. Its start begins after the
  launch's own agent has opened (`spare.go:119-121`), so its boot CPU follows
  the member's launch. A claim must match limits and the sandbox digest,
  which includes the resolved limits, so a changed server limit misses the
  spare (`internal/scheduler/spare_claim.go:167-168`, `spare.go:503-508`).
  Memory: admitted only into room nobody needs: refused while a saved
  session waits, the guard is low, the host stalls or any launch waits
  (`capacity.go:161-179`); claim `spareMemoryBytes = 2 * startupMemoryBytes`
  = 1 GiB above twice the floor (`spare.go:25-28`, `capacity.go:286-288`),
  disk reserve plus `disk.ReclaimHeadroom` (`capacity.go:405-408`). "What its
  VM holds with the agent started is not measured" (`spare.go:25-27`;
  `docs/install.md:73-79`: a started VM with no agent held 139-140 MiB in the
  VM tests). Never put to sleep (`sleep.go:566-567`), never frozen
  (`vm_freeze.go:132-133`), removed first by admission, guard and brake
  (`capacity.go:273`, `vm_memory.go:89-92`, `vm_freeze.go:82-84`), not in
  member-visible VM counts (`machine.go:152-153`). Docs:
  `docs/enhanced-sessions.md:161-229`, `docs/failure-handling.md:711-733`.
  CPU of an idle spare is not established.
- **#1230 `b37608c06` feat(cli): wait for room when the server cannot start a
  session.** The CLI launch now waits by default (`--no-wait` restores
  refusal); it still sends no limits (`docs/agents.md`, diff of `cmd/aether/run.go`).
- **#1267 `d6b657171` fix(sshd): let a launch of up to 1 MiB wait for room.**
  Size limit on stored waiting requests (`docs/failure-handling.md:1228-1235`).
  The waiting-launch queue itself (#1225) predates `d7dc9aad9`: oldest
  first, tried every 30 s and within 5 s of a session ending or sleeping,
  8 waiting per member, "room" is memory and disk
  (`docs/failure-handling.md:1174-1235`). A launch that claims a spare "takes
  no room" (`:1215-1217`).
- **`sleep.go` changes (in #1234 and related commits):** `SubagentWorking`
  holds a VM awake (`sleep.go:596`); wake-failure timestamps
  (`sleep.go:257-301`). No change to the 5 min or 50% rule.
- **#1277 `de9e1351b` test(vm)**: cold-memory test tolerance; doc figure
  "a third is back in 25 seconds" (`docs/vm-guest.md:196-197`).
- **#1287 `f03716870` test(server)**: pins what an update does to work in
  flight; tests and `docs/testing.md` only.
- Nothing since `d7dc9aad9` changed `vcpus`, `CPUQuota`, guest RAM sizing,
  slice weights, the 512 MiB launch claim, the guard's thresholds or the
  brake's interval. `internal/runtime/vm/engine.go` changed only by the
  `CacheUnpublished` field (`engine.go:304`).

## 3. Memory, precisely

**How a session VM's memory is set**

- Limit: `runLimits` memory (override, stored, flag, automatic 8 GiB;
  `capacity.go:82`, `102`), rounded up to MiB, refused below 256 MiB; 0 means
  host `MemTotal` (`engine.go:350-363`, `62`).
- Guest RAM: `limit + limit/32 + 432 MiB` (`engine.go:332-334`). The 432 MiB
  is 288 MiB kernel and helper (measured "at most 265 MiB, at a 3 GiB limit,
  once sessions of 1 to 8 GiB had started"), 48 MiB helper reserve, 96 MiB
  git service (`engine.go:67-72`). The `/32` covers page structures (a 64th)
  and watermarks (`engine.go:328-331`).
- Host cap: unit `MemoryMax = guest RAM + 512 MiB` for Cloud Hypervisor,
  virtiofsd and the monitor/file service; `MemorySwapMax=0`
  (`engine.go:73-76`, `337-339`, `658`).
- Guest memory is shared (`--memory size=<n>M,shared=on`, `engine.go:570`),
  filled as touched (`docs/vm-guest.md:172-173`). Balloon at size 0 with free
  page reporting (`engine.go:571`), "hands over what is free within about 30
  seconds" (`docs/vm-guest.md:173-176`). The helper trims inactive page cache
  every 10 s via `memory.reclaim` (`docs/vm-guest.md:176-189`) and starts
  DAMON_RECLAIM with `min_age` 60 s (`internal/guest/helper/damon_linux.go:20-55`;
  kernel `images/kernel/config-x86_64:72-81`).
- Swap: a guest swap file of a quarter of the limit on the data disk, unless
  `NoSwap` (`engine.go:341-348`, `276`; `docs/vm-guest.md:517-518`).
- Huge pages: none on `main` (grep `hugepage`/`hugetlb` in
  `internal/runtime/vm`, `internal/guest`, `images/kernel`: no hit). PR #1172
  ("back a booting guest's memory with huge pages") is still open.
- Inside the guest: session cgroup `memory.max = min(limit, MemAvailable -
  reserve)`, reserve 48 MiB plus up to 96 MiB with git
  (`internal/guest/helper/cgroup_linux.go:45`, `50-77`); agent leaf
  `memory.min` 512 MiB (`cgroup_linux.go:92`, `111`); git service capped at
  256 MiB (`cgroup_linux.go:126-135`).

**What admission counts per session and why**

- A launch claims `startupMemoryBytes` = 512 MiB "what a session VM holds of
  the host once it has booted" (`capacity.go:45-47`, `185-191`), only while
  the launch runs (`capacity.go:335-343`). After that, what the session
  holds shows in `MemAvailable` at the next check; ceilings are never summed
  (`capacity.go:254-258`; `docs/failure-handling.md:650-656`: a 2 GiB VM held
  159 MiB once booted on a hosted runner).
- A wake claims the saved memory size, and keeps the unloaded remainder
  claimed until loaded, stopped or flat for a minute (`capacity.go:196-252`,
  `303-333`, `51`).
- A spare claims 1 GiB above twice the floor (section 2).
- Floor `max(2 GiB, total/10)` (`capacity.go:108-110`); refusal also when
  the server's own cgroup `memory.pressure some avg60 >= 10`
  (`capacity.go:52-54`, `431-447`; `machine.go:61-73`).

**Memory guard and brake (VM runtime only)**

- Brake: reads `MemAvailable` every 500 ms (`vm_freeze.go:19`). Below the
  floor it writes `1` to `cgroup.freeze` of every listed VM unit
  (`vm_freeze.go:74-79`; `internal/runtime/vm/freeze.go:35-41`). Listed is
  every session VM the server is not mid-operation on (launching, waking,
  closing, finishing, saving, restarting the agent, ending a Background
  turn); spares excluded (`vm_freeze.go:98-140`; `docs/failure-handling.md:745-751`).
  **A VM whose agent is mid-turn is frozen.** At the floor or above it thaws
  one VM per check, longest frozen first (`vm_freeze.go:147-160`).
- Guard: every 5 s (`vm_memory.go:19`). Host stall is
  `/proc/pressure/memory` `full avg10` (`internal/sysstats/host.go:322-328`);
  low when `available < floor` or the stall `>= 60` has lasted 30 s
  (`vm_memory.go:20-24`, `95-97`, `141-157`); calm at `available >= 2*floor`
  and stall `< 60` (`vm_memory.go:93`). First drops spares
  (`vm_memory.go:89-92`). While low it saves one VM per check if
  `available < 2*floor` or the stall lasted (`vm_memory.go:102-110`).
- Freeze vs save: the brake freezes (no vCPU runs, memory kept); the guard
  saves to disk. A VM saved under `2*floor` is frozen first and saved as it
  stands (`docs/failure-handling.md:818-824`). It never stops or kills one
  (`vm_memory.go:59`).
- Which VM: closed or recorded-asleep VMs first, then idle open ones longest
  idle first, then working ones holding the most host memory first
  (`vm_memory.go:252-260`, `312-317`). Left out: Background (headless)
  runs (`vm_memory.go:287`), runs held awake (pending answer, mode or
  account change, delivery/exec/browser op in flight, spare;
  `sleep.go:564-579`, `vm_memory.go:297`), Enhanced runs with a pending
  permission request (`vm_memory.go:303-307`), a save that failed within
  5 min (`vm_memory.go:27`, `287`), memory unknown or not fitting on disk
  (`vm_memory.go:349-369`).
- **A VM whose agent is mid-turn can be saved**: when `available < 2*floor`
  and no idle candidate is left, `saveForMemory(ctx, true)` takes working
  ones (`vm_memory.go:107`, `327-338`). With twice the floor free but a
  lasting stall it saves only idle VMs (`vm_memory.go:103-106`). A VM saved
  while working, or while its guest still used the CPU, wakes on its own
  when memory is back (`vm_memory.go:66-71`; `docs/failure-handling.md:845-849`).
- Admission's own pass: saves idle VMs only, longest idle first, until
  `2*floor + need` is free, after dropping spares (`vm_memory.go:159-198`;
  `capacity.go:273-278`; `docs/failure-handling.md:697-705`).

**Per-vCPU memory cost**

Not established in the repository. Guest RAM and the unit cap depend on the
memory limit only (`engine.go:332-339`); the overhead figure was measured
across memory sizes, not vCPU counts (`engine.go:67-72`). No code, comment
or doc found on per-vCPU stacks, KVM structures or guest per-CPU areas (grep
`per-cpu`, `percpu`, `per_cpu`, `vcpu` near `memory`/`MiB` in `docs`,
`internal`, `cmd`, `images`). The guest kernel fragment sets
`CONFIG_SMP=y` and no `NR_CPUS` (`images/kernel/config-x86_64:8`). Save size
and restore timeout depend on memory only (01 §6; `save.go` unchanged).

## 4. "One vCPU per session is a server setting, not the product default"

The product default is `min(8, NumCPU())` (`capacity.go:81`;
`docs/environments.md:291`; `docs/failure-handling.md:1893`). Paths that
give 1:

1. `--run-cpus 1`: flag `cmd/aether-server/main.go:356`, passed as
   `RunCPULimit` at `main.go:456`, kept by `resolveRunBudgets`
   (`capacity.go:87-90`), used when no stored or launch value
   (`capacity.go:101`).
2. Saved session limits `cpus = 1`: set by a super admin
   (`internal/sshd/run_limits.go:27`, `41-44`), read by `runLimits`
   (`capacity.go:96`, `101`); applies to sessions, terminals, sign-in
   containers (01 §1.2).
3. A launch's own `limits.cpus = 1`: `internal/sshd/handlers.go:253-257`,
   `497-502`; first in `runLimits` (`capacity.go:101`). Only the dashboard
   dialog sends it (01 §1.3). A spare copies it (`launch.go:356`, `406`).
4. The server process sees one CPU: the automatic default becomes 1
   (`capacity.go:81`), and `vcpus` caps every limit, override included, at
   `NumCPU()` (`engine.go:321-325`). This is a property of the host or of
   the server process's CPU affinity, not a Cloudfield setting.

So "server setting, not product default" holds for 1-3; under 4 it is the
host's size or the server's affinity. Which applies on any given server is
not established from the repository.

## 5. `docs/plans/2026-11-27-multi-machine.md`

- Placement today is single-machine admission: memory, stall, disk, brake,
  guard, disk guard (`multi-machine.md:381-390`). "There is no CPU check
  and no session count limit" (`:392`). Planned placement filters on
  connection, release, a per-host session cap and allow lists, then scores
  by image presence, then "the most memory above its floor" (`:416-423`).
  Hosts report memory, floor, stall, free disk and VM counts (`:412-414`).
- CPU appears only as: the primary's CPU growing with remote sessions
  (`:371-373`), a spike criterion "CPU, memory and disk on the primary per
  remote session" (`:1119`), CPU profiles for live migration and restore on
  another CPU (`:492-493`, `:1233-1234`), and #1130's one-vCPU observation
  (`:392-395`). CPU is not a placement input.
- Drift: its table cites `capacity.go` and `vm_memory.go` lines from
  `2cee7b1ba` (`:17-19`) and describes "VMs paused in memory" and "A VM
  paused for an hour is saved" (`:388-389`), the #1159 behaviour that #1245
  reverted; it says Cloud Hypervisor v54.1 (`:492`, `:1233`), while #1219
  moved to v55.0 (01 §8).

Format of `docs/plans/*.md` (no YAML front matter in any):

1. File name `YYYY-MM-DD-<slug>.md`; first line `# <Title>`.
2. Recent plans open with `**Goal:** ...` then `**Status:** <proposed|approved by the owner|draft ...> <date>. ...`
   (`2026-11-13-microvm-sessions.md:3-9`, `2026-11-27-multi-machine.md:3-13`); some use a bare `Status:` line (`2026-11-03-mobile.md:3`).
3. Then a pointer to evidence under `research/<date>-<slug>/`, with E1..En naming `evidence/0n-…` (`multi-machine.md:21-25`).
4. `## Recommendation` (numbered), `## Terms` table, `## Today`, numbered `## 1. ...` sections (`multi-machine.md:27-1078`).
5. Ends with `## Decisions for the owner`, `## Not established`, `## Review` (`multi-machine.md:1184`, `1214`, `1241`).
