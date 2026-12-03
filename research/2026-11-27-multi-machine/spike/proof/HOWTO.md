# Proof on the test server: one command per step

Read BRIEF.md first. Scripts in `scripts/` run from this sandbox; each copies
`scripts/remote.sh` to the test server (host2, through the spike's
`/tmp/mm/spike/out/a/scripts/h.sh`), runs one step there as `cf` in a
transient unit `cfverify-<step>`, waits, and fetches `~cf/verify/out` into
`<outdir>/raw/` with addresses and host names replaced by `<server>`.

Before step 1: the spike's PROGRESS.md "Running" section must show nothing
running on host2, and `h.sh 'systemctl list-units "a1*" "cfverify*"'` lists
nothing active.

```sh
s=/tmp/mm/verify/scripts; out=/tmp/mm/verify/<pr>
sh $s/baseline.sh $out <merge-base>     # step 1, ~10 min; <merge-base> = git merge-base origin/main origin/<branch>
sh $s/update-to-branch.sh <branch> $out   # step 2, ~5 min
sh $s/drive.sh $out                       # step 3, ~10 min
sh $s/restore-main.sh $out                # step 5, ~1 min
sh /tmp/mm/spike/out/a/scripts/h.sh -u $s/after-restore-check.sh <restore epoch>  # closes W and S
```

Where to look in `raw/out/` afterwards:

- `timings.txt`: every timed start and restart. `client_answers` is
  `systemctl restart|start` to the first `cloudfield sessions` that
  succeeds; `recovery_done` is to the journal line `scheduler: recovery:
  sessions done` (its `took=` is the server's own count).
- `<step>/steps.log`: what was done, in order, with session states.
- `<step>/<snapshot>/`: `server-status.txt`, `sessions.txt`,
  `session-details.txt`, `db.txt` (schema version, the run columns at the end
  of `runs` and `visible_runs`, the machine/vm_generation count), `binaries.txt`.
- `baseline/journal-main.warnings.norm` against
  `branch-drive/journal-branch.warnings.norm`: warning and error lines with
  times, run ids and durations normalised; `comm -13` gives the new ones.

Sessions: W `fake` Standard `ticks 5400` (working all along), S `claude`
(ACP mock) Enhanced `demo` (falls asleep after the 5 min idle default),
C1/C2 closed with `--outcome abandoned`, N the drive's new session. Ids in
`~cf/verify/ids/` on the machine.

State the steps keep on the machine: `/var/lib/aether/verify/main-bin/`
(main binaries), `main-commit`, `db-main/` (the database copy, taken with the
server stopped). Step 2 checks the branch out detached in
`/var/lib/aether/build/cloudfield`; step 5 checks main's commit out again.

Edit `remote.sh` for a pull request that needs a check the four steps do not
make (step 4 of the brief), and say so in the verdict. Write `transcript.md`
and `VERDICT.md` by hand from `raw/`.
