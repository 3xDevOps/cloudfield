# How much CPU a session gets: research notes

**Status: parked on 2026-11-29, unfinished.** The server this session ran
on ran out of memory, so the measurements were stopped part-way. No plan
is written yet (`docs/plans/` has no file for this). What is here is the
evidence collected so far, the scripts, and the list of what is still to
measure. Nothing below is a recommendation.

The question: how much CPU should a Cloudfield session get, who decides,
and how, so that an agent's builds and tests stop being the slowest part
of shipping, without one session starving the others on the machine.

## Files

| File | What it holds | How it was made |
| --- | --- | --- |
| `evidence/01-today.md` | How a session's vCPUs, quota, weight and memory are set today, what admission and the guards assume, what a person sees. Every statement names a file and line at `d7dc9aad9` or a pull request | Read of the repository, no server queried |
| `evidence/02-ci-timings.md` | Step timings of 20 pull request runs and 20 merge queue runs on GitHub's runners | `gh` read-only API calls |
| `evidence/03-mechanisms.md` | cgroup v2 weight and quota, vCPU overcommit, steal, Cloud Hypervisor hotplug, each with the URL read | Web reading |
| `evidence/04-platforms.md` | How other platforms size CPU and what they report going wrong | Web reading through a fetch tool |
| `evidence/06-verification.md` | The claims of 03 and 04 that a plan would cite, checked again against the raw pages; three quotes corrected | `curl` of each page |
| `measurements/summary.md` | One line per measurement taken in this session's sandbox | `scripts/summary.py` |
| `measurements/validity.md` | Which measurements the VM ran through without a pause | `scripts/validity.py` |
| `measurements/packages.txt` | Unit test time per package | `scripts/packages.py` |
| `measurements/raw/` | The summary and the two-second samples of each measurement. The commands' output is not committed | `scripts/measure.py` |
| `scripts/` | The measurement scripts and the queues that ran them | |

There is no `05`: it was to be the write-up of the measurements.

## Established so far

Each line names where the evidence is.

1. **One CPU is not the product's default.** A session gets
   `min(8, host CPUs)`, 8 GiB and 4096 processes unless the server's
   `--run-cpus` flag, the limits a super admin saved in Settings > Server >
   Session limits, or the launch's own limits say otherwise
   (`internal/scheduler/capacity.go:78-104`). The VM gets that many vCPUs,
   rounded up, and a `CPUQuota` of the same size
   (`internal/runtime/vm/engine.go:317-324`, `660-661`). A launch option
   already exists in the dashboard's launch dialog; the CLI, the connector
   and sub-sessions cannot carry one (01 §1.3).
2. **This session's sandbox has one CPU and 8 GiB** (`nproc`, `free -m`,
   measured here). Which setting makes it one is not established: it takes
   one read of the server's session limits (01 §9 lists the hypotheses and
   what settles each).
3. **A launch's own limits have no ceiling and no role check**: any member
   who can launch can ask for any CPU count or memory, and admission
   counts 512 MiB whatever was asked (01 §1.4).
4. **Nothing in the server looks at CPU**: not admission, not the memory
   guard, not the capacity view, not the multi-machine plan's placement.
   Under contention CPU is split per session unit, whatever its limit;
   there is no share per member (01 §3, §5).
5. **A session VM never shows that it was held back.** The CPU figure of a
   VM is the guest's own; no code reads `cpu.stat` (01 §7).
6. **An idle check can save a VM with a test run inside it.** A VM whose
   agent ended its turn is saved to disk after 5 minutes unless one
   one-second sample of the guest's CPU is above 50% of one core
   (`internal/scheduler/sleep.go:22-27`, `703-736`, `775-795`). The unit
   tests measured here used about 17% of one core (line 8), so they read
   as idle. A saved VM's processes stop; the guest's clock is moved forward
   when it is restored.
7. **Timings on the one CPU** (`measurements/summary.md`; taken once unless
   two labels are given; cold build cache at the start):

   | Check | Wall | Share of wall the CPU was busy |
   | --- | --- | --- |
   | `go build ./...`, cold cache | 151 s | 84% |
   | `go build ./...`, warm | 12 s | 68% |
   | `go test -run '^$' ./...` (compile the test binaries) | 182 s | 85% |
   | The same with `-race` | 443 s | 68% |
   | `go test ./...` without `-race`, run 1 and run 2 | 1065 s, 869 s | 18%, 19% |
   | `go test -race ./...` | 2414 s | 45% |
   | `go test -race ./internal/scheduler` | 475 s | 36% |
   | `tsc --noEmit` in `web/`, first and second | 27 s, 5 s | 87%, 89% |

   "Busy" is the machine's user, system and interrupt time from
   `/proc/stat` over the wall time; the rest is idle, waiting for disk, or
   steal. Five packages failed in every unit test run and eight under
   `-race` (`measurements/packages.txt`); the failures were not looked
   into, so the test timings are of runs that did not pass.
8. **Most of a unit test run is waiting.** Without `-race` the two runs
   spent 414 s and 465 s idle and 423 s and 218 s waiting for disk, against
   186 s and 162 s busy. One package (`internal/coordtransport`) took 298 s
   at `GOMAXPROCS=1`, 169 s at 2, 104 s at 4 and 74 s at 8, on the same one
   CPU, using about 1 s of CPU each time. On one CPU `go test` runs one
   package at a time, because `-p` defaults to `GOMAXPROCS`.
9. **GitHub's runners, 4 vCPUs** (public repository; 02): unit tests with
   `-race` a median 555 s on pull requests and 640 s in the merge queue,
   lint 158 s, dashboard tests 600 to 672 s. They restore a Go build
   cache, so they are not the same work as line 7's cold runs.
10. **Steal.** A one-thread spin got 84 to 88% of the one vCPU; 12 to 16%
    of wall time was steal (`burn-1`, `burn-2`). At half load steal was
    still 21% of wall time (`duty-50-1`, `duty-50-2`) and when idle 3%
    (`idle-60`). At half load a one-CPU quota cannot be what holds the VM
    back, so at least that part is the host making the vCPU wait for a
    core. By kernel code reading, a quota's throttling also shows as steal
    in the guest (06 #15), so steal alone cannot tell the two apart.
11. **The Go build cache was empty when this session started**
    (`/aether-cache` held 2.1 MB), although a member's sessions are meant
    to start from the member's newest caches (`docs/environments.md`,
    "`/aether-cache` is a copy-on-write layer"). Why is not established.

## What the numbers cannot show

- **They are from one sandbox on a busy shared server.** Other sessions'
  load is in every wall time. The server ran out of memory during the
  session; that it was short of CPU too is consistent with the steal but
  not established.
- **Pauses of the VM.** Four measurements span a time when the VM did not
  run, from 21 s to 42 minutes (`measurements/validity.md`): the wall time
  is longer than what `/proc/stat` accounts for. They are marked invalid
  and are not used above. `test-race-1` has a 32 s gap in 2414 s and is
  kept with that said. The short gaps were not explained (a save that a
  wake ended, or the memory brake's freeze, are the candidates).
- **CPU time from `rusage` includes steal** on this guest: it is larger
  than the machine's busy time for the same run. The table above uses the
  machine's busy time.
- **Nothing here was measured at more than one CPU.** The effect of 2 or 4
  vCPUs is not measured; the runners' timings are a different machine with
  a warm cache.
- **Sub-agents were reading files and web pages in the same sandbox**
  during the first queue. Their CPU is in the machine's busy time, not in
  the commands'.

## Still to measure

On a quieter host, staying in the turn while each one runs:

1. `go test -p 4` and `-p 8` on the one CPU, without and with `-race`
   (`scripts/queue4.sh`): does running several packages at once recover
   the waiting time without more CPU? Stopped part-way; no number taken.
2. The dashboard tests (`bun run test`) and build, and `make lint`: none
   has a valid number. The dashboard build's one run spanned a 42 minute
   pause.
3. Again: `go vet` cold, the cold build at `GOMAXPROCS=8`, and
   `internal/scheduler` under `-race` a third time.
4. The dashboard end-to-end suite: not attempted (it needs Docker in the
   sandbox).
5. Peak memory of a session when several packages run at once: the
   session's `memory.peak` stood at 3.2 GB after the runs above, one
   package at a time.
6. How much CPU the agent programs use while they wait for the model.

## Not established

- Which setting gives sessions one CPU on the server this ran on.
- The host's size, how many sessions were awake, and its CPU pressure:
  not readable from a sandbox, and the server was not queried.
- What 2 or 4 vCPUs cost in memory, boot time and wake time (01 §6; 03).
- Whether Cloud Hypervisor keeps a changed vCPU count across a save and
  restore (03).
- Why this session's caches started empty.
- Everything listed as "not established" at the end of 03 and 04.

## Options to weigh in the plan, not yet weighed

From the brief: two vCPUs for every session; a launch option and a saved
default; a burst above a share with weights; heavy checks run elsewhere.
Found in the evidence and not in the brief: a ceiling on what a launch may
ask; weights per member, not per session; running several test packages
at once on the CPU a session has; an idle check that does not save a
waiting test run; showing a session that it was held back and why;
keeping Cloud Hypervisor's own threads out of the session's quota; build
caches that arrive warm. None is assessed yet.
