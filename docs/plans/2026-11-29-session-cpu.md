# How Much CPU a Session Gets

**Goal:** an agent's builds and tests stop being the slowest part of
shipping, without one session starving the others on the machine, and
without anyone having to think about CPU.

**Status:** proposed 2026-11-29; the owner decided on 2026-11-30
([Decisions for the owner](#decisions-for-the-owner)): phase 1 and phase
0.1 are built first, each as its own pull request. This document is
research and a plan and changes no product code. The owner asked for it on 2026-11-29, after the
session that relays his requests (his liaison) remarked that every session
sandbox has one CPU and suggested four ways to give sessions more: "that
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

1. **Nobody chooses CPU.** A session's CPU stays one number that the
   server's admin sets (it exists: Settings → Server → Session limits, or
   the `--run-cpus` flag). The product's default is `min(8, host CPUs)`;
   one CPU is how the owner's server is set up, not what Cloudfield ships.
2. **One CPU is the wrong number for some work and not the problem for
   other work.** The Go unit tests compute for 19% of their run; running
   four packages at once on the same one CPU cut them from 869 to 1144 s
   down to 576 and 668 s (without the race detector; with it the gain is
   smaller and costs memory). The dashboard's unit tests are the
   opposite: 94% busy for 16 to 18 minutes, with two workers queueing
   for one CPU.
3. **Measure before raising it.** Nothing in this research ran above one
   CPU, and the host could not be read. One read of the host and one
   matched run at 1, 2 and 4 CPUs replace every guess below. Then try two
   CPUs on a few sessions beside one-CPU controls, with a stop rule.
4. **Memory decides, not CPU.** The owner's liaison reports that sessions
   on this machine were stopped for memory while they worked (frozen in
   place, or saved to disk), one for 45 minutes. More CPUs raise what a
   session touches at once: the dashboard's tests took 2.1 to 2.5 GiB
   here. The trial ends on what it does to the other sessions (freezes,
   saves, their waits for CPU), not on speed.
5. **Build three things first, each useful alone:** show a session
   that is held back (waiting for CPU), frozen or saved, to the person
   and to the agent;
   stop a launch from asking for more than the server's limits; and
   count, then stop, VMs saved while a check still runs in them. Do not
   build a CPU chooser, vCPU hotplug, bursts on request, or a build
   service.

More CPU does not touch the merge queue: a merged pull request spent a
median 117 minutes in it and 36% of its runs failed. How much of the
211 minutes before "ready" is waiting on CPU could not be measured.

## Terms

| Term | Meaning |
| --- | --- |
| vCPU | A virtual CPU of a session VM. On the host it is one thread. `nproc` in the session is the number of vCPUs |
| Quota | A cap on CPU time: `CPUQuota=200%` lets a VM's threads use two cores' worth of time per period, however many vCPUs it has. The kernel's `cpu.max` |
| Weight | A share under contention: when CPUs are short, sibling groups get time in proportion to their weights; when CPUs are free, a weight limits nothing. The kernel's `cpu.weight` |
| Overcommit | More vCPUs across all awake VMs than the host has CPU threads |
| Steal | Time a vCPU wanted to run and the host did not run it. The guest sees it in `/proc/stat` and cannot tell why |
| Pressure | The kernel's count of time tasks waited for a resource (`/proc/pressure/cpu`, or `cpu.pressure` of a cgroup). `some` is the share of time at least one task waited |
| Held back | A session whose vCPUs waited for the host: for other sessions (contention) or for its own quota (throttling) |
| Brake, guard | The two memory protections: the brake freezes VMs when free memory falls under the floor; the guard saves VMs to disk |
| Admin | A member with the super admin role, who can change the server's session limits (`internal/sshd/run_limits.go:27`) |
| Lead | A session that directs sub-sessions (builders, reviewers) |

## Today

How a session's CPU and memory are set (E1, checked again on `main` in E7):

| What | Value | Where |
| --- | --- | --- |
| Default limits | `min(8, host CPUs)` CPUs, 8 GiB, 4096 processes | `internal/scheduler/capacity.go:79-85` |
| Order of precedence | the launch's own limits, then the saved session limits, then `--run-cpus`, then the default; per field | `capacity.go:95-105` |
| VM: vCPUs | the CPU limit rounded up, at most the server's CPU count | `internal/runtime/vm/engine.go:320-326`, `569` |
| VM: quota | `CPUQuota` of the limit, on the VM's systemd unit. A limit of 0.5 gives one vCPU with half a core of quota. The quota also covers Cloud Hypervisor's own threads, the file server and the monitor | `engine.go:661-663`; `internal/runtime/vm/monitor_linux.go:29-33`, `313-322` |
| VM: weight | none on the unit; all session units sit in `aether.slice` (`CPUWeight=50`); the server has `CPUWeight=10000` | `engine.go:652-667`; `internal/serversetup/unit.go:52-56`, `103-111` |
| VM: memory | guest RAM = limit + limit/32 + 432 MiB; unit cap 512 MiB above that; no host swap; free pages handed back within about 30 s | `engine.go:67-76`, `332-339`, `570-571`; `docs/vm-guest.md:173-176` |
| Container | `NanoCPUs` and `Memory` only; no weight | `internal/runtime/docker.go:339-343` |
| Inside the guest | the session's cgroup sets no CPU controller | `internal/guest/helper/cgroup_linux.go:51`, `108` |
| Who can set a launch's limits | anyone who can launch: from the launch dialog's Session tab, and through the assistant with approval. The CLI, the connector and sub-sessions cannot send limits | `internal/sshd/handlers.go:253-257`, `497-502`; `internal/assistant/rules.go:123-126`; E7 §1 |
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

Three things in the current code matter as much as the CPU count:

- **The idle check reads one second of CPU.** A VM whose agent ended its
  turn is saved to disk after 5 minutes unless one one-second sample shows
  the guest more than 50% busy; waiting on disk counts as idle
  (`internal/scheduler/sleep.go:24-27`, `734-749`). A turn that is still
  running, work the agent waits for, a working sub-agent, terminal
  activity and checkout changes all keep the VM awake; a background task
  the agent is not waiting for does not (`sleep.go:582-615`). The unit
  tests measured below kept the CPU 18 to 19% busy, so such a run, left
  behind when the turn ends, would read as idle. That is derived from the
  code and the measurement; a save that interrupted a check was not
  observed with its cause.
- **The brake freezes VMs whose agent is mid-turn,** and the guard saves
  working VMs when no idle one is left (`vm_freeze.go:98-140`;
  `vm_memory.go:107`, `327-338`). In this session the VM stopped running
  five times in the first hour, for 6 to 18 s each
  (`M/session-sampler.csv`, column `not_running`); the
  first session's measurements were interrupted for up to 42 minutes
  (`M/validity.md`). Which protection stopped it each time cannot be
  read from inside a VM. A freeze is shown today only as a count for the
  whole machine (`web/src/routes/settings/machines.tsx:269`), not on the
  session it stopped.
- **A spare VM** is kept for 15 minutes for a member who launched
  recently, with the launch's limits, started right after the member's own
  agent opens (#1234; E7 §2). Its boot competes for CPU with that session.

Which path gives one CPU on the owner's server is not established:
`--run-cpus 1`, saved session limits of 1, a launch's own limit, or a
server process that itself sees one CPU (E7 §4). A limit of 0.5 would
also show one vCPU; the one-thread spin below got 82 to 95% of a core, so
the quota here is not half a core. The sandbox this was written in reports
one CPU, 8 GiB, and a six-core desktop processor model in `/proc/cpuinfo`.

## 1. What the work needs

All numbers are from one session sandbox with one vCPU, on the shared
server while other sessions worked. One measurement ran at a time. Before
each, a 20 s one-thread spin recorded how much of the vCPU the host was
giving: 82 to 95% tonight (`M/summary.md`, labels `pre-…`). The method,
every raw sample and what each number cannot show are in `M` and the
research README. "Busy" is the guest's user, system and interrupt time
over wall time; "disk wait" is what the guest records as waiting for I/O.

| Check, on one vCPU | Wall | Busy | Disk wait | Runs |
| --- | --- | --- | --- | --- |
| `go build ./...`, cold cache | 151 s, 185 s, 134 s | 84%, 70%, 89% | 1%, 8%, 1% | 3 |
| `go test -run '^$' ./...` (compile the test binaries) | 182 s | 85% | 1% | 1 valid of 2 |
| The same with `-race` | 443 s, 421 s | 68%, 70% | 1%, 1% | 2 |
| `go test ./...`, one package at a time (the default at one CPU) | 1065 s, 869 s, 1144 s | 18%, 19%, 19% | 40%, 25%, 40% | 3 |
| `go test -p 4 ./...` | 576 s, 668 s | 29%, 27% | 56%, 56% | 2 |
| `go test -p 8 ./...` | 433 s | 40% | 39% | 1 |
| `go test -race ./...`, one package at a time | 2414 s, 1880 s | 45%, 55% | 20%, 11% | 2 |
| `go test -race -p 4 ./...` | 1160 s | 92% | 1% | 1 |
| `go test -race ./internal/scheduler` | 475 s | 36% | 40% | 1 valid of 2 |
| `tsc --noEmit` in `web/` | 27 s, 27 s | 87%, 88% | 4%, 1% | 2 cold |
| `bun run test` in `web/` (vitest) | 954 s, 1056 s | 94%, 91% | 0%, 0% | 2 |
| `bun run build` in `web/` | 50 s | 91% | 3% | 1 |
| `make lint`, Go build cache warm | 450 s | 80% | 3% | 1 |

The second point, GitHub's four-vCPU runners with a restored build cache
(E2, E8): unit tests 341 s without the race detector and a median 555 s
with it, lint 158 s, the dashboard's unit test step 600 to 672 s, each
end-to-end shard 15 and 19 minutes.

What the numbers show:

- **Two kinds of work.** Compiling, type checking and the dashboard's
  unit tests are CPU-bound: 68 to 94% busy. Running the Go tests is not:
  19% busy, 25 to 40% disk wait, 3 to 6% steal, and the rest idle, in tests
  that sleep, poll and wait on timers. One package took 298 s with
  `GOMAXPROCS=1` and 74 s with 8 on the same one CPU, using about one
  second of CPU each time (`M/summary.md`, `coordtransport-*`).
- **Tools size themselves by `nproc`, and at one that is wrong for
  waiting work.** `go test` runs as many packages at once as there are
  CPUs. Telling it four on the same one CPU took the run from 869 to
  1144 s down to 576 and 668 s (a quarter to a half less), and eight to
  433 s, against the four-vCPU runner's 341 s. The same nine tests failed
  in the four runs of the second session, at one, four and eight
  (`M/failures.md`), in the same five packages as the first session's
  two runs (`M/packages.txt`), so they fail for the sandbox, not for
  load; why was not looked into. The cost is small, not
  nothing: free memory fell 710 MiB during the run at one package, 738
  and 746 at four, 900 at eight (`M/windows.md`), and the guest's own CPU
  pressure rose from 9% of the run to 20% and 36% (`M/summary.md`). What
  it costs neighbours on the same disk was not measured. Under the race
  detector the same change saves less and costs more (phase 0.1).
- **The dashboard's unit tests need a second CPU.** Vitest is capped at
  two workers (`web/vitest.config.ts:15`). On one vCPU something waited
  for the CPU during 95% of the run (`M/summary.md`, `web-test-*`, CPU
  pressure),
  one and five tests failed in the two runs, and free memory fell 2.1 to
  2.5 GiB. This is the check where two vCPUs should help most, and four
  should add nothing.
- **The floor of the Go tests is one package.** `internal/scheduler`
  alone runs 233 to 407 s without the race detector (`M/packages.txt`);
  no `-p` goes below it. Splitting that package, or the waits in it, is
  worth more than a core.
- **"Disk wait" is not known to be the disk.** The guest's disks and
  shared folders are served by Cloud Hypervisor and the file server,
  which run inside the VM's own quota (`engine.go:622-640`;
  `monitor_linux.go:315-320`). When those threads wait for a host CPU the
  guest records disk wait, not steal. Whether more vCPUs, more quota or a
  faster disk would shorten it can only be read on the host (phase 0).
- **One CPU makes tests fail, not only slow.** Of 239 pull requests
  opened or merged from 2026-11-25 to 29, 24 describe a local run that
  was incomplete or failed on timeouts their author puts down to one CPU
  or load, and 15 skipped a check for time: `make lint` "about 40
  minutes", the scheduler package under the race detector 49 minutes,
  the dashboard's unit tests 15 to 18 minutes with 5 s timeouts failing
  (E9). These are self-reports, not measurements; lint took 450 s here
  with a warm Go build cache.
- **An agent's own sub-agents are CPU work too.** A session that ran ten
  sub-agents on its one vCPU read `/proc/pressure/cpu` at
  `some avg10=99.96`, and a workflow started 2 of 8 agents and held the
  rest (#1130, quoted in E9; its time cost was not measured). A lead that
  fans out is CPU-bound on the agent side, whatever its tests do.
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
or four vCPUs; the runners are a different machine with slower cores and a
warm cache. Parallelism was shown by `-p` and `GOMAXPROCS` on one CPU,
which shows how much of the work is waiting, not how fast it computes on
more cores.

### How much of a session's life is CPU-bound

The queue's share is measured. The share of local checks inside a lead's
working time is not.

- **Measured, GitHub (E8):** 119 pull requests merged in 48 hours. Median
  life from first commit to merge 387 minutes: 211 before it was marked
  ready, 0.2 from ready to queued, 117 in the merge queue (medians of
  each part; they do not add up). A queue run takes 32 minutes; for the
  92 pull requests whose merging run could be matched, the median wait in
  line before it started was 55. Of 143 finished queue runs 52 failed
  (36%). In 25 of the 52 a KVM or Windows job failed, which no session
  sandbox can run at any CPU count; the integration job failed in 16,
  the build and unit test job in 16, the second end-to-end shard in 7. The 33 pull
  requests that left the queue at least once spent a median 521 minutes
  in it.
- **Measured, here:** with no check running, this session's sandbox (the
  agent program at work, no sub-agents) was 6% busy over five minutes
  (`M/summary.md`, `agent-only-300`). An agent waiting on the model
  uses little CPU; ten sub-agents at once do not (section above).
- **Reported by others:** studies put model inference at 71 to 98% of an
  agent's run time on benchmarks, and another puts tool execution at 55
  to 60%; one platform reports that a typical sandbox spends more than
  half its life under 6% of its peak CPU (E4 §10; E10 §C).
- **Not established:** which checks a lead runs locally per pull request,
  how often, and whether the model works meanwhile. One full pass at one
  CPU is about an hour of machine time without lint or the end-to-end
  suite (race tests 31 to 40 minutes, dashboard tests 16 to 18,
  compiling for the race detector 7, at the timings above); most pull
  requests do not run all of it (E9).
  GitHub cannot see local work, and no session's transcript was read.

```mermaid
flowchart LR
  A["Before ready: 211 min<br/>model, local checks, PR CI<br/>(split not established)"] --> B["Ready to queued: 0.2 min"] --> C["Merge queue: 117 min<br/>a run is 32; the wait in line 55"]
```

What that means for sharing: sessions are idle on CPU most of the time and
want all of it in bursts. A fixed small share per session wastes the
machine; a reservation per session would refuse launches for CPU nobody
is using. The design that fits is a small guarantee and a shared burst,
which is what the platforms built for agents do (section 2).

The workaround now in force, "run only the affected specs; the merge
queue's two end-to-end shards are the whole-suite run", moves the failure
from the session to the queue. Its cost: a failure is found after the
wait in line (a median 55 minutes) plus up to 19 minutes of the shard, in
a queue everyone shares. A stale assertion in someone else's spec did
that to #1307 (E9).

## 2. The mechanisms and their costs

Sources for every sentence are in E3 and E4, checked again in E6; E10 is
the digest.

**A vCPU count is a ceiling on parallelism, not an amount of CPU.** CPU
time comes from the host cgroup holding the VM's threads. A weight shares
by proportion among busy siblings and limits nothing when CPUs are free;
it guarantees no minimum
(<https://docs.kernel.org/admin-guide/cgroup-v2.html>). A quota is a hard
cap on time summed over all CPUs; a group that uses it up waits for the
next period (<https://docs.kernel.org/scheduler/sched-bwc.html>).

**More threads than quota stalls.** Eight busy threads under a two-CPU
quota use the period's time in a quarter of it and then all stop; Go
documents this as the worst case for `GOMAXPROCS`
(<https://go.dev/blog/container-aware-gomaxprocs>). A guest cannot see a
host quota, so its runtimes size themselves to the vCPU count (inference;
E10 §A). Cloudfield keeps quota equal to vCPUs for whole numbers, but the
quota also pays for Cloud Hypervisor's own threads and the file server,
so a session doing disk work at full CPU can still be throttled (not
measured).

**A guest cannot tell throttling from a noisy neighbour.** Both arrive as
steal (kernel code reading, E6 #15; Fly's users made exactly this
misreading,
<https://community.fly.io/t/postgres-primary-flapping-health-checks-89-cpu-steal-time-on-shared-cpu-2x/28500>).
Only the host can tell, and only roughly: see
[what can be said truthfully](#what-a-person-and-an-agent-see).

**More vCPUs than cores is fine while guests are mostly idle and costly
when they are not.** A vCPU that is descheduled while holding a kernel
lock makes the guest's other vCPUs spin
(<https://lwn.net/Articles/289039/>). The guest kernel is built with
paravirtual spinlocks, which soften this, and they are off at one vCPU
(`images/kernel/config-x86_64:59`; E10 §A); whether they are active at two
on this hypervisor is not established. One vendor's guidance: overcommit
by two works well if vCPUs stay under 50% load, and above eight vCPUs per
physical core "will most likely lead to a malfunctioning and unstable
system"
(<https://documentation.suse.com/sles/15-SP4/single-html/SLES-virtualization-best-practices/>).
For a host with 12 threads:

| Awake sessions | 1 vCPU each | 2 vCPUs each | 4 vCPUs each |
| --- | --- | --- | --- |
| 10 | 0.8 per thread | 1.7 | 3.3 |
| 20 | 1.7 | 3.3 | 6.7 |
| 40 | 3.3 | 6.7 | 13.3 |

How many sessions are awake on the owner's server, and how many threads
it has, are not established. With simultaneous multithreading there is one
more unknown: Cloud Hypervisor's default keeps vCPUs of different VMs off
the two threads of one core
(<https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/cpu.md>,
`core_scheduling=vm`; Cloudfield passes no other value, `engine.go:569`).
If that is in effect, many one-vCPU VMs can use about half the threads,
and the time a vCPU sits beside a forced-idle sibling reaches the guest as
steal. That would fit the steal measured at half load, where no quota can
be the cause (12 s of steal against 22 s busy in the morning, 5 s
against 28 s at night, `duty-50-*`); it is an inference, to be read on
the host.

**Changing vCPUs on a running VM is possible and nobody relies on it.**
Cloud Hypervisor can add vCPUs up to a `max` fixed at boot; the guest
must bring each online
(<https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/hotplug.md>).
Cloudfield sets no `max` (`engine.go:569`); its guest kernel has ACPI,
the firmware interface hotplug uses (`images/kernel/config-x86_64:62`).
Firecracker
parked the feature after a prototype cost about 30 ms per vCPU
(<https://github.com/firecracker-microvm/firecracker/issues/2609>). Fly
adjusts quotas, not vCPUs. A quota or weight can be changed live with
`systemctl set-property`.

**What more vCPUs cost.** In fixed memory, boot time and wake time: no
source gives a number, and Cloudfield's wake work was tested at one and
two vCPUs only (E10 §B). An idle vCPU costs the host a short poll each
time it goes idle, charged to the VM's quota
(<https://docs.kernel.org/virt/kvm/halt-polling.html>); the guest kernel
stops its timer tick when idle (`config-x86_64:27`). The size of that at
forty VMs is not established. A saved VM keeps its vCPU count and quota
when it wakes (`internal/runtime/vm/save.go:436-446`), so a changed
default reaches a session only at its next launch, and going back does
too. A frozen VM uses no CPU. What is measured is the memory a session
touches when it runs more at once: see
[section 4](#4-memory-is-the-binding-limit).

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
| (a) Two vCPUs for every session | the agent program, its sub-agents and a build stop sharing one core; the dashboard's tests have two workers; tools that size by `nproc` double their parallelism; no build, the setting exists | not measured: nothing here ran at two; doubles what busy sessions ask of a host already giving 82 to 95% of one core; raises peak memory on a machine short of memory; cannot be undone for running sessions | a trial on a few sessions with controls and a stop rule (phase 2), after phases 0 and 1 |
| (b) A launch asks for more CPU; a saved default | it exists in the launch dialog | a person, or an agent launching a sub-session, must guess a number; with no ceiling one launch can take every core and any memory; every platform that offers a choice also has an admin ceiling | do not extend it. Clamp it to the server's limits (phase 1) |
| (c) Burst: more vCPUs than a share, weights when busy | fits bursty, mostly idle load; uses idle CPU; what Modal, Nomad and Kubernetes-without-limits do; the product's own default is already this (8 vCPUs each, equal split) | with no weight per member a lead with eight sub-sessions takes nine shares; more vCPUs than cores under real contention; higher memory peaks | the direction, in steps: two (phase 2), then four, with fairness between members first (phase 3) |
| (d) Keep one vCPU, run heavy checks elsewhere | CI and the merge queue already do | the failure arrives an hour later, in a shared queue where 36% of runs already fail; a build service is a second system to run | keep CI as the final gate; do not build a build service |
| (e) Run more at once on the CPU a session has | measured for the Go tests without the race detector: 869 to 1144 s down to 576 to 668 s | helps only waiting work, in this repository; nothing for compiling, lint or the dashboard's tests; denser bursts of CPU and disk for neighbours, not measured | phase 0, for this repository's own tests |
| (f) Count, then stop, saves of a VM with a check still running | a run that never finishes because its VM was saved is the worst case | not yet observed with its cause; a naive fix keeps every dev server's VM awake and pushes the guard onto working VMs | phase 1: count first, then a bounded hold |
| (g) Clamp a launch's limits to the server's | closes a hole that exists today for memory as well as CPU; no new setting | launches that ask for more than the server's limits today would get less | phase 1 |
| (h) A share per member, not per session | one member's sessions cannot crowd out another's; a lead's sub-sessions share the lead's share | moves every VM's cgroup, and the brake writes to that path with no lookup (`internal/runtime/vm/freeze.go:35-41`): a wrong path leaves VMs running under the memory floor; changes nothing on a server with one active member; the owner's own sessions would share one share | phase 3, only if several members work at once and the host is short of CPU |
| (i) Show that a session is held back, frozen or saved, and why | the only way a person or an agent can tell a slow machine from a slow test; needed to judge every later phase | host-side reads per VM unit | phase 1, first |
| (j) Quota headroom for the hypervisor's own threads | a session at full CPU with disk work is throttled by its own VM's overhead | the size of the effect is not measured | read in phase 0, build only if it shows |
| (k) Warm build caches | compiling is CPU-bound; a member's sessions are meant to start from the member's newest cache | the first session's cache was empty at start and why is not established (research README); this one's held 2.6 GB | find out why; no design change |
| (l) vCPU hotplug, an agent asking for a burst | CPU only when wanted | needs `max` at boot, guest onlining, a protocol and a policy; no platform relies on it | do not build |
| (m) `cpu.max.burst`, a custom scheduler (sched_ext), pinning sessions to cores | | burst does not help a steadily busy session and systemd cannot set it; sched_ext has no stable interface; pinning wastes an idle machine | do not build |
| (n) Count CPU in admission (sum of vCPUs) | refuses before the machine is slow | would refuse launches for CPU that idle sessions are not using; memory is what runs out | do not build. Use CPU pressure, and only to hold back spares (phase 3) |
| (o) A cap per member on memory or on sessions working at once | memory has no fairness at all: eight sub-sessions compiling at once can trip the brake, which freezes everyone's VMs | a new limit people hit; belongs with the memory protections and the multi-machine plan | not in this plan; named because it is the larger gap |
| (p) Set tool flags in every session's environment (for example Go's `-p`) | the fix of (e) for every user's project | Cloudfield would be guessing at each language's tools; more vCPUs do the same for all of them | do not build |

## 4. Memory is the binding limit

The owner's liaison reports that on 2026-11-29 the server froze or saved
lead sessions' VMs for memory while they worked, one for 45 minutes; the
first session of this research stopped when the server ran short of
memory, and this one's VM stopped five times. No session reported being
stopped for CPU. Any CPU change has to be judged by what it does to
memory.

What more vCPUs do to memory:

- **Fixed cost per vCPU:** not established; no source or code gives a
  number (E7 §3; E10 §B). Guest RAM and the unit's cap depend on the
  memory limit only (`engine.go:332-339`).
- **Peak memory rises with what runs at once.** Measured on one CPU by
  the fall in the guest's free memory, sampled every 10 s
  (`M/windows.md`): Go unit tests one package at a time 710 MiB, eight at
  a time 900 MiB; the dashboard type check 1.3 GiB in one process; the
  dashboard's unit tests, two workers, 2.1 and 2.5 GiB; lint 1.5 GiB;
  the Go tests under the race detector, four packages at a time,
  2.7 GiB. Building everything from an empty cache took 644 MiB with one
  compile step at a time and 826 MiB with eight (`coldbuild-*-retake`),
  so compiling in parallel costs little; tests in parallel cost more. With more
  vCPUs the Go compiler runs that many compile steps at once. The
  guest's memory limit does not change, so the worst case per session is
  the same 8 GiB; what rises is how often several sessions peak together.
  These are the guest's figures; what the host unit held was not read.
- **Admission does not count it.** A launch claims 512 MiB whatever its
  limit and after that the server relies on the host's free memory
  (`capacity.go:45-47`, `254-258`). The brake is what catches a peak, by
  freezing every VM it may, other members' included
  (`vm_freeze.go:74-79`).
- **A thawed VM with more vCPUs refills memory faster.** The brake thaws
  one VM per check (`vm_freeze.go:147-160`); whether two vCPUs make
  freeze and thaw cycle is not established.
- **It may also shorten the peaks.** A build that finishes sooner holds
  its memory for less time, and the guest hands free pages back within
  about 30 s. Whether that outweighs the higher peak is what the phase 2
  trial measures.

When CPU, not memory, is short, the memory protections do nothing. The
guard's stall figure is the host's memory pressure: every task stalled
on memory for 60% of the last ten seconds (`full avg10 >= 60`), lasting
30 s (`vm_memory.go:20-24`; `internal/sysstats/host.go:322-328`);
admission's is the server's own memory pressure (`capacity.go:431-447`).
A host out of CPU with memory to spare admits every launch, starts spare
VMs, and slows everything; tests with timeouts then fail (section 1). The
reverse coupling exists too: a guest reclaiming memory spends CPU on it,
on the one vCPU it has (the helper trims the page cache every 10 s,
`docs/vm-guest.md:176-189`), and pages it trimmed are read from disk
again. Whether that is part of the disk wait measured here is not
established.

## 5. Fairness and safety

| Case | Today | After the plan |
| --- | --- | --- |
| One member's sessions against another's | equal share per session, so the member with more busy sessions gets more | unchanged until phase 3; then equal share per member with busy sessions, if the owner decides so |
| A lead with eight sub-sessions | nine shares; each is charged to the session's owner (`internal/children/dispatch.go:194-205`) | unchanged until phase 3 |
| A runaway build | capped by its quota; competes as one session | the same |
| A launch asking for 64 CPUs and 200 GiB | accepted | given the server's limits, and told so (phase 1) |
| CPU short, memory fine | nothing reacts; no one is told | shown per session and per machine (phase 1); spares held back under CPU pressure (phase 3) |
| A check still running when the turn ends | VM saved after 5 minutes if one sampled second is under 50% busy | counted (phase 1); then held awake for a bounded time |
| A VM frozen or saved while its agent works | shown as a count for the machine | shown on the session, to the person and the agent (phase 1) |

### What a person and an agent see

Today nothing: a session's CPU figure is the guest's own
(`internal/runtime/vm/stats.go:126-137`), no code reads a unit's
`cpu.stat`, and a freeze shows only as a machine-wide count.

The host has three signals per session, each over an interval, and none
alone is the answer:

| The guest's own CPU pressure | The VM unit's CPU pressure on the host | Throttled periods (`nr_throttled` over `nr_periods`) | Meaning | What helps |
| --- | --- | --- | --- | --- |
| high | low | none | the session wants more at once than it has vCPUs, and the machine has room | more vCPUs |
| any | high | none | the machine is busy | nothing for this session; more vCPUs make it worse for the others |
| any | high | many | the session is at its limit | a higher limit, which the admin sets |

The dashboard's tests here are the first row as far as the guest can tell
(its CPU pressure was 95% of the run); the other two columns are on the
host.

What Cloudfield can then say truthfully, and no more: "this session
waited for CPU in 38% of the last minute: the machine is busy", and
"this session reached its limit of 2 CPUs in 12 of the last 60 periods;
an admin sets the limit in Settings → Server → Session limits". It must
say "this session's VM", because the unit includes the hypervisor's and
the file server's threads, not only the guest's work. It must not name
another session. Pressure counts time when at least one thread waited
and throttled time sums over CPUs, so the two are not shares of one
total and are shown separately. The same lines go to the agent, through
its status command, because the agent is who decides whether a timeout
was the test or the machine.

## 6. The plan

Each phase names what it costs and what to measure before the next.
Phase 0 is for this repository's own agents and for the decision; the
first change a Cloudfield user would notice is phase 1.

### Phase 0: measure, and take what is free

1. **Offer this repository's Go tests four packages at a time, as an
   option, not the default.** Without the race detector it is close to
   free: 869 to 1144 s down to 576 and 668 s, the same failures, 30 MiB
   more memory. `make test` runs with the race detector
   (`Makefile:81`, `228-229`), and there the pair taken on one evening
   says otherwise: 1880 s one package at a time, 1160 s four at a time,
   but the CPU is then full (92% busy against 55%), free memory fell
   2.7 GiB against 1.5, and beyond the nine tests that fail in this
   sandbox anyway each run failed others: one at one package, two
   different ones at four (`M/failures.md`). On a machine short of
   memory, 1.2 GiB more per session that runs it is not free. So: a
   `TEST_P` variable that `make test` passes as `-p`, unset by default,
   and a sentence in `docs/testing.md` saying when to set it. Cost: one
   line. It helps Cloudfield's own agents, not Cloudfield's users.
2. **Read the host.** An admin, on the server, at a busy hour:
   - which path gives one CPU, and why it was set: Settings → Server →
     Session limits; `cloudfield-server config show` for the `run-cpus`
     flag (`docs/install.md:580`); and the CPUs the server process may
     use, `systemctl show aether-server -p AllowedCPUs -p CPUQuotaPerSecUSec`
     (`internal/serverunit/serverunit.go:14`);
   - the machine: `nproc`, `cat /sys/devices/system/cpu/smt/active`,
     `free -m`, `cat /proc/pressure/cpu /proc/pressure/io`,
     `cat /sys/module/kvm/parameters/halt_poll_ns`, and whether the
     kernel has core scheduling, `grep SCHED_CORE /boot/config-$(uname -r)`
     where the distribution ships that file;
   - how many session VMs exist:
     `systemctl list-units 'aether-vm-*' --state=running --no-legend | wc -l`
     (this counts VMs the brake has frozen too; the unit name is
     `internal/runtime/vm/unit.go:30`);
   - for the busiest session, found with `systemd-cgtop /aether.slice`,
     twice a minute apart: in
     `/sys/fs/cgroup/aether.slice/aether-vm-<key>.service/` the files
     `cpu.stat`, `cpu.pressure` and `io.pressure`, and for each thread
     id in `cgroup.threads` there, `/proc/<tid>/comm` and
     `/proc/<tid>/schedstat`, whose second number is the time that
     thread waited for a CPU.
   The difference in `nr_throttled` says whether the steal measured here
   is the session's own quota; the threads' waiting time says whether it
   is other sessions, and whether "disk wait" is the hypervisor's I/O
   threads waiting for a CPU. Cost: fifteen minutes. Nothing in this
   research could read the host.
3. **Take the first numbers above one CPU, with a control.** An admin
   launches three sessions at the same time from the launch dialog, with
   1, 2 and 4 CPUs, on the same commit. In each,
   `sh research/2026-11-29-session-cpu/scripts/trial.sh /tmp/trial`
   and, when all three are done, the same with `reverse` added. The
   script records `nproc` (a server that sees one CPU gives one vCPU
   whatever is asked, `engine.go:320-326`), starts each session from an
   empty build cache of its own, and times compiling, the Go tests one
   and four packages at a time, the scheduler package under the race
   detector, and the dashboard's checks. Then, in each, a fan-out of
   eight sub-agents, and at two vCPUs `dmesg | grep -i spinlock` for
   whether paravirtual spinlocks are on. Read each session's unit on
   the host as in step 2 while it runs. Cost: about an hour a pass at
   one CPU, so an evening for three sessions, on a quiet one.

### Phase 1: see it, and bound it

Three changes; each ships alone.

1. **Held back, frozen, saved: shown on the session.** The host reads
   each session unit's `cpu.pressure` and `cpu.stat` over an interval;
   the session's details, the machine view and the agent's status
   command show the lines of section 5, and a freeze or a save for
   memory with its duration. New counters: seconds of VMs frozen, saves
   of working VMs, and saves of VMs with a live background task, each
   per hour of awake VM. Before it ships, the table of section 5 is
   checked against three planted workloads: one held by its quota only,
   one by a busy machine only, one queueing on its own vCPUs. Cost:
   medium, the largest of the three. This is the instrument every later
   step is judged with, and the only item here a user would have asked
   for.
2. **Clamp a launch's limits.** A launch may ask for less than the
   server's session limits, never more, unless an admin launches it; the
   launch's receipt says what it was given. It applies to CPU, memory
   and processes, from the launch dialog and the assistant; a
   fractional CPU limit is compared as the number it is; an empty
   field inherits as today; it is checked when a launch is first
   accepted, not when a queued or retried launch replays
   (`handlers.go:253-257`, `268-300`), and lowering the server's limits
   does not touch sessions that exist. No new setting. Cost: small.
   Launches that ask for more than the server's limits today would get
   less: that is the point, and it needs a line in the release notes.
3. **Saves under a running check: count, then hold.** The counter of
   item 1 says how often a VM is saved with a background task alive. If
   it happens, hold a VM awake while such a task has used CPU in the
   last five minutes (an average, not one second), for at most an hour
   after the turn ended; the guard still saves it when memory is short.
   A dev server that sits idle uses no CPU and does not hold its VM.
   Test both: a quiet finite check survives; an unattended dev server's
   VM sleeps. Cost: small. Measure: awake VMs and saves of working VMs
   before and after, because every VM held awake is memory the guard
   may take from a working one.

### Phase 2: two vCPUs, on a few sessions first

Not the server's default yet: the launch dialog can give single sessions
two CPUs, and a default cannot be taken back from running sessions.
After phase 1.2 only an admin can launch a session above the server's
limit, so an admin launches the trial's sessions.

- **Before:** one week of phase 1's counters at one vCPU, as the
  baseline.
- **Trial:** for three working days, an admin launches a few lead
  sessions with two CPUs (checked with `nproc`) beside leads at one, on
  the same days and the same kind of work.
- **Keep going if:** the two-CPU sessions' check times improve as phase
  0.3 predicted, and for the one-CPU sessions on the machine three
  figures stay inside the baseline week's range: seconds frozen and
  saves of working VMs, each per awake-VM-hour, and their units' CPU
  pressure.
- **Stop the same day if:** any of the three leaves the baseline's
  range, or a one-CPU control session's 20 s spin gets under 75% of a
  core twice in an hour (the lowest of the spins measured here was 82%,
  `M/spins.md`).
- **Going back:** close and relaunch the trial sessions. Do not cut a
  running VM's quota: two vCPUs under a one-CPU quota is the stall of
  section 2.
- **Then:** if it held, set the server's session limit to 2. If freezes
  or saves rose, the cause is memory and the answer is memory (the
  multi-machine plan), not CPU.
- Cost: nothing to build after phase 1.

### Phase 3: only if phase 2 held and sessions still wait for CPU

Use the table of section 5: go on only for sessions in its first row,
wanting more at once while the machine has room.

1. **A share per member,** if several members work at the same time and
   the host is short of CPU: each member's session units in a slice of
   their own under `aether.slice`. It must come with proof that freeze,
   thaw, memory accounting, save and restore work with old flat units
   and new nested ones side by side across a server restart, because
   the brake writes to the unit's path with no lookup and ignores a
   failed write (`freeze.go:35-41`; `vm_freeze.go:62-78`). It also has
   to settle how a member's id becomes a slice name (systemd nests
   slices at each dash, `internal/runtime/docker_cgroup.go:13`) and
   where containers and the omp auth broker's unit go
   (`internal/runtime/vm/unit.go:32-33`). The fairness
   test: two members with the same parallel demand get equal totals on a
   saturated machine, and an idle member's share goes to the other.
   Cost: medium to large.
2. **Four vCPUs,** only while awake sessions times four stays under
   about four per host thread at the busiest hour (the table in section
   2), and only with item 1 if several members share the machine.
3. **No spare VM while the host is short of CPU** (#1234's spare boots
   right after a launch, when the session wants the CPU most). Cost:
   small.
4. **Quota headroom** for the hypervisor's threads, if phase 0 showed
   throttling at one busy vCPU.
5. **Multi-machine:** hosts report CPU threads and CPU pressure beside
   memory. Placement stays by free memory; between machines with room,
   prefer the one with lower CPU pressure. CPU never refuses a launch.

### What not to build

- A CPU option in the CLI, the connector or sub-session launches, a saved
  default per person or per workspace, or machine classes. Nobody should
  have to guess a number, and an agent launching a sub-session has no
  basis for one.
- vCPU hotplug, or an agent asking for a burst.
- `cpu.max.burst`, sched_ext, CPU pinning.
- A shared build service or remote test execution.
- Admission by the sum of vCPUs.
- Tool flags set in every session's environment.

## Decisions for the owner

Varsh decided all seven on 2026-11-30: every recommendation stands. Each
question keeps its recommendation; the line under it is the decision.

1. **May anyone but an admin raise a session's CPU or memory?**
   Recommended: no. One number per server, set by an admin; the launch
   dialog's fields can only lower it (phase 1.2).
   **Decided:** no. Only an admin may raise a session's CPU, memory or
   process limits above the server's.
2. **Why is the server at one CPU, and may sessions have two if the
   trial holds?** Only you know whether one was chosen after an
   incident. Recommended: allow the phase 2 trial; keep one if the
   reason was memory and memory has not changed.
   **Decided:** a two-CPU trial is allowed later, after the host has
   been read (phase 0.2 and 0.3).
3. **Who reads the host (phase 0.2) and runs the three matched sessions
   (phase 0.3)?** No session can read the host. Recommended: you or your
   liaison's admin, before anything is built; it is an evening.
   **Decided:** a person reads the host on the server, before anything
   in phases 2 and 3 is built. Phase 1 does not wait for it (decision 5).
4. **Run this repository's Go tests four packages at a time (phase
   0.1)?** Recommended: as an option, not the default. Without the race
   detector it is close to free; with it, it saves 12 of 31 minutes and costs
   1.2 GiB more memory and a full CPU while it runs.
   **Decided:** as an option, not the default.
5. **Build phase 1 before any trial?** Recommended: yes, the "held
   back, frozen, saved" lines first. Without them a trial cannot be
   judged and a slow session still cannot be told from a slow test.
   **Decided:** yes, phase 1 is built before any trial.
6. **How many members work on this server at once, and is fairness
   between them worth moving every VM's cgroup?** Your own sessions,
   leads and sub-sessions, would share one share. Recommended: not now;
   revisit if phase 1's figures show one member holding the CPU.
   **Decided:** no fairness between members now.
7. **Is the merge queue the next thing to look at?** Recommended: yes,
   as its own piece of work. No session CPU touches it, and in half of
   its failed runs a job failed that a session cannot run.
   **Decided:** yes, the merge queue is looked at next, as its own piece
   of work.

## Not established

- Anything at more than one vCPU: the speed-up of any check, the memory
  per vCPU, boot and wake time, the effect of overcommit on this host.
- Which path gives one CPU on the owner's server and why; the host's
  threads and memory, whether simultaneous multithreading and core
  scheduling are in effect, how many sessions are awake, and its CPU and
  disk pressure.
- Whether the steal measured (5 to 18% under a one-thread spin, 9 to 21%
  of wall time at half load) is other sessions, core scheduling, or the
  session's own quota.
- Whether the "disk wait" of the Go tests is the disk or the
  hypervisor's I/O threads waiting for CPU.
- What a lead's 211 minutes before "ready" are made of, and so how much
  of a lead's day is waiting on CPU. Tracing a few pull requests' local
  commands would settle it; no transcript was read.
- That a VM was saved by the idle check while a check ran in it: derived
  from code and timings, not observed with its cause.
- Why the end-to-end suite took 3 hours for 28 tests in one sandbox and
  ran whole in two others the same day; the suite's own CPU profile.
- Whether the guest's page cache trimming causes part of the disk wait.
- What running more test packages at once costs other sessions on the
  same host.
- Whether paravirtual spinlocks are active at two vCPUs; the host CPU
  that idle vCPUs cost at forty VMs.
- Whether a share per member behaves with frozen VMs in the slice.
- Whether the host's I/O scheduler enforces the `IOWeight=50` of
  `aether.slice` (`internal/serversetup/unit.go:103-111`), that is,
  whether sessions share the disk fairly at all.
- Why the first session's build cache was empty at start.
- Why nine Go tests fail in this sandbox at every setting (`M/failures.md`).
- Everything listed as not established at the end of E3, E4 and E10.

## Review

Three reviewers attacked the first complete draft (`f74603b88`) on
2026-11-29, each with a fresh context and without the author's reasoning:
an Opus reviewer as a systems engineer who runs virtual machine hosts (12
findings, 2 blocking), an Opus reviewer as a product person (14, 2
blocking), and `omp` on `openai-codex/gpt-6.2-astra` (10, 4 blocking; it
could not confirm that fast mode was on). Their reports are in
[`research/2026-11-29-session-cpu/reviews/`](../../research/2026-11-29-session-cpu/reviews/).

What review changed:

- **The free speed-up was claimed for a command that was not measured.**
  `make test` runs with the race detector; every `-p` run had been
  without it. The race detector was then timed at four packages at once,
  and phase 0.1 and decision 4 say what that showed (all three).
- **The trial could not have detected harm.** Phase 2 was "set the server
  to two for three days and watch daily counts". The brake counts
  episodes, not VMs or seconds; there was no baseline, no control and no
  way back for running VMs. It is now a few sessions beside one-CPU
  controls, a baseline week, per-awake-VM-hour figures, a same-day stop
  rule and a stated way back (systems, omp).
- **Overcommit was not worked out.** Added: the table of vCPUs per host
  thread, simultaneous multithreading and core scheduling as a possible
  cause of the measured steal, and the gate on four vCPUs (systems).
- **A share per member moved from phase 1 to phase 3.** It moves every
  VM's cgroup, and the memory brake writes to that path with no lookup;
  it does nothing on a server with one active member; and it puts the
  owner's own sessions in one share, which is his to decide (omp,
  product, systems). Its test, "the one gets half the machine", could
  not pass and is replaced.
- **The idle check fix was the wrong one.** Counting disk wait as busy
  misses tests that wait on timers, keeps dev servers' VMs awake for
  ever, and feeds the guard's own probe. It is now: count the case
  first, then a bounded hold on CPU used over minutes (all three). The
  plan no longer says the idle check "loses work"; it pauses a run and
  moves its clock, and that was not observed with its cause.
- **"Held back" could not be said as written.** Pressure and throttled
  time are not shares of one total, the unit includes the hypervisor's
  threads, and a guest queueing on its own vCPUs shows in neither. The
  three signals are now shown apart, with what each means; the lines go
  to the agent as well; freezes and saves are shown on the session, not
  only as a machine count (omp, product, systems).
- **A ceiling became a clamp.** No new setting; the launch dialog's
  fields can only lower; the semantics for replays, queued launches and
  the assistant are stated (product, omp).
- **Evidence trail.** `M/windows.md`, `M/failures.md` and `M/spins.md`
  were not committed and the tables left out the second session's runs;
  one compile timing spanned a pause and is now excluded; failing tests
  are compared by name; an option row contradicted section 1 (all
  three).
- **"Disk wait" is not known to be disk** (systems). **Sub-agent
  fan-out is CPU work the draft ignored** (product). **The dashboard's
  tests are capped at two workers, and the guest kernel's configuration
  answers three "not established" items** (omp, systems).
- **The recommendation no longer ranks CPU against the queue.** The
  queue's delay is measured; the share of local checks is not, and the
  draft's "30 of 387 minutes" did not follow (omp, product).

A fourth, fresh Opus reviewer then checked the revision against the
three reports and the measurements, and found ten more points. Fixed:
phase 2's trial could not be launched once phase 1.2 clamps limits (an
admin launches it now); the queue's failures were said to be mostly jobs
no session can run, and it is half; the recommendation still ranked the
queue above the time before "ready"; phase 0.3 pointed at a script that
took three hours a pass and timed no race detector
(`scripts/trial.sh` replaces it); the stop rule did not use the
held-back figure; five figures were misattributed or loose; "sessions
are stopped for memory" was stated as this research's finding when it is
the liaison's report; and one evidence file quoted private team notes,
which are removed.

Rejected, with the reason:

- *Set Go's flags in every session's environment* (product): Cloudfield
  would be guessing at each language's tools; option (p).
- *Remove the launch dialog's CPU field* (product): once clamped it can
  only lower, which harms nothing; removing a shipped control needs its
  own reason.
- *A cap per member on memory or working sessions* (systems): real, and
  larger than anything here, but it belongs with the memory protections;
  option (o).
- *Trace representative pull requests' local commands before ranking*
  (omp): no session's transcript can be read from here; the ranking was
  withdrawn instead and the gap is listed.
- *Measure the host unit's peak memory, disk contention and a
  neighbour's latency* (omp, systems): not possible from a sandbox and
  barred by this research's rule against loading the shared machine.
  The host reads are in phases 0.2 and 0.3 and the neighbours' figures
  in phase 2; what running more test packages at once costs neighbours
  stays not established.
