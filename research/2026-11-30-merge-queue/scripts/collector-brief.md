# Brief for a failure collector (one UTC day of merge-queue runs)

Repository `3xDevOps/cloudfield`, checkout at `/workspace`. You classify every
failed merge-queue run created on one UTC day. Read-only: `gh api` GETs and
`gh pr view` only. Never re-run, cancel, comment, push, commit or edit anything
except your one output file. Do not build or run tests (one CPU, shared).

## Inputs (already fetched; do not refetch)

- `research/2026-11-30-merge-queue/data/runs.csv`: one row per `merge_group`
  run of `ci.yml`: `run_id,pr,base_sha,head_sha,created_at,updated_at,status,conclusion,run_attempt`.
  `pr` is the entry the run was built for; `base_sha` is what it was built on
  (main, or the merge-group commit of the entry ahead, which is another row's `head_sha`).
- `data/jobs.csv`: `run_id,job_id,name,conclusion,created_at,started_at,completed_at,runner_name,failed_step`.
  `failed_step` lists the steps GitHub recorded with conclusion `failure`. A
  step under `continue-on-error` is recorded as success, so this column is the
  step that exited the job. `CI gate` and `suite / ...` wrapper rows fail only
  because another job failed: report the underlying job.
- `data/events.csv`: `pr,at,event,reason` (ready, draft, added to and removed
  from the queue, merged, force-push).
- Raw jobs JSON with every step: `/tmp/mq-raw/jobs/<run_id>.json`.

## For each run of your day with `conclusion=failure`

1. Failed job(s) and the step that exited each (from `jobs.csv`; confirm in the log).
2. Download the failed job's log once:
   `gh api repos/3xDevOps/cloudfield/actions/jobs/<job_id>/logs > /tmp/mq-raw/logs/<job_id>.log`
   (create the directory; skip the download when the file exists). Logs are
   large: search them (`grep -n -E -- '--- FAIL|^FAIL|panic:|DATA RACE|##\[error\]|✘|Error:|timed out'`),
   never print a whole log. Find the text inside the exiting step, not the
   first error line of the job: advisory steps print errors without failing.
3. The failing test(s): Go `package TestName`, or the Playwright spec file and
   title, or the lint/vet/typecheck message, or the infrastructure error
   (runner lost, network, apt, docker pull, timeout of the whole job).
   One short verbatim error line (at most 160 characters).
4. Class, with the evidence that decides it:
   - `own change`: the failure is caused by this entry's diff. Evidence: the
     pull request touches the failing test or the code it exercises
     (`gh pr view <n> --json files -q '.files[].path'`), and/or the entry was
     then removed, pushed to (a later `HeadRefForcePushedEvent`, or a commit
     dated after the run: `gh api repos/3xDevOps/cloudfield/pulls/<n>/commits --paginate -q '.[].commit.committer.date'`)
     and only passed afterwards.
   - `entry ahead`: the run was built on top of another entry (its `base_sha`
     is another run's `head_sha`) and failed with the same test as that
     entry's own run, while this pull request does not touch it. Name the run
     id and pull request ahead.
   - `intermittent`: the same test passed on the same or neighbouring content.
     Evidence, strongest first: a later queue run of the same pull request
     passed with no push in between (give that run id); the same test failed
     in runs of unrelated pull requests that do not touch it (give run ids);
     the pull request cannot affect the test (docs-only, another package).
   - `infrastructure`: not the code: runner, network, registry, apt, GitHub.
   - `not established`: the evidence does not decide. Use it instead of
     guessing; say what is missing. Never call a failure intermittent without
     one of the evidence items above.
5. To compare with other runs, use `grep` over the logs already in
   `/tmp/mq-raw/logs/` and the csv files. Another collector works on another
   day in parallel and writes to the same log directory; that is fine.

## Output

Write `research/2026-11-30-merge-queue/evidence/failures-<day>.md` (for example
`failures-2026-11-27.md`) and nothing else in the repository:

- A one-paragraph header: day, number of failed runs, counts per class.
- One table, one row per failed run, ordered by `created_at`:
  `| run id | PR | created (UTC) | failed job | exiting step | test or error | class | evidence |`
  Pull requests by number only; no people's names or logins anywhere.
- After the table, `## Tests seen failing more than once`: test, run ids.
- `## Not checked`: anything you could not fetch or decide, with the reason.

Every row must be traceable: the run id, the job, the step and the quoted line
come from the files and logs, never from memory. If a log cannot be fetched
(expired, 404), say so in the row. Your final message to the lead: the path of
your file, the counts per class, and the tests seen more than once (at most 15 lines).
