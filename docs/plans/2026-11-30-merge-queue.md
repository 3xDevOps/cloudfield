# Merge queue: where the time goes and what to change

Measured 2026-11-30 from GitHub's records of 265 queue runs and 176 pull
requests, 2026-11-27T00:00Z to 2026-11-30T02:27Z. Evidence, scripts and a
source for every number: `research/2026-11-30-merge-queue/`. Nothing here is
built; each change below names who makes it.

## Where the time goes

A pull request is queued within a minute of being marked ready (median 0.4
minutes), so the time is all in the queue. Until 2026-11-29T22:09Z, when the
queue began to drop a failed entry alone, 163 pull requests merged:

| part, minutes | median | worst tenth (p90) |
| --- | --- | --- |
| first queued to merged | 122 | 521 |
| waiting for one of the 2 build slots before a first run | 57 | 211 |
| the passing run | 32 | 42 |
| in the queue in stints that ended in a removal | 0 | 207 |

- The queue was full: 2 runs in flight 81% of the time, more than 2 entries
  waiting 79% of the time. The wait grows with depth: 17 minutes with 2 or 3
  entries ahead, 108 with 8 or 9.
- 96 of 254 runs had a failed job (38%); GitHub records 20 of them as
  cancelled. By cause, of the 97 in the whole window: 51
  intermittent, 20 broken by the entry ahead, 12 the entry's own change, 8
  infrastructure, 6 mixed (one row per run in `evidence/failures-*.md`).
  26 of the 38 intermittent tests and steps are already fixed on main.
- 40 of the 163 were queued more than once: 48 removals by hand (26 after a
  failed run), 12 for a conflict, 5 by the queue.
- The runners stop at about 20 jobs at once, across all workflows: jobs ran
  at exactly 20 for 43% of the window and a job was waiting 78% of the
  time. One queue run starts 19 jobs. The merge queue uses 61% of all job
  minutes, pull request CI 26%.

Since the change only 5 pull requests were queued and merged, in a quiet 4.3
hours: median 26 minutes, worst 52. That is too few to rank on; the
recommendations rest on a replay of the whole window under today's rule
(`evidence/candidates.md`), which reproduces what happened to within 10%.

## The three changes, in order

1. **Take the two integration jobs and dashboard-e2e out of the queue run,
   once the ready run gates queueing.** Saves 8.6 minutes of every passing
   run (31.2 to 22.5; 22.8 to 16.6 on the latest runs) and frees 84 of the
   185 job-minutes a run uses, which under the 20-job limit is capacity for
   everything else. Replayed: a median 56 minutes per merged pull request,
   an upper figure because the window's failures are mostly fixed now.
   Costs: three failures the queue caught in these jobs (#1288, #1307,
   #1289) would be caught only by the ready run of #1342, which today is not
   required, does not run again after a push, and overlaps the queue because
   pull requests are queued 0.4 minutes after ready. So two parts: a
   workflow pull request (the queue run skips the jobs; the ready run
   repeats on a push to a ready pull request), and a ruleset change that
   requires it, which is Varsh's. Without the second part, do not do the
   first. A no-risk half is open to anyone: both integration jobs 5 minutes
   shorter saves a median 13 minutes per pull request; past 5 minutes
   another job ends the run.
2. **Raise the 20-job limit, then build 3 entries at once.** With runners
   for it, 3 at once saves a median 15 minutes per pull request at the
   failure rate expected from now on and 67 at the window's rate, for 31%
   more runner minutes and 2.6 times the discarded runs. With the limit as
   it is, the replay's lower bound loses a median 82 minutes: three runs
   want 57 jobs. The limit is money and the account's plan, both Varsh's;
   which plan sets it is not established from the data. The queue setting
   is his too, and only after the limit moves.
3. **Finish the intermittent failures.** Under today's rule every failed
   run removes its entry and rebuilds the ones behind it: about 249 queue
   minutes per failure across the queue. 12 intermittent tests or steps and
   4 infrastructure causes are not fixed on main
   (`evidence/intermittent-tests.md`); they failed 16 of 204 runs. Taking
   that to zero saves a mean 23 minutes per merged pull request. Each is a
   small pull request; the Windows-only tests need a Windows machine to
   reproduce.

## Not worth it, or not to change

- More entries built at once without more runners: slower, see 2.
- A check for files shared with entries ahead: it would have flagged 4 of
  the 12 conflicts, at most 5 minutes per merged pull request.
- Keep "Only merge non-failing pull requests". At the expected failure rate
  it costs a mean 18 minutes per pull request (median 1) and it is the only
  rule that keeps out a change that fails some of the time: four races in
  entries' own code reached the queue in this window.
- Keep `build-and-test`, `lint` and `suite / windows` in the queue run: they
  caught 10 of the entries' own failures and most of the breakage between
  entries (a signature changed by one entry, used by the next).
- Keep the classifier that skips the VM tests and the step that cancels
  discarded runs.
