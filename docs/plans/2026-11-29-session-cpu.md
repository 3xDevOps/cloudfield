# How Much CPU a Session Gets

**Goal:** an agent's builds and tests stop being the slowest part of
shipping, without one session starving the others on the machine, and
without anyone having to think about CPU.

**Status:** proposed 2026-11-29. Research and a plan; nothing is built and
no product code changes. The owner asked for it on 2026-11-29, about his
liaison's remark that every session sandbox has one CPU: "expand on 5. that
sounds interesting but launch deep research agents to figure out if some of
your design decisions are actually good before implementation."
[Decisions for the owner](#decisions-for-the-owner) lists what only he can
settle. [Review](#review) lists what review changed.

Evidence is in
[`research/2026-11-29-session-cpu/`](../../research/2026-11-29-session-cpu/README.md).
`E1` to `E10` below name its files `evidence/01-…` to `evidence/10-…`
(there is no `05`); `M` names `measurements/`. Each claim there carries a
file and line of this repository, the URL that was read, or the command
that measured it. File and line references are to `main` at `f03716870`.

## Recommendation

1. **Do not build a way to choose CPU.** A session's CPU stays one number
   the server's operator sets (it exists: Settings > Server > Session
   limits, or `--run-cpus`). One CPU is this server's setting or its
   host, not the product: the default is `min(8, host CPUs)`.
2. **Take the time that needs no CPU first.** On the one CPU a session has
   today, running four test packages at once cut the Go unit tests from
   1144 s to 576 s and 668 s, and eight at once to 433 s. The run is 81%
   waiting, not computing. This is a one-line change to how tests are run.
3. **Fix what makes more CPU unsafe before giving more:** an idle check
   that saves a VM while its tests wait on disk, launch limits with no
   ceiling, no fairness between members, and no way to see that a session
   is held back.
4. **Then raise this server from one CPU to two, as a trial with a
   measured exit,** and to four only if memory allows. Memory, not CPU, is
   what stops sessions on this machine today, and more CPUs raise each
   session's peak memory.
5. **CPU is the smallest of the three waits.** A merged pull request spent
   a median 117 minutes in the merge queue and 211 minutes before it was
   ready; a complete local check run is under an hour of that. A third of
   merge queue runs failed. Fix the queue's failures before buying cores.

## Terms

| Term | Meaning |
| --- | --- |
| vCPU | A virtual CPU of a session VM. On the host it is one thread. `nproc` in the session is the number of vCPUs |
| Quota | A cap on CPU time: `CPUQuota=200%` lets a VM's threads use two cores' worth of time per period, however many vCPUs it has. The kernel's `cpu.max` |
| Weight | A share under contention: when CPUs are short, sibling groups get time in proportion to their weights; when CPUs are free, a weight limits nothing. The kernel's `cpu.weight` |
| Steal | Time a vCPU wanted to run and the host did not run it. The guest sees it in `/proc/stat` and cannot tell why |
| Held back | A session whose vCPUs waited for the host: for other sessions (contention) or for its own quota (throttling) |
| Brake, guard | The two memory protections: the brake freezes VMs when free memory falls under the floor; the guard saves VMs to disk |
| Lead | A session that directs sub-sessions (builders, reviewers) |

## Today

How a session's CPU and memory are set (E1, checked again on `main` in E7):

| What | Value | Where |
| --- | --- | --- |
| Default limits | `min(8, host CPUs)` CPUs, 8 GiB, 4096 processes | `internal/scheduler/capacity.go:79-85` |
| Order of precedence | the launch's own limits, then the saved session limits, then `--run-cpus`, then the default; per field | `capacity.go:95-105` |
| VM: vCPUs | the CPU limit rounded up, at most the server's CPU count | `internal/runtime/vm/engine.go:320-326`, `569` |
| VM: quota | `CPUQuota` of the same size, on the VM's systemd unit. It also covers Cloud Hypervisor's own threads, the file server and the monitor | `engine.go:661-663`; E10 §A |
| VM: weight | none on the unit; all session units sit in `aether.slice` (`CPUWeight=50`); the server has `CPUWeight=10000` | `engine.go:652-667`; `internal/serversetup/unit.go:52-56`, `103-111` |
| VM: memory | guest RAM = limit + limit/32 + 432 MiB; unit cap 512 MiB above that; no host swap; free pages handed back within about 30 s | `engine.go:67-76`, `332-339`, `570-571` |
| Container | `NanoCPUs` and `Memory` only; no weight | `internal/runtime/docker.go:339-343` |
| Inside the guest | the session's cgroup sets no CPU controller | `internal/guest/helper/cgroup_linux.go:51`, `108` |
| Who can set a launch's limits | anyone who can launch, from the dashboard's launch dialog only; the CLI, the connector and sub-sessions cannot send limits | `internal/sshd/handlers.go:253-257`, `497-502`; E7 §1 |
| Ceiling on a launch's limits | none: any finite number passes | `capacity.go:65-76` |
| Per permission tier or mode | nothing varies CPU by tier, mode, harness or role | E1 §1; E7 §1 |

Nothing in the server looks at CPU. Admission checks disk, free memory
and a memory stall figure; it counts 512 MiB per launch whatever limit was
asked (`capacity.go:45-47`, `285-293`, `431-447`). The brake and the guard
read memory only (`internal/scheduler/vm_freeze.go:19`, `74-84`;
`vm_memory.go:19-24`). Load average and `/proc/pressure/cpu` are read for
display (`internal/sysstats/host.go:82-83`, `190`). The multi-machine plan
places by free memory and says "There is no CPU check"
(`docs/plans/2026-11-27-multi-machine.md:392`, `416-423`).

What the host does when every session is busy: the kernel splits CPU
equally between session units, because none has a weight. A session with
an 8 CPU limit and a session with a 1 CPU limit get the same share under
contention; the quota only caps each. There is no share per member, so a
member with nine busy sessions gets nine shares (E1 §3; E10 §D).

Three things in the current code decide more than the CPU count does:

- **The idle check counts waiting for disk as idle.** A VM whose agent
  ended its turn is saved to disk after 5 minutes unless one one-second
  sample shows the guest more than 50% busy, where busy leaves out disk
  wait and steal (`internal/scheduler/sleep.go:24-27`, `734-749`,
  `742-743`). The unit tests measured below kept the CPU 18 to 19% busy,
  so a test run left in the background reads as idle and is saved with
  its VM. An agent's background tasks that it is not waiting for do not
  keep the VM awake either (`sleep.go:596`). A project memory note of
  2026-11-29 records exactly this: a test run showing durations of
  millions of milliseconds after the VM slept (E9).
- **The brake freezes VMs whose agent is mid-turn,** and the guard saves
  working VMs when no idle one is left (`vm_freeze.go:98-140`;
  `vm_memory.go:107`, `327-338`). Tonight's measurements were interrupted
  that way five times, for 10 to 34 s (`M/windows.md`); the first
  session's were interrupted for up to 42 minutes (`M/validity.md`).
- **A spare VM** is kept for 15 minutes for a member who launched
  recently, with the launch's limits, started right after the member's own
  agent opens (#1234; E7 §2). Its boot competes for CPU with that session.

Which of the four ways to one CPU applies on the owner's server is not
established from the repository: `--run-cpus 1`, saved session limits of
1, a launch's own limit, or a server process that itself sees one CPU
(E7 §4). The sandbox this was written in reports one CPU, 8 GiB, and a
six-core desktop processor model in `/proc/cpuinfo`.

## 1. What the work needs

All numbers are from one session sandbox with one vCPU, on the shared
server while other sessions worked. One measurement ran at a time. Before
each, a 20 s one-thread spin recorded how much of the vCPU the host was
giving: 82 to 91% tonight (steal 9 to 18%). The method, every raw sample
and what each number cannot show are in `M` and the research README.
"Busy" is the guest's user, system and interrupt time over wall time.

| Check, on one vCPU | Wall | Busy | Waiting on disk | Runs |
| --- | --- | --- | --- | --- |
| `go build ./...`, cold cache | 151 s, 185 s | 84%, 70% | 1%, 8% | 2 |
| `go test -run '^$' ./...` (compile the test binaries) | 182 s, 439 s | 85%, 79% | 1%, 3% | 2; the second shared the CPU with two sub-agents |
| The same with `-race` | 443 s | 68% | 1% | 1 |
| `go test ./...`, one package at a time (the default at one CPU) | 1065 s, 869 s, 1144 s | 18%, 19%, 19% | 40%, 25%, 40% | 3 |
| `go test -p 4 ./...` | 576 s, 668 s | 29%, 27% | 56%, 56% | 2 |
| `go test -p 8 ./...` | 433 s | 40% | 39% | 1 |
| `go test -race ./...` | 2414 s | 45% | 20% | 1 |
| `go test -race ./internal/scheduler` | 475 s | 36% | 40% | 1 valid of 2 |
| `tsc --noEmit` in `web/` | 27 s, 27 s | 87%, 88% | 4%, 1% | 2 cold |
| `bun run test` in `web/` (vitest) | «W» | | | |
| `make lint` | «L» | | | |

The second point, GitHub's four-vCPU runners with a restored build cache
(E2, E8): unit tests 341 s without the race detector and a median 555 s
with it, lint 158 s, the dashboard tests 600 to 672 s, each end-to-end
shard 15 and 19 minutes.

What the numbers show:

- **Compiling is CPU-bound; running the tests is not.** A unit test run
  on one CPU is 19% computing, 25 to 40% waiting on disk and the rest
  idle: tests that sleep, poll and wait on timers. One package took 298 s
  with `GOMAXPROCS=1` and 74 s with 8 on the same one CPU, using about one
  second of CPU each time (`M/summary.md`, `coordtransport-*`).
- **Tools size themselves by `nproc`, and at one that is wrong for
  waiting work.** `go test` runs as many packages at once as there are
  CPUs. Telling it four on the same one CPU halved the wall time (1144 s
  to 576 s and 668 s) and eight took it to 433 s, within 27% of the
  four-vCPU runner's 341 s. Memory did not move: the lowest free memory
  during the run was 710 MiB under its start at one package, 738 and 746
  at four, 900 at eight (`M/windows.md`). The same five packages failed
  at one and four at a time; at eight a different package failed
  (`M/packages.txt`), so eight is past what the tests' own timeouts allow.
- **The floor is one package.** `internal/scheduler` alone runs 300 to
  400 s; no `-p` goes below it. Splitting that package, or the waits in
  it, is worth more than a core.
- **The disk is shared too.** Up to 56% of a run is waiting on disk. More
  vCPUs do not shorten that; what the host's disk does under many
  sessions was not measured.
- **One CPU makes tests fail, not only slow.** Of 239 pull requests
  opened or merged from 2026-11-25 to 29, 24 describe a local run that
  was incomplete or failed on timeouts their author puts down to one CPU
  or load, and 15 skipped a check for time: `make lint` "about 40
  minutes", the scheduler package under the race detector 49 minutes,
  the dashboard's unit tests 15 to 18 minutes with 5 s timeouts failing
  (E9). These are self-reports, not measurements.
- **The end-to-end suite on one CPU: the evidence conflicts.** One report
  says 28 of 188 tests in 3 hours, with single tests stalling over an
  hour. Two others ran the whole suite in a one-CPU sandbox the same day:
  one in two parts, the second part 116 tests in 40 minutes (E9). A test
  that stalls for an hour is what a frozen or saved VM looks like from
  inside, and the same day's sessions were frozen for memory. That the
  3 hours were CPU is not established. It was not run here: the suite
  needs Docker and a browser, and one run would have loaded the shared
  machine for hours.

What they cannot show: anything above one vCPU. Nothing here measures two
or four vCPUs; the runners are a different machine. Parallelism was shown
by `-p` and `GOMAXPROCS` on one CPU, which shows how much of the work is
waiting, not how fast it computes on more cores.

### How much of a session's life is CPU-bound

Not much, on the evidence that exists; the split inside a lead's working
time is not established.

- **Measured, GitHub (E8):** 119 pull requests merged in 48 hours. Median
  life from first commit to merge 387 minutes: 211 before it was marked
  ready, 0.2 from ready to queued, 117 in the merge queue. A queue run
  takes 32 minutes; the median wait in line before it starts is 55. Of
  143 finished queue runs 52 failed (36%); 33 pull requests left the
  queue at least once and those spent a median 521 minutes in it.
- **Measured, here:** outside any measurement, this session's own sandbox
  (the agent program and up to two sub-agents reading files) was «A»%
  busy (`M/windows.md`). An agent waiting on the model uses little CPU.
- **Reported by others:** studies put model inference at 71 to 98% of an
  agent's run time on benchmarks, and another puts tool execution at 55
  to 60%; one platform reports that a typical sandbox spends more than
  half its life under 6% of its peak CPU (E4 §10; E10 §C).
- **A bound, with its assumption stated:** if a lead ran every local
  check once per pull request at one CPU (unit tests with the race
  detector 40 minutes, the dashboard's 18), that is about an hour of the
  211 minutes. If more CPU halved it, the median pull request would
  gain 30 of 387 minutes. Halving the time in the queue would gain 58.
  Most pull requests do not run everything locally (E9), so the real
  gain is smaller.

```mermaid
flowchart LR
  A["Before ready: 211 min<br/>model, local checks, PR CI<br/>(split not established)"] --> B["Ready to queued: 0.2 min"] --> C["Merge queue: 117 min<br/>55 waiting in line, 32 running,<br/>the rest re-queues"]
```

What that means for sharing: sessions are idle on CPU most of the time and
want all of it in bursts. A fixed small share per session wastes the
machine; a reservation per session would refuse launches for CPU nobody
is using. The design that fits is a small guarantee and a shared burst,
which is what the platforms built for agents do (section 3).

The workaround now in force, "run only the affected specs; the merge
queue's two end-to-end shards are the whole-suite run", moves the failure
from the session to the queue. Its cost: a failure is found after a
median 55 minutes in line plus up to 19 minutes of the shard, in a queue
everyone shares; the second shard failed 7 of the 52 failed queue runs
(E8). A stale assertion in someone else's spec did that to #1307 (E9).

## 2. The mechanisms and their costs

Sources for every sentence are in E3 and E4, checked again in E6; E10 is
the digest.

**A vCPU count is a ceiling on parallelism, not an amount of CPU.** CPU
time comes from the host cgroup holding the VM's threads. A weight shares
by proportion among busy siblings and limits nothing when CPUs are free
(<https://docs.kernel.org/admin-guide/cgroup-v2.html>). A quota is a hard
cap on time summed over all CPUs; a group that uses it up waits for the
next period (<https://docs.kernel.org/scheduler/sched-bwc.html>).

**More threads than quota stalls.** Eight busy threads under a two-CPU
quota use the period's time in a quarter of it and then all stop; Go
documents this as the worst case for `GOMAXPROCS`
(<https://go.dev/blog/container-aware-gomaxprocs>). A guest cannot see a
host quota, so its runtimes size themselves to the vCPU count (inference;
E10 §A). Cloudfield keeps quota equal to vCPUs, which avoids the worst of
it, but the quota also pays for Cloud Hypervisor's own threads and the
file server, so a session doing disk work at full CPU can still be
throttled (`internal/runtime/vm/monitor_linux.go:29-33`, `313-322`; not
measured).

**A guest cannot tell throttling from a noisy neighbour.** Both arrive as
steal (kernel code reading, E6 #15; Fly's users made exactly this
misreading,
<https://community.fly.io/t/postgres-primary-flapping-health-checks-89-cpu-steal-time-on-shared-cpu-2x/28500>).
Only the host can tell: the unit's `cpu.stat` counts throttled time, and
its `cpu.pressure` counts all waiting.

**More vCPUs than cores is fine while guests are mostly idle and costly
when they are not.** A vCPU that is descheduled while holding a kernel
lock makes the guest's other vCPUs spin
(<https://lwn.net/Articles/289039/>). One vendor's guidance is that
overcommit works when guests are not loaded above 50%; OpenStack's
default ratio is 4 vCPUs per core (E3 §3.5). How bad it is for guests of
2 to 8 vCPUs on a desktop host is not established.

**Changing vCPUs on a running VM is possible and nobody relies on it.**
Cloud Hypervisor can add vCPUs up to a `max` fixed at boot; the guest
must bring each online; the guest kernel needs ACPI
(<https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/hotplug.md>).
Cloudfield sets no `max` (`engine.go:569`) and whether its guest kernel
has ACPI is not established. Firecracker parked the feature after a
prototype cost about 30 ms per vCPU
(<https://github.com/firecracker-microvm/firecracker/issues/2609>). Fly
adjusts quotas, not vCPUs. A quota or weight can be changed live with
`systemctl set-property`.

**What more vCPUs cost.** In fixed memory, boot time, wake time and idle
host CPU: no source gives a number, and Cloudfield's wake work was tested
at one and two vCPUs only (E10 §B). A saved VM keeps its vCPU count and
quota when it wakes (`internal/runtime/vm/save.go:436-446`), so a changed
default reaches a session only at its next launch. A frozen VM uses no
CPU. What is measured is the memory a session touches when it runs more
at once: see [section 4](#4-memory-is-the-binding-limit).

**How others decide** (E4; table in E10 §C):

| System | Default | Does the user choose? | Sharing | What went wrong |
| --- | --- | --- | --- | --- |
| Fly Machines, shared | small | a preset and a size | a 6.25% quota per vCPU and a burst balance | enforcement in January 2025 caused outages; users had no signal and read throttling as steal |
| Modal sandboxes | 0.125 cores guaranteed, burst to 16 more | optional | small guarantee, shared burst | bursters "slow down until CPU frees up" |
| Kubernetes | none | the pod's author | request is a weight, limit is a quota | limit throttling; practitioners split on whether to set limits at all |
| Nomad | a soft share | the job's author | weight; bursts into idle CPU | not established |
| Codespaces, Gitpod | smallest class, 2 to 4 cores | optional, within an admin's list | not published | a repository's minimum against an organisation's maximum leaves no valid machine |
| Coder (Kubernetes template) | 2 cores | if the template's author allows | request 0.25, limit the chosen cores | not established |
| Claude Code on the web, Cursor | about 4 vCPUs; unpublished | no | not published | not established |

Lessons: the products built for mostly idle agent work guarantee little
and let sessions burst (Modal, Coder, Nomad). The hosted coding agents
give no choice at all. A quota that arrives without a signal in the
product surprises people (Fly). Nobody changes vCPU counts live.

## 3. The options

The liaison's four ideas, attacked, and the ones they miss.

| Option | For | Against | Verdict |
| --- | --- | --- | --- |
| (a) Two vCPUs for every session | the agent program and a build stop sharing one core; tools that size by `nproc` double their parallelism; no build, the setting exists | not measured: nothing here ran at two; unit tests get the same gain from `-p` at one; doubles what busy sessions ask of a host already giving 82 to 91% of one core; raises peak memory on a machine short of memory | a trial with an exit, phase 2, after the free and the safe changes |
| (b) A launch asks for more CPU; a saved default | it exists in the dashboard's launch dialog | a person, or an agent launching a sub-session, must guess a number; with no ceiling one launch can take every core and any memory; every platform that offers a choice also has an admin ceiling | do not extend it. Give the existing option a ceiling (phase 1) |
| (c) Burst: more vCPUs than a share, weights when busy | fits bursty, mostly idle load; work-conserving; what Modal, Nomad and Kubernetes-without-limits do; the product's own default is already this (8 vCPUs each, equal split) | with no weight per member a lead with eight sub-sessions takes nine shares; more vCPUs than cores under real contention; higher memory peaks | the direction. Per-member weights first (phase 1), then raise the number (phases 2 and 3) |
| (d) Keep one vCPU, run heavy checks elsewhere | CI and the merge queue already do | the failure arrives 55 minutes plus the run later, in a shared queue where 36% of runs already fail; a build service is a second system to run | keep CI as the final gate; do not build a build service |
| (e) Run more at once on the CPU a session has | measured: 1144 s to 576 s at `-p 4`; no memory cost; no host cost | does nothing for compiling or lint; `-p 8` changed which tests fail | phase 0 |
| (f) An idle check that knows a test is running | stops the worst case: a run that never finishes because the VM was saved under it | none found | phase 1 |
| (g) A ceiling on a launch's limits, set by the operator | closes a hole that exists today for memory as well as CPU | none found | phase 1 |
| (h) A weight per member, not per session | one member's sessions cannot crowd out another's; a lead's sub-sessions share the lead's share | systemd slices cannot be templated, so one unit per member; not tested with frozen VMs | phase 1 |
| (i) Show that a session is held back, and why | the only way anyone can tell CPU shortage from a slow test; needed to judge every later phase | host-side reads per VM unit | phase 1 |
| (j) Quota headroom for the hypervisor's own threads | a session at full CPU with disk work is throttled by its own VM's overhead | the size of the effect is not measured | measure in phase 0, build only if it shows |
| (k) Warm build caches | compiling is the CPU-bound part; a member's sessions are meant to start from the member's newest cache | the first session's cache was empty at start and why is not established (E1; research README item 11); this one's was 2.6 GB | find out why; no design change |
| (l) vCPU hotplug, an agent asking for a burst | CPU only when wanted | needs `max` at boot, guest ACPI, guest onlining, a protocol and a policy; no platform relies on it | do not build |
| (m) `cpu.max.burst`, sched_ext, pinning | | burst does not help a steadily busy session and systemd cannot set it; sched_ext has no stable interface; pinning wastes an idle machine | do not build |
| (n) Count CPU in admission (sum of vCPUs) | refuses before the machine is slow | would refuse launches for CPU that idle sessions are not using; memory is what runs out | do not build. Use CPU pressure, not vCPU sums, and only for spares (phase 3) |

## 4. Memory is the binding limit

Sessions on this machine are frozen or saved for memory while they work,
not for CPU. Any CPU change has to be judged by what it does to memory.

What more vCPUs do to memory:

- **Fixed cost per vCPU:** not established; no source or code gives a
  number (E7 §3; E10 §B). Guest RAM and the unit's cap depend on the
  memory limit only (`engine.go:332-339`).
- **Peak memory rises with what runs at once.** Measured on one CPU by
  the drop in the guest's free memory (`M/windows.md`): unit tests one
  package at a time 710 MiB, eight at a time 900 MiB; compiling the test
  binaries 1630 MiB; the dashboard type check 1295 MiB in one process.
  «M»
  With more vCPUs the Go compiler runs that many compile steps at once
  and the dashboard's tests that many workers. The guest's memory limit
  does not change, so the worst case per session is the same 8 GiB; what
  rises is how often several sessions peak together.
- **Admission does not count it.** A launch claims 512 MiB whatever its
  limit and after that the server relies on the host's free memory
  (`capacity.go:45-47`, `254-258`). The brake is what catches a peak, by
  freezing every VM it may.
- **It may also shorten the peaks.** A build that finishes sooner holds
  its memory for less time, and the guest hands free pages back within
  about 30 s (`docs/vm-guest.md:173-176`). Whether that outweighs the
  higher peak is not established; it is what the phase 2 trial measures.

When CPU, not memory, is short, the memory protections do nothing. The
guard's stall figure is the host's memory pressure, `full avg10 >= 60`
for 30 s (`vm_memory.go:20-24`; `internal/sysstats/host.go:322-328`);
admission's is the server's own memory pressure (`capacity.go:431-447`).
A host out of CPU with memory to spare admits every launch, starts spare
VMs, and slows everything; tests with timeouts then fail (section 1). The
reverse coupling exists too: a guest reclaiming memory spends CPU on it,
on the one vCPU it has (the helper trims the page cache every 10 s,
`docs/vm-guest.md:176-189`), and pages it trimmed are read from disk
again. Whether that is part of the 25 to 56% disk wait measured here is
not established.

## 5. Fairness and safety

| Case | Today | After the plan |
| --- | --- | --- |
| One member's sessions against another's | equal share per session, so the member with more busy sessions gets more | equal share per member with busy sessions; inside it, per session (phase 1) |
| A lead with eight sub-sessions | nine shares; sub-sessions run on the owner's account | one member's share, split nine ways |
| A runaway build | capped by its quota; competes as one session | the same, inside its member's share |
| A launch asking for 64 CPUs and 200 GiB | accepted | refused above the operator's ceiling, with the ceiling in the error |
| CPU short, memory fine | nothing reacts; no one is told | shown per session and per machine (phase 1); spares not started under CPU pressure (phase 3) |
| A test run in the background when the turn ends | VM saved after 5 minutes if the run is waiting on disk or timers | VM stays awake while the session's processes are running or waiting on disk |

**What a person sees when their session is held back.** Today nothing:
the session's CPU figure is the guest's own (`internal/runtime/vm/stats.go:126-137`)
and no code reads a unit's `cpu.stat`. Cloudfield can say it truthfully
from the host: the VM unit's `cpu.pressure` gives the time its threads
waited, and `cpu.stat`'s `throttled_usec` gives the part that was the
session's own quota. That supports two sentences and no more: "waited for
CPU 38% of the last minute: the machine is busy" and "waited for CPU 12%
of the last minute: this session is at its limit of 2 CPUs". It must not
say which other session caused it. A frozen or saved VM is a different
state and is already shown.

## 6. The plan

Each phase is useful alone. Each names what it costs and what to measure
before the next.

### Phase 0: no server change

1. **Run several test packages at once.** `make test` passes `-p 4` when
   the machine has fewer than four CPUs (`Makefile:228-229`). Cost: one
   line and a sentence in `docs/testing.md`. Measure: unit test wall time
   and the count of failing packages in a session, before and after;
   stop at four, where the failures did not change.
2. **Read four numbers on the host.** Which setting gives one CPU; the
   host's CPU threads and memory; `/proc/pressure/cpu` at a busy hour;
   and for one busy session's unit `aether-vm-<key>.service`, `nr_throttled`
   and `throttled_usec` in its `cpu.stat`. The last one says whether the
   9 to 18% steal measured here is other sessions or the session's own
   quota paying for its hypervisor. Cost: five minutes of the operator's
   time. Nothing in this plan could read the host.
3. **Take the first numbers above one CPU.** Launch one session each with
   2 and 4 CPUs from the dashboard's launch dialog, which already has the
   option, and run `research/2026-11-29-session-cpu/scripts/queue5.sh` in
   each. Cost: about two hours of one session each. This replaces the
   guess in every row of section 3 that says "not measured".

### Phase 1: make CPU safe and visible

Four small changes; any order; each ships alone.

1. **The idle check.** Count disk wait as busy, and treat a session with
   live background tasks as awake (`sleep.go:742-743`, `596`). Cost:
   small; VMs with a stuck process stay awake longer, bounded by the
   guard, which still saves them when memory is short. Measure: saves
   that a wake ends within a minute, before and after.
2. **A ceiling.** The saved session limits gain a maximum per launch,
   defaulting to the server's own default; a launch above it is refused
   with the ceiling in the error (`handlers.go:253-257`;
   `internal/sshd/run_limits.go`). Cost: small; one settings field.
3. **A weight per member.** Each member's session units go in a slice of
   their own under `aether.slice`, all with the same weight
   (`internal/runtime/vm/unit.go:30`, `39`; Docker's cgroup parent,
   `internal/runtime/docker_cgroup.go:15`). Cost: medium; one transient
   unit per member; needs a test with frozen VMs in a slice. Measure: two
   members, one with eight spinning sessions and one with one; the one
   gets half the machine.
4. **Held back, shown.** The host reads each session unit's `cpu.pressure`
   and `cpu.stat`; the session's details and the capacity view show the
   two sentences of section 5; the machine view shows CPU pressure beside
   memory. Cost: medium. This is also the instrument phases 2 and 3 are
   judged with.

### Phase 2: two vCPUs on this server, as a trial

Change the saved session limit from 1 to 2. It applies to sessions
launched afterwards. Run it for three working days.

- Keep it if: the brake's freezes and the guard's saves of working VMs
  per day do not rise, host CPU pressure (`some avg60`) stays under an
  agreed figure, and the local check times of phase 0 improve.
- Go back to 1 if freezes or saves of working VMs rise. The cause would
  be memory, and the answer is then memory (the multi-machine plan), not
  CPU.
- Cost: none to build. Risk: higher memory peaks while it runs.

### Phase 3: only if phase 2 held and sessions are still held back

1. **Four vCPUs, the same way,** with the per-member weights of phase 1
   doing the sharing. On a server with one member and a handful of
   sessions the product default of `min(8, host CPUs)` already is this.
2. **Do not start a spare VM while the host is short of CPU** (#1234's
   spare boots right after a launch, when the session wants the CPU
   most). Cost: small, one more condition on the spare.
3. **Quota headroom** for the hypervisor's threads, if phase 0's
   `cpu.stat` read shows throttling at one busy vCPU.
4. **Multi-machine:** hosts report CPU threads and CPU pressure beside
   memory. Placement stays by free memory; between machines with room,
   prefer the one with lower CPU pressure. CPU never refuses a launch.

### What not to build

- A CPU option in the CLI, the connector or sub-session launches, a saved
  default per person or per workspace, or machine classes. Nobody should
  have to guess a number, and an agent launching a sub-session has no
  basis for one.
- vCPU hotplug, or an agent asking for a burst.
- `cpu.max.burst`, sched_ext, CPU pinning or cpusets.
- A shared build service or remote test execution.
- Admission by the sum of vCPUs.

## Decisions for the owner

1. **Is CPU something a member ever chooses?** Recommended: no. The
   operator sets one default and one ceiling; the launch dialog's
   existing CPU field stays for now, under the ceiling.
2. **Run tests four packages at a time in sessions now (phase 0.1)?**
   Recommended: yes. It is measured, free, and reversible.
3. **Will you, or whoever operates the server, read the four host
   numbers (phase 0.2) and run the two trial sessions (phase 0.3)?**
   Recommended: yes, before anything is built. Without them, two vCPUs is
   a guess.
4. **Build phase 1 before raising CPU?** Recommended: yes, all four, the
   idle check first because it loses work today.
5. **Raise this server to two vCPUs as a three-day trial (phase 2), and
   what ends it?** Recommended: yes, after phase 1's "held back" figures
   exist; ended by any rise in freezes or saves of working VMs.
6. **Is the merge queue the next thing to look at?** Recommended: yes.
   It holds a pull request a median 117 minutes and a third of its runs
   fail. That is outside this plan and larger than anything in it.

## Not established

- Anything at more than one vCPU: the speed-up of any check, the memory
  per vCPU, boot and wake time, the effect of overcommit on this host.
- Which setting gives one CPU on the owner's server; the host's size, how
  many sessions are awake, and its CPU pressure.
- Whether the steal measured (9 to 18% under a one-thread spin, 21% at
  half load) is other sessions or the session's own quota.
- How a lead's 211 minutes before "ready" split between the model, local
  checks and waiting on pull request CI.
- Why the end-to-end suite took 3 hours for 28 tests in one sandbox and
  ran whole in two others the same day.
- The dashboard end-to-end suite's own CPU profile: not run here.
- Whether the guest's page cache trimming causes part of the disk wait.
- Whether a weight per member behaves with frozen VMs in the slice, and
  the scheduler's cost with many sibling groups.
- Whether Cloudfield's guest kernel has ACPI, paravirtual spinlocks and
  an idle tick-less configuration.
- Why the first session's build cache was empty at start.
- The test failures in every run measured here (five packages without
  the race detector, eight with it) were not looked into; the timings are
  of runs that did not pass.
- Everything listed as not established at the end of E3, E4 and E10.

## Review

Not yet reviewed.
