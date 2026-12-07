# Merge queue timings, 2026-11-27 to 2026-11-30

Where a finished pull request's time goes between "ready" and "merged". The
one-page result is `docs/plans/2026-11-30-merge-queue.md`.

Window: `merge_group` runs of `ci.yml` created from 2026-11-27T00:00Z to
2026-11-30T02:27Z (265 runs), the queue events of the 176 pull requests those
runs or a merge in the window name, and every Actions job of those days.
Collected with read-only `gh api` calls; nothing was re-run, cancelled or
commented. Pull requests are identified by number only.

## Files

- `data/`: `runs.csv`, `jobs.csv`, `events.csv`, `prs.csv` (`scripts/fetch.py`)
  and `alljobs.csv` (`scripts/fetch_all_jobs.py`). Raw JSON and job logs
  stayed outside the repository.
- `evidence/timings.md` (`scripts/analyze.py`): runs, run length and the job
  that ends it, runner waits, the parts of a merged pull request's time,
  removals, cancelled runs, queue depth.
- `evidence/capacity.md` (`scripts/capacity.py`): runs in flight, merges per
  batch, wait by queue depth.
- `evidence/failures-2026-11-27.md`, `-28.md`, `-29.md` (the last also holds
  2026-11-30) and `failures-cancelled-runs.md`: one row per queue run with a
  failed job: the step that exited, the test, the class.
- `evidence/intermittent-tests.md`: each intermittent test or step and
  whether main already fixes it.
- `evidence/same-baseline.md` (`scripts/same_baseline.py`): every candidate on
  one baseline; the page's savings come from here. `evidence/replay.md` is
  the full output of `scripts/replay.py`.
- `evidence/candidates.md`: each candidate change tested against the data,
  with the replay model, its assumptions and its limits.

## To reproduce

```sh
python3 scripts/fetch.py /tmp/mq-raw data
python3 scripts/fetch_all_jobs.py /tmp/mq-raw data 2026-11-27 2026-11-28 2026-11-29 2026-11-30
python3 scripts/analyze.py data > evidence/timings.md
python3 scripts/capacity.py data > evidence/capacity.md
```

The scripts named in `evidence/candidates.md` run the same way. A later fetch
returns later runs too; the numbers here are from the fetch of 2026-11-30
02:40Z.

## Limits

- 5 pull requests were queued and merged after the queue's rule changed at
  2026-11-29T22:09Z. No conclusion rests on them alone.
- A run's conclusion `cancelled` hides a failure when the queue discarded its
  group after a job failed: 21 runs. They are counted as failed here.
- Classes of failed runs were assigned by reading logs; 8 rows across the four files
  were checked against the logs by hand. Go jobs run without `-v`, so "the
  test passed elsewhere" means the job that runs it concluded success.
- The replay is a model: one entry per group, runner capacity either
  unlimited or fixed. Its totals at 2 entries built at once are accurate to
  about 1,000 minutes; medians are steadier.
