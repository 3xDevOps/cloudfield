# Brief for the analyst

Repository `3xDevOps/cloudfield`, checkout `/workspace`, one CPU: run one script
at a time, no builds, no tests. Read-only towards GitHub (`gh api` GETs only;
you should need none). Do not commit, push, comment or change any file outside
`research/2026-11-30-merge-queue/`. Scripts go in `scripts/` (Python 3 standard
library, run as files, no heredocs); your findings go in
`evidence/candidates.md`. Never kill a process by name.

## What exists

- `data/runs.csv`, `jobs.csv`, `events.csv`, `prs.csv`: GitHub's records of the
  merge queue from 2026-11-27T00:00Z to 2026-11-30T02:27Z (see `scripts/fetch.py`
  for the columns and `scripts/collector-brief.md` for their meaning).
- `data/alljobs.csv`: every Actions job of the window, all workflows and
  events (`scripts/fetch_all_jobs.py`). It may still be growing when you start:
  check that its last rows reach 2026-11-30 before using it, and say which
  days it covered when you used it.
- `evidence/timings.md` (from `scripts/analyze.py`) and `evidence/capacity.md`
  (from `scripts/capacity.py`): the measured parts of a pull request's time
  from ready to merged.
- `evidence/failures-2026-11-27.md`, `-28.md`, `-29.md`,
  `failures-cancelled-runs.md` (may arrive while you work): one row per queue
  run with a failed job: exiting step, test, class.
- The queue's rule, read from the ruleset on 2026-11-30: `max_entries_to_build`
  2, `max_entries_to_merge` 5, `min_entries_to_merge` 1 with a 5 minute wait,
  `check_response_timeout_minutes` 90, squash, grouping `ALLGREEN` since
  2026-11-29T22:09Z (before: a failed entry stayed and could merge when a
  group behind it passed).
- Workflows: `.github/workflows/ci.yml` (queue run), `ci-suite.yml` (the
  `suite / ...` jobs), `ci-ready.yml` (#1342, merged 2026-11-30T02:27Z: runs the
  two integration jobs and dashboard-e2e once when a pull request is marked
  ready; not required). `scripts/ci-reap-queue-runs.sh` cancels the runs of
  discarded groups.

## The question

Where would a change cut the most time between "ready" and "merged"? Test each
candidate below against the data; do not assume any of them helps. For each:
what it would have saved in this window (minutes per merged pull request,
median and worst tenth, and total), what it costs (runner minutes, wasted
runs, risk of a broken main), and what the data cannot tell. Write "not
established" where the data does not decide; never fill a gap with a guess.
State every assumption of a model next to its result.

1. More entries built at once (`max_entries_to_build` 3, 4, 5). Replay the
   window: the real arrival times of entries, the real run lengths, and each
   entry's real outcome, under each setting, with the ALLGREEN rule (a failed
   entry leaves alone and the groups behind it are rebuilt). Report the wait
   for a first run, runs wasted by rebuilds, and the peak of jobs in flight
   (a queue run starts about 19 jobs). Say how sensitive the result is to the
   failure rate (the window's own rate, and half of it).
2. Conflicts and removals: what the 12 `merge_conflict` removals and the 48
   `manual` ones cost, how long entries stayed out, which pull requests left
   several times and why. What in the data shows whether a conflict could have
   been known before queueing.
3. Which jobs the queue run needs now that `ci-ready.yml` runs the integration
   jobs and dashboard-e2e at ready. For each `suite / ...` job and each plain
   job: how often it was the only failed job of a queue run, and, from the
   failure tables, how many of those failures were the entry's own change or
   an entry ahead (a real catch that a ready-time run on the pull request's
   own head might or might not have seen: say which) against intermittent or
   infrastructure. What the run would last without each candidate set of jobs.
4. Runner capacity: from `alljobs.csv`, jobs running at once over time (by
   runner label) and whether waits for a runner begin at a constant count
   (which would show a concurrency limit) or not. What share of queue time is
   waiting for runners.
5. The longest job: which job ends a passing run, by how much over the next
   one, and what shortening it by a given amount would cut.
6. Intermittent failures under ALLGREEN: before the change a failed run did
   not always cost the entry its place (count how many entries merged after a
   failed run with no later passing run of their own); now every failed run
   removes the entry. From the window's intermittent rate per run, what does
   one intermittent failure cost an entry now (requeue wait plus a second
   run), and which tests or steps caused the most of them.

Also say what should not be changed, where the data shows a rule earning its
keep.

## Output

`evidence/candidates.md`: one section per candidate with the numbers, the
script that produced each, and the limits. End with a ranked list of at most
five changes by minutes saved per merged pull request, each with its cost.
The sample after 2026-11-29T22:09Z is small (5 pull requests queued and
merged): say so wherever a number rests on it. Final message to the lead:
the ranked list with its numbers, at most 20 lines.
