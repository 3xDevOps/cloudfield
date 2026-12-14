# How much CPU a session gets: research

The plan this evidence supports is
[`engineering/plans/2026-11-29-session-cpu.md`](../../engineering/plans/2026-11-29-session-cpu.md).
The page for the owner is [`for-varsh.md`](for-varsh.md). Nothing here
changes product code.

Two sessions wrote this on 2026-11-29. The first collected the code
reading, the web sources and the first timings, and stopped when the
server ran short of memory. The second re-took the timings that had no
valid number, checked the first session's claims against `main` again,
collected the pull request and queue timings, wrote the plan and had it
reviewed three times.

## Files

| File | What it holds | How it was made |
| --- | --- | --- |
| `evidence/01-today.md` | How a session's vCPUs, quota, weight and memory are set, what admission and the guards assume, what a person sees. File and line at `d7dc9aad9` | Read of the repository |
| `evidence/02-ci-timings.md` | Step timings of 20 pull request runs and 20 merge queue runs on GitHub's runners | `gh` read-only API calls |
| `evidence/03-mechanisms.md` | cgroup v2 weight and quota, vCPU overcommit, steal, Cloud Hypervisor hotplug, each with the URL read | Web reading |
| `evidence/04-platforms.md` | How other platforms size CPU and what they report going wrong | Web reading through a fetch tool |
| `evidence/06-verification.md` | The claims of 03 and 04 that a plan would cite, checked again against the raw pages; three quotes corrected | `curl` of each page |
| `evidence/07-main-recheck.md` | Every claim of 01 that the plan uses, checked on `main` at `f03716870`; what changed since; memory in detail | `git show`, `git grep` |
| `evidence/08-queue-and-pr-timings.md` | 119 pull requests merged in 48 hours: time before ready, in the merge queue, queue failures, runner waits | `gh` read-only API calls |
| `evidence/09-reported-waits.md` | What 239 pull requests of five days and team notes say about local check times, skipped checks and timeouts | `gh` read-only, team memory search |
| `evidence/10-mechanisms-digest.md` | 03, 04 and 06 condensed, with the corrections applied | Reading of those files |
| `measurements/summary.md` | One line per measurement taken in a session sandbox | `scripts/summary.py` |
| `measurements/validity.md` | Which measurements the VM ran through without a pause | `scripts/validity.py` |
| `measurements/windows.md` | Per measurement: when it started, the lowest free memory the sampler saw, and seconds the VM did not run | `scripts/windows.py` |
| `measurements/spins.md` | The one-thread spins: how much of the vCPU the host gave before each measurement | `scripts/spins.py` |
| `measurements/packages.txt` | Go test time per package, per run | `scripts/packages.py` |
| `measurements/failures.md` | The tests that failed in each Go test run, compared by name | `scripts/failures.py` |
| `measurements/session-sampler.csv` | The second session's sandbox sampled every 10 s | `scripts/sampler.py` |
| `measurements/raw/` | The summary and the two-second samples of each measurement. The commands' output is not committed | `scripts/measure.py` |
| `reviews/` | The three adversarial reviews of the plan's first draft | Two Opus sub-agents and an `omp` sub-session |
| `scripts/` | The measurement scripts and the queues that ran them (`queue1` to `queue4` the first session, `queue5` and `queue6` the second) | |

There is no `05`.

## How the measurements were taken

- One session sandbox with one vCPU and 8 GiB, on the shared server while
  other sessions worked. One measurement at a time.
- `scripts/measure.py <label> <dir> -- <command>` records wall time on a
  monotonic clock, the command's CPU time, and the whole guest's
  `/proc/stat` and pressure deltas, with a sample every 2 s.
- In the second session a 20 s one-thread spin ran before each
  measurement (labels `pre-…`): its busy share says how much of the vCPU
  the host was giving at that moment.
- `scripts/validity.py` marks a measurement invalid when the wall time is
  more than 2% longer than what `/proc/stat` accounts for: the VM did not
  run for part of it.
- `scripts/sampler.py` ran for the whole second session; its
  `MemAvailable` column is where the memory figures come from.

## What the numbers cannot show

- **Nothing was measured at more than one CPU.** Parallelism was shown
  with `-p` and `GOMAXPROCS` on one CPU, which shows how much of the work
  waits, not how fast it computes on more cores. GitHub's runners are a
  second point on a different machine with a warm cache.
- **They are from one sandbox on a busy shared server.** Other sessions'
  load is in every wall time. The host could not be read: its size, how
  many sessions were awake and its pressure are not known.
- **Sub-agents worked in the same sandbox** while some measurements ran
  (reading files, calling GitHub). Their CPU is in the guest's busy time.
  `test-compile-norace-2` shared the CPU with two of them and also
  spanned a pause; it is invalid.
- **Pauses of the VM.** Five measurements span a time when the VM did not
  run (`measurements/validity.md`). They are not used.
- **Memory is the guest's free memory sampled every 10 s,** not what the
  host held for the VM, and not a true peak.
- **CPU time from `rusage` includes steal** on this guest; the plan uses
  the guest's busy time from `/proc/stat`.
- **The Go test runs did not pass.** The same nine tests failed in every
  run without the race detector (`measurements/failures.md`); why was not
  looked into.
- **Start times in `windows.md`** for runs before `measure.py` recorded
  them are the summary file's modification time minus the wall time, as
  read in the session that took them.

What is still not established is listed at the end of the plan.
