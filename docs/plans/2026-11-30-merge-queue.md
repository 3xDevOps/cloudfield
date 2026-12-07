# Merge queue: where the time goes and what to change

Measured 2026-11-30 from GitHub's records of 265 queue runs and 176 pull
requests, 2026-11-27T00:00Z to 2026-11-30T02:27Z. Evidence, scripts and a
source for every number: `research/2026-11-30-merge-queue/`. Each change
below names who makes it and where it stands: change 1 is under way,
changes 2 and 3 wait for the owner's decision and nothing is built for
them.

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
  in it 79% of the time. The wait grows with depth: 17 minutes with 2 or 3
  entries ahead, 108 with 8 or 9.
- 96 of 254 runs had a failed job (38%); GitHub records 20 of them as
  cancelled. About half failed on an intermittent test, a fifth on a change
  in the entry ahead (a signature one entry changed and the next used), the
  rest on the entry's own change or on infrastructure (one row per run in
  `evidence/failures-*.md`). 60 of the 204 runs that passed or failed on
  their own content failed only for intermittent or infrastructure causes.
- When the window closed, 26 of the 38 intermittent tests and steps were
  already fixed on main. Runs with a cause still open then: 16 of 204
  (0.078). That drop is the largest
  saving, and it has already been made.
- 40 of the 163 were queued more than once. In the whole window entries left
  the queue 48 times by hand (26 after a failed run), 12 times for a
  conflict and 5 times by the queue.
- The runners stop at about 20 jobs at once, across all workflows: jobs ran
  at exactly 20 for 43% of the window and a job was waiting 78% of the
  time. One queue run starts 19 jobs. The merge queue uses 61% of all job
  minutes, pull request CI 26%.

Since the change only 5 pull requests were queued and merged, in a quiet 4.3
hours: median 26 minutes, worst 52. That is too few to rank on.

## The three changes

The savings below are from one model (`evidence/same-baseline.md`): the
window's real arrivals and run lengths replayed under today's rule, with the
failure rate still open on main when the window closed (0.078). Its baseline is a median 134
minutes from queued to merged, p90 562. Under the old rule the same model
reproduces the real window to within 10% when replayed with the real
failures. Each saving is minutes per merged
pull request, median and mean; the three are about equal, so the order is by
cost. They overlap and do not add.

1. **Finish the intermittent failures. Median 1, mean 23.** Most pull
   requests gain nothing; the ones behind a failure gain hours. Under
   today's rule every failed run removes its entry and rebuilds the ones
   behind it: about 249 queue minutes per failure across the queue. When
   the window closed 12 intermittent tests or steps and 4 infrastructure
   causes were not fixed (`evidence/intermittent-tests.md`). Cost: a small pull request each, no
   risk, no money; the Windows-only tests need a Windows machine to
   reproduce.
   **Status: under way.** Fixed on 2026-11-30, each at its root with a
   forced reproduction. From the window's list: #1355 (`internal/syncd`
   rename on Windows), #1358 (`internal/coordtransport` cancel on
   Windows), #1357 (the phone tab bar sent a tap to the wrong tab while
   loading: a fault in the product, which `dialog-anchor.mobile.spec.ts`
   had caught) and #1362 (the fixture's apt security source). That leaves
   9 of the 38 tests and steps and 3 infrastructure causes: "Still open
   from change 1" and "Left alone" below. Seen in pull request runs, not
   in the queue's records here: #1350 (`internal/slack` reconnect, run
   46290664273) and #1365 (`internal/harness`, "Text file busy", run
   46366479275). Seen in the queue after the window (the failure rate
   below): #1364 and #1366, and by other sessions #1367 and #1372.
2. **Take the two integration jobs and dashboard-e2e out of the queue run,
   once the ready run gates queueing. Median 14, mean 17** (median 16, mean
   26 counting the 7 of the 16 open failures that lie in those jobs). A
   passing run drops from 31.2 to 22.5 minutes (22.8 to 16.6 on the latest
   runs) and uses 84 fewer of its 185 job-minutes, which under the 20-job
   limit is capacity for every other run. Cost: three failures the queue
   caught only in these jobs (#1288, #1307, #1289) would rest on the ready
   run of #1342, which today is not required, does not run again after a
   push, and overlaps the queue because pull requests are queued 0.4
   minutes after ready. So two parts: a workflow pull request (the queue
   run skips the jobs; the ready run repeats on a push to a ready pull
   request) and a ruleset change that requires it, which is the repository
   owner's. Without the second part, do not do the first. The no-risk
   part, both integration jobs 5 minutes shorter, saves a median 5, mean 8;
   past 5 minutes another job ends the run.
   **Status: waiting for the owner's decision.** Nothing is built. Since
   #1348 and #1349 the queue run has four integration jobs and three
   end-to-end shards and is shorter (next section), so the saving has to be
   measured again before this is built.
3. **Raise the 20-job limit, then build 3 entries at once. Median 15, mean
   21**, if a third run gets runners; 26% more runner minutes and 1.6 times
   the discarded runs. If the pool stays what two runs use, 3 at once is
   slower in the model (median -11); with a quarter more it gains a median
   5. Where today's pool sits between those is not established: waits for a
   runner are 22% of a passing run. The limit is the account's plan, so
   money and the repository owner's decision; which plan sets it is not
   established from the data. The queue setting is the owner's too, after
   the limit moves.
   **Status: waiting for the owner's decision.** Nothing is built or
   changed.

## After #1348 and #1349: three more jobs a run

Both merged at 04:13Z and 04:16Z on 2026-11-30: the two integration jobs
became four and the dashboard end-to-end shards three, so two queue runs
now want 44 or more jobs against the limit of about 20. The 31 queue runs
that finished after them, 04:16Z to 09:55Z (`evidence/after-22-jobs.md`):

| passing runs | run length, median (p90) | longest wait for a runner in a run, median (p90, max) | job-minutes a run |
| --- | --- | --- | --- |
| 14 before, after #1339 | 22.8 (32.6) | 4.4 (11.6, 15.4) | 162 |
| 17 since | 19.1 (30.0) | 0.1 (0.2, 5.4) | 183 |

The run is about 4 minutes shorter (the VM tests end the longest ones, at
about 30 minutes) and costs 21 more job-minutes. The limit did not bite:
no job waited more than 5.4 minutes. That says little about change 3,
because these hours were quiet: at most two queue runs at a time and few
pull request runs. A busy day is still unmeasured: what the extra jobs do
when the pool is at its ceiling is not established, and the same table over
such a day would show it.

## The failure rate since the window, to 09:55Z on 2026-11-30

40 queue runs finished after the window closed
(`evidence/since-window.md`): 26 passed, 7 failed, 7 were cancelled. Of the
35 that passed or failed on their own content, 8 did not pass on a test
their entry did not touch (0.23), against the 0.078 this page plans with:
6 failed runs, 1 cancelled after a job failed, and 1 that lost its entry
when an end-to-end shard ran out its 40 minutes on a slow runner. (A ninth
failed `lint` in the run of #1367 itself and is not counted.) All 8 were in the 31 runs to
08:21Z; the 9 runs since had none, after the fixes below merged.

Two of the five tests were added after the window closed (#1299, #1310),
and they account for 5 of the 8. Each new intermittent
test undoes part of change 1, so the rate to plan with is whatever the
newest tests make it, not 0.078: change 1 is a standing cost, not a list
that ends.

| test | failed in | status |
| --- | --- | --- |
| `TestIntegrationClaudeQueuedMessage` (added by #1299) | 3 runs: 46360352793, 46371683888, 46377927624 | fixed, #1367 |
| `TestAFullDiskRecoversWithNobodyActing` (added by #1310) | 2: 46353341024, 46365824179 | fixed, #1364 |
| `web/src/routes/run/subsessions-notice.test.tsx` | 1: 46361701475 | fixed, #1366 |
| `TestTheGuardDoesNotWaitForASpareWithNoVMYet` | 1: 46377927624 | fixed, #1372 |
| `TestShellLinkLaunchesNativeConsumer` (Windows) | 1: 46369264905 | open: the launch ran out its 30 seconds; where is not established |
| `suite / dashboard-e2e (3/3)` at its 40 minute limit, tests passing at a third of their usual pace | 1: 46375429310 | infrastructure; the same shard took 11 to 13 minutes in the runs beside it |

Nothing merged between 06:32Z and 07:59Z: four runs in a row failed, each
on one of these tests.

## Still open from change 1

Not started unless said, each seen in one or two queue runs; the reading
of those from the window is in `evidence/intermittent-tests.md`:

- The Windows install step "desktop did not render onboarding" (runs
  46023657853, 46035370190) and the update step "the renamed app is
  installed beside it" (46148055140).
- `TestEdgeSSHPrintsTheNoticeOnce` on Windows (46222126283).
- Five dashboard end-to-end specs, each seen once and since #1315 retried
  once in CI, which hides a failure without fixing it:
  `terminal-streaming.spec.ts:579` (45928558280),
  `watches-durability.spec.ts:132` (46051193542), `launch-defaults.spec.ts:40`
  (46163786859), `sleep.spec.ts:13` (46184101482) and
  `development-browser/browser.mobile.spec.ts:8` (46222967937).
- `TestShellLinkLaunchesNativeConsumer` on Windows, seen after the window
  (46369264905): its launch ran out the test's 30 seconds and the log
  cannot say where. #1384 makes the test report the timeout, each phase's
  time and whether its fixture ran, so the next failure can be traced.

## Left alone, by decision on 2026-11-30

Each was seen once and has no fix short of a retry, a workflow change or a
longer limit (`evidence/infrastructure-causes.md`):

- The pull of the standard image from `ghcr.io` timed out in
  `TestKVMStandardImageRunsDocker`: run 46131427063.
- electron-builder's download answered 500 in `aether gui build`: run
  46271965543.
- `oven-sh/setup-bun@v2` crashed on windows-arm64: run 46106535359.
- `internal/coordtransport`
  `TestCallRetriesSentRequestOnlyWhenRepeatable/inbox_read` ran out the
  product's own 3 second deadline on Windows: run 46177298594.

## Not worth it, or not to change

- More entries built at once before the runner limit moves: likely slower,
  see 3.
- A check for files shared with entries ahead: it would have flagged 4 of
  the 12 conflicts, at most 5 minutes per merged pull request.
- Keep "Only merge non-failing pull requests". At the open failure rate it
  costs a mean 18 minutes per pull request (median 1) and it is the only
  rule that keeps out a change that fails some of the time: four races in
  entries' own code reached the queue in this window.
- Keep `build-and-test`, `lint` and `suite / windows` in the queue run: they
  failed on an entry's own change in 9 runs and caught most of the breakage
  between entries.
- Keep the classifier that skips the VM tests and the step that cancels
  discarded runs.
