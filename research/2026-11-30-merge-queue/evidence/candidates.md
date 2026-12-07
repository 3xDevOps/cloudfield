# Where a change would cut the time from ready to merged

Window: merge-queue records 2026-11-27T00:00Z to 2026-11-30T02:27Z, 173 pull
requests merged (`timings.md`). Every number below comes from a script in
`scripts/`, run as
`python3 scripts/<name>.py data evidence` (plus `/workspace 0792e5327` for
`removals.py`, and only `data` for `runners.py`). Minutes throughout; p90 is
nearest rank. ALLGREEN has been the rule since 2026-11-29T22:09Z; only 5 pull
requests were queued and merged after that, so every "after" figure rests on 5
pull requests and decides nothing alone. Failure classes come from
`failures-2026-11-27.md`, `-28.md`, `-29.md` and `failures-cancelled-runs.md`
(139 failed jobs in 97 runs, every failed job of the window classified;
checked by `scripts/check_failures.py`). Whether a source is fixed on main
comes from `intermittent-tests.md`.

`data/alljobs.csv` was used after its fetch finished: 13,055 started jobs,
created 11-27 (4,281), 11-28 (3,641), 11-29 (4,670) and 11-30 (463), last job
end 11-30 03:16. It covers all four days.

## The replay model (`scripts/replay.py`)

Used by candidates 1, 3, 5 and 6. Assumptions, all stated in the script:

- Entries are the real queue stints at their real queueing times, in arrival
  order, one entry per group (as in `runs.csv`).
- Trace mode: an entry's builds take, in order, the real outcomes of its own
  runs in that stint (pass, own-change failure, intermittent failure) with
  their real lengths (run `created_at` to last job end). Cancelled runs and
  failures caused only by an entry ahead are dropped; the replay makes its
  own. When outcomes run out, a build passes at the entry's last passing
  length, else the window median (31.8).
- Rate mode: own-change failures stay; every other build, rebuilds included,
  fails with probability f. 50 to 100 seeds, mean over seeds.
- ALLGREEN: a failed build removes its entry and every entry behind is
  rebuilt; an entry merges when it and every entry ahead passed. An entry
  that merged in reality comes back R minutes after such a removal, at the
  back. Real requeue after a manual removal following an intermittent
  failure: median 0.1 min, p90 11 (n=14, `intermittent.py`); after
  `failed_checks`: median 25.8 (n=5). R = 0 and 26 are both run.
- Manual and failed_checks stints leave at their real removal time and never
  merge. merge_conflict stints are left out (they never got a run).
- A discarded run stops at once (the reaper takes about a minute in reality).
- Runner capacity: either unlimited (run lengths fixed) or a fixed pool where
  k runs in flight each progress at min(1, 2/k) of real speed. These are the
  two bounds; the truth is between them and not established.

Validation against what happened (HEADGREEN was the rule for 95% of the
window): real 173 merged, median 122, p90 516, total 36,586; replay at build
2, HEADGREEN: 162 merged, median 134, p90 558, total 35,723. The replay is
within about 10% on median and total.

The trace replay at build 2 with ALLGREEN is near the queue's capacity, and
small changes move it a lot: moving every passing run by a random -0.5 to
+0.5 min changes the total saved by up to 921 min (sd 389; `shorter.py`).
Treat trace-mode totals at build 2 as accurate to about 1,000 minutes.

## Rates that decide most results

- Intermittent rate per run in the window (runs whose failed jobs are all
  intermittent, infrastructure or not established, of 204 runs that passed or
  failed for their own content): 60/204 = 0.294. By day: 11-27 0.33, 11-28
  0.38, 11-29 0.21, 11-30 0/4.
- Of those, runs with a source that `intermittent-tests.md` lists as not fixed
  on main: 16/204 = 0.078 (`intermittent.py`). This is the best available
  estimate of the rate from now on; it is an upper bound in one way (several
  of those runs also had a fixed source) and not established in another
  (dashboard e2e specs are retried once since #1315, which hides a one-off
  failure; new intermittent tests are not in the data).

## 1. More entries built at once (`max_entries_to_build` 3, 4, 5)

Script: `replay.py`. Saved = minutes per merged pull request against build 2
under the same assumptions.

Trace mode, R = 26, unlimited runners (upper bound):

| build | queued to merged median | p90 | saved median | saved p90 | total saved | wait for a first run median | runs discarded | runner-min | peak jobs |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 2 | 226 | 657 | 0 | 0 | 0 | 145 | 51 | 48,970 | 38 |
| 3 | 148 | 618 | 67 | 166 | 13,298 | 52 | 132 | 64,033 | 57 |
| 4 | 124 | 564 | 84 | 212 | 17,749 | 19 | 191 | 74,860 | 76 |
| 5 | 101 | 554 | 104 | 255 | 20,035 | 0 | 220 | 80,496 | 95 |

R = 0 gives the same picture (build 3 saves median 57, build 5 103).

Same trace, runner pool held at what two runs had (lower bound):

| build | queued to merged median | saved median | saved p90 | total saved | wait for a first run median |
| --- | --- | --- | --- | --- | --- |
| 3 | 359 | -82 | -20 | -21,333 | 223 |
| 4 | 513 | -247 | -45 | -44,032 | 314 |
| 5 | 711 | -436 | -85 | -73,393 | 425 |

Sensitivity to the failure rate (rate mode, unlimited runners, R = 26, 100
seeds):

| f | saved by build 3: median / p90 / total | build 4 | build 5 | runner-min at build 2 → 5 |
| --- | --- | --- | --- | --- |
| 0 | 9 / 40 / 2,801 | 21 / 55 / 3,778 | 21 / 60 / 4,197 | 44,446 → 69,330 |
| 0.078 (not fixed) | 15 / 77 / 3,725 | 23 / 88 / 4,863 | 25 / 95 / 5,299 | 46,326 → 75,262 |
| 0.147 (half the window) | 24 / 146 / 5,938 | 35 / 159 / 7,891 | 37 / 164 / 8,374 | 48,329 → 81,269 |
| 0.294 (window) | 201 / 721 / 42,359 | 244 / 762 / 49,807 | 256 / 775 / 51,488 | 57,903 → 100,425 |

At the window's rate, build 2 with ALLGREEN does not keep up (median 449 in
the rate replay); that row shows overload, not a credible forecast. More
entries built at once helps more the more runs fail, because each failure
then delays fewer entries.

Cost: runs discarded by rebuilds rise from 51 to 132 (build 3) and 220
(build 5) in the trace; runner-minutes +31% (build 3) to +64% (build 5); peak
jobs in flight from 38 to 57 to 95 (19 jobs a run). Risk of a broken main: no
change; every group is still tested before it merges.

What the data cannot tell: where between the two bounds the real queue would
land. Candidate 4 shows the account's runners stop at about 20 jobs at once,
so a third run's jobs wait unless that limit is raised. With today's limit
the data points toward the lower bound: build 3 or more is likely to make
things slower, not faster. Not established without a measured larger pool.

## 2. Conflicts and removals

Script: `removals.py`. Stints removed 11-27 or later.

| reason | removals | minutes in queue before removal | own runs | rebuilds caused | their runner-min | minutes out before queued again | added per merged PR in the window |
| --- | --- | --- | --- | --- | --- | --- | --- |
| merge_conflict | 12 | median 190, p90 281, total 2,104 | 0 | 4 | 532 | median 150, p90 468, total 2,347 | 25.7 |
| manual | 48 | median 117, p90 340, total 6,945 | 37 (6,220 runner-min) | 39 | 4,559 | median 3.4, p90 231, total 3,740 | 57.9 |
| failed_checks | 5 | median 68, p90 330, total 610 | 5 | 2 | 269 | median 26, p90 109, total 237 | 4.9 |

"Added per merged PR": minutes in the stints that ended in that removal plus
minutes out before the next queueing, summed over pull requests that later
merged, divided by the 173 merged. Every merge_conflict removal came back and
merged; 43 of 48 manual ones did.

Manual removals, by what preceded them: own last run failed and the entry was
queued again within 5 minutes, 20 (intermittent 11, entry ahead 5,
infrastructure 4) — a person or agent retrying after a failure under
HEADGREEN, which ALLGREEN now does by itself; own-change failure then draft,
5; no finished run, 14 with no other mark and 6 with a draft or a quick
requeue. Why the 14 left is not in the data.

Pull requests that left several times (full table in the script output):
#1132 four manual removals (own change, then intermittent, entry-ahead and
infrastructure failures, each requeued at once); #1155 manual then two
merge_conflict; #1174 three manual (two with no finished run); #1270 three
manual, closed; #1308 manual, merge_conflict, manual. The script's table gives
each removal with its minutes and context.

Could a conflict have been known before queueing? Every merge_conflict stint
had 0 runs and waited median 190 minutes before removal. For 9 of 12, a pull
request that merged during the wait shares a file with the conflicted one
(files from squash commits on main); the removal came 5 to 135 minutes after
that merge, so the queue noticed the conflict only when it tried to build
the entry, not when main changed. In 4 of 12 (#1148, #1155, #1149, #1338) the
sharing pull request was already in the queue when the conflicted one was
added: a file-overlap check against the entries ahead at queueing time would
have flagged those 4 (888 queue minutes, 5.1 per merged PR). Limits: a shared
file is not a proven textual conflict; the conflicted pull request's own
file list is from its final squash, after the conflict was resolved; push
times and GitHub's mergeable state at queueing are not in the data, so
whether any conflict already existed at queueing is not established.

## 3. Which jobs the queue run needs now that ci-ready runs at ready

Script: `jobs_needed.py`. All 263 queue runs; classes per failed job.

| job | failed | only failed job | own change | entry ahead | intermittent | infra | also runs before the queue |
| --- | --- | --- | --- | --- | --- | --- | --- |
| build-and-test | 37 | 19 | 5 | 8 | 23 | 1 | every PR push |
| lint | 17 | 5 | 4 | 13 | 0 | 0 | every PR push |
| dashboard | 3 | 1 | 0 | 0 | 3 | 0 | every PR push |
| audit, store-tests | 0 | 0 | 0 | 0 | 0 | 0 | every PR push |
| suite / integration (server-flows, ...) | 19 | 6 | 3 | 6 | 9 | 1 | at ready |
| suite / integration (server-rest, browser) | 1 | 1 | 1 | 0 | 0 | 0 | at ready |
| suite / dashboard-e2e (1/2) | 1 | 1 | 0 | 0 | 1 | 0 | at ready |
| suite / dashboard-e2e (2/2) | 12 | 7 | 2 | 2 | 8 | 0 | at ready |
| suite / kvm | 18 | 5 | 3 | 8 | 6 | 1 | queue only (ran in 126 of 259) |
| suite / windows | 14 | 12 | 1 | 4 | 9 | 0 | queue only |
| suite / windows-install update (amd64) | 11 | 8 | 0 | 0 | 7 | 4 | queue only |
| suite / windows-install install (powershell) | 2 | 0 | 0 | 0 | 2 | 0 | queue only |
| suite / windows-install update (arm64) | 1 | 0 | 0 | 0 | 0 | 1 | queue only |
| suite / release-build | 2 | 2 | 0 | 0 | 0 | 2 | queue only |
| suite / edge-image amd64 | 1 | 1 | 0 | 0 | 1 | 0 | queue only |
| suite / arm64, edge-image arm64, windows-install install (pwsh) | 0 | 0 | 0 | 0 | 0 | 0 | queue only |

As the only failed job of a run: build-and-test 19 (own 2, entry ahead 1,
intermittent or infra 16), suite / windows 12 (own 1, ahead 4, intermittent
7), windows-install update amd64 8 (all intermittent or infra: Defender and
`fake-release.exe`, fixed on main by #1293), dashboard-e2e 8 (own 1,
intermittent 7), integration 7 (own 2, ahead 1, intermittent 4), kvm 5 (all
intermittent, ColdMemory fixed by #1277).

Real catches in the jobs ci-ready now runs, and whether a ready-time run on
the pull request's own head would have seen them (events from `events.csv`,
merge times from `git log`):

- #1288, integration (server-flows), test the pull request added: ready
  07:56:14, queued 07:56:16. A ready run on its head would have run the
  failing test; whether it fails there every time is not established.
- #1307, dashboard-e2e, spec and UI the pull request changed: ready and
  queued at 10:22. Same as above.
- #1289, integration (server-rest), test and code the pull request changed:
  ready 19:10, queued 20:06. Same; no passing run of it exists in the data.
- #1225 (race in its new code), #1243 (compile error after #1245 removed
  `saveRun`), #1132 (race plus a dashboard-e2e strict-mode failure) failed
  integration or dashboard-e2e too, but each also failed build-and-test or
  lint, which still run on every push and in the queue.
- #1176 (lint, kvm): its test called `vmimage.Open` with the arity #1201
  changed. It was marked ready at 10:11, before #1201 merged at 11:08, and
  queued at 14:56: a ready-time run would not have seen it; only a run at
  queueing or later could.

Two facts limit what ci-ready can replace. It is not required, so its result
does not keep a pull request out of the queue; and pull requests are queued
a median 0.4 minutes after ready (`timings.md`), so its run overlaps the
queue wait instead of preceding it. It also runs once: a push after ready is
not tested by it.

Length of a passing run without a set of jobs (later jobs keep their real
start times, so runner waits that a smaller run would avoid stay in):

| dropped | all 132 passing runs: median / p90 | the 14 after #1339 (11-29 20:21): median / p90 |
| --- | --- | --- |
| nothing | 31.2 / 39.4 | 22.8 / 32.6 |
| ready jobs (2 integration + 2 dashboard-e2e) | 22.5 / 30.8 | 16.6 / 21.1 |
| both integration jobs | 25.4 / 35.0 | 19.1 / 26.3 |
| both dashboard-e2e shards | 30.7 / 39.4 | 22.8 / 32.6 |
| kvm | 31.2 / 39.4 | 22.8 / 32.6 |
| windows-install (4 jobs) | 31.2 / 39.4 | 22.8 / 32.6 |
| ready jobs + windows-install + kvm | 17.2 / 30.1 | 16.4 / 21.1 |
| every suite job | 15.3 / 29.5 | 13.5 / 18.1 |

Replayed (`shorter.py`, trace, ALLGREEN, R = 26): dropping the ready jobs
cuts a passing run by median 8.6, turns 12 intermittent failures into passes
and 3 own-change failures (#1288, #1307, #1289) into merges the queue no
longer catches. At build 2 it saves median 56, p90 143, total 12,566 per
merged PR; at build 3 median 15, total 4,601. Both rest on the trace, whose
intermittent failures are mostly fixed on main now; the build-2 total is
within the replay's noise band of about 1,000 only in its last digits. It
also frees about 84 job-minutes of the 185 a passing run uses (the four jobs'
median run times, `timings.md`), which matters under the 20-job limit.

## 4. Runner capacity

Script: `runners.py`, `alljobs.csv`, all four days.

- Who uses the runners: merge queue 61% of 76,531 job-minutes, pull requests
  26%, `kvm.yml` dispatches 7%, pushes to main 4%. All jobs together equal 85%
  of 20 runners busy over the whole span.
- Jobs running at once, all labels: median 20, p90 21; exactly 20 for 42.9%
  of the time and 19 for 8.0%; a job was waiting 78% of the time.
- When a job that waited 2 minutes or more got its runner, the jobs running
  just before it started numbered 20 in 3,138 of 4,714 cases and 19 to 21 in
  3,908. Waits begin at a constant count: this is a concurrency limit of
  about 20 jobs, shared by all labels (linux x64 alone was at a median 15
  when its waits began, so the limit is not per label). Counts above 20 (peak
  54; above 25 about 2% of the time) are not explained by the data.
- Inside a passing queue run, runner waits are median 4.7 min, p90 16.8,
  22% of the runs' summed length; that is 948 minutes, 2.6% of the summed
  queued-to-merged time of the 173 merged pull requests. The rest of the
  queue time is waiting for a build slot (the queue's own limit of 2) and
  the failures and removals above. Runner waits in failed and discarded
  runs, and their knock-on effect on entries behind, are not in that share.

## 5. The longest job

Script: `jobs_needed.py`. In the 132 passing runs, the last job to end was
integration (server-rest, browser) 77 times (gap to the next job median 3.5,
p90 7.4), integration (server-flows, ...) 38 (gap 2.6), kvm 9, dashboard-e2e
8. After #1339 evened the two integration jobs (14 runs) each ended 7 runs,
gaps median 1.8 and 2.8. Because the two integration jobs end within a few
minutes of each other, shortening one alone cuts little: shortening the last
job by 5 min would have cut the 132 runs by 252 + 99 + 14 + 25 = 390 minutes
in total (about 3 per run).

Shortening both integration jobs together, replayed (`shorter.py`, trace,
R = 26):

| both integration jobs | median cut of a passing run | build 2: saved median / p90 / total | build 3 |
| --- | --- | --- | --- |
| 2 min shorter | 2.0 | 6 / 25 / 1,731 | 2 / 6 / 560 |
| 5 min shorter | 4.7 | 13 / 65 / 4,087 | 5 / 13 / 1,025 |
| 10 min shorter | 4.7 | 17 / 87 / 5,451 | 7 / 19 / 1,468 |

Past about 5 minutes the next job (dashboard-e2e, windows-install update)
ends the run. At build 2 each minute off a run saves more than a minute per
merged pull request because entries behind wait less; the build-2 totals sit
inside the replay's noise band (about 1,000), so only the medians are
reliable. Cost: engineering only; no change to what the queue tests.

## 6. Intermittent failures under ALLGREEN

Scripts: `intermittent.py`, `allgreen_cost.py`, `replay.py`.

- Before 22:09Z on 11-29, 35 of 163 merged stints merged after a failed run
  of their own with no later passing run of their own (intermittent 28,
  infrastructure 5, entry ahead 2, own change 0). None was an own-change
  failure: under HEADGREEN an entry behind contains the entry ahead, so a
  deterministic failure cannot pass behind it. Under ALLGREEN each of those
  35 would have left the queue.
- Cost of ALLGREEN against HEADGREEN at build 2 (rate replay, 50 seeds, mean
  minutes per merged pull request; total in brackets): f = 0.078, 18 (3,062);
  f = 0.147, 47 to 52 (8,000 to 8,800); f = 0.294, 349 to 392 (overload). In
  the trace replay (real outcomes, window rate) ALLGREEN adds 81 per merged
  pull request (median 46, total 13,151).
- Cost of one intermittent failure now (rate replay, build 2, total minutes
  added over all entries divided by failures): 249 at f = 0.078, 318 at
  f = 0.147. For the entry itself: requeue (median 0.1 when a person or agent
  requeues at once, 25.8 after `failed_checks`), then a wait for a first run
  that grows with queue depth (`capacity.md`: median 17 at 2 to 3 entries
  ahead, 108 at 8 to 9), then a second run (median 31.8). Most of the 249 is
  the rebuilds and waits it causes for the entries behind it.
- The sample after the switch: 5 pull requests, no intermittent failure seen.
- Sources, by runs (`intermittent.py`; status from `intermittent-tests.md`):
  Defender on `fake-release.exe` in windows-install update, 9 runs (fixed,
  #1293); `TestKVMColdMemoryReturnsToTheHost` 5 (fixed, #1277);
  `TestSignInAddsTheLoginItSavedAndTouchesNoOtherLogin` 4 (fixed, #1237);
  `terminal-tools.spec.ts:14` 3 (fixed, #1295); apt mirrors 3 (two fixed by
  #1273, the apt step inside `TestDockerSystemdTmpfilesLeavesTheSharedHome`
  not); about 30 more sources with one or two runs each. The 16 runs with a
  not-fixed source are mostly single dashboard-e2e specs and Windows client
  tests, each seen once or twice.

## What should not be changed

- The VM classifier that skips `suite / kvm` for changes that cannot affect
  VMs: kvm ran in 126 of 259 runs; when it runs it is among the longest jobs
  (median 23.3) and failed 18 times, 8 of them entry ahead. Skipping it where
  it cannot catch anything costs nothing the data shows.
- build-and-test, lint and suite / windows: they caught 5, 4 and 1 own
  changes and most entry-ahead failures; lint and build-and-test also run on
  every push, so they cost the queue little extra beyond their run time.
- ALLGREEN, once the intermittent rate is low: at f = 0.078 it costs a mean
  18 minutes per merged pull request (median 1). It is the only rule that
  keeps an own change that fails some of the time (the races of #1181,
  #1132, #1225, #1289 in this window) out of main when a group behind
  happens to pass; whether that happened under HEADGREEN in this window is
  not established (all four were removed by hand).
- The reaper (`ci-reap-queue-runs.sh`): with a 20-job limit, a discarded
  run's jobs hold runners other runs wait for. Its effect is not measured
  here.

## Ranked: minutes saved per merged pull request

Build 2, ALLGREEN, forward intermittent rate where the model allows it.

1. Fix or quarantine the intermittent sources still open (rate 0.078 → 0):
   rate replay saves mean 23 per merged PR (total 4,062; median 134 → 113).
   The fixes already merged account for far more (window rate 0.294). Cost:
   engineering time; each remaining failure costs about 249 queue-minutes in
   total.
2. Drop the two integration jobs and dashboard-e2e from the queue run: run
   median 31.2 → 22.5 (16.6 on the latest runs); replay median 56 per PR at
   build 2 (inflated by now-fixed intermittent failures; the run cut alone is
   8.6). Frees about 84 of 185 job-minutes per run. Cost: 3 own-change
   failures in the window would have merged unless ci-ready caught them, and
   ci-ready is neither required nor rerun after a push.
3. Shorten both integration jobs by 5 min: median 13 per PR (p90 65, total
   inside the noise band); no gain past 5 min. Cost: engineering only.
4. Check queued entries for files shared with entries ahead: would have
   flagged 4 of 12 merge conflicts, at most 5.1 queue-minutes per PR (888
   total) plus their time out. Cost: a check that can also flag shared files
   that do not conflict.
5. `max_entries_to_build` 3: saves median 15 per PR at f = 0.078 with
   unlimited runners, and loses median 82 if the 20-job limit stays.
   Cost: +31% runner-minutes, 2.6x discarded runs. Only with a larger runner
   pool.
