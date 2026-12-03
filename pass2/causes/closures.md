# Closure decisions for #1478 and #1455

Read on 2026-12-03 with gh (read only). Nothing was closed, commented on or changed.

## #1478 (windows-dashboard artifact download: "No artifacts found for ID")

Decision: close as a duplicate of #1490, which #1494 fixed.

Evidence:
- #1494 ("ci: download the Windows jobs' dashboard once more when the lookup fails", merged 2026-12-03T08:01:39Z) says `Fixes #1490`, not #1478. #1490 ("The dashboard-artifact action fails when GitHub cannot find by id an artifact it just listed") closed 2026-12-03T08:01:42Z.
- Same failure: #1494's body describes merge queue run 47034381726, job 144006896521, artifact ID 15685366821. #1478 cites that run, job and artifact id.
- Change covers it: in `.github/actions/dashboard-artifact/action.yml` the download step gets `id: download` and `continue-on-error: true`. If its outcome is `failure`, a warning is printed, the step sleeps 10 s, and the same `actions/download-artifact@v4` runs once more without `continue-on-error`. `test -s web/dist/index.html` still follows.
- Limit: #1494 says it is untested on a runner for the retry path, and that 10 s is not measured. It does not cover the other downloads (`windows-scan` in `ci-suite.yml`, `kvm.yml`, `release-build.yml`).
- Recurrence: 14 failed merge_group runs since 2026-12-03T05:40Z were read with `gh run view --log-failed` (13 of them after the merge at 08:01Z; ids 47158064381, 47150762782, 47131754304, 47128719571, 47119436357, 47106154561, 47096953579, 47095402781, 47090273808, 47084716434, 47081332304, 47079524996, 47069140475; plus 47050687900 at 06:31Z, before the merge). The `gh run list --limit 100` of failed merge_group runs covered 2026-11-27 to 2026-12-03T17:04Z. "No artifacts found" appears in none. The warning text "The first download of the windows-dashboard artifact failed" appears in none either, so the retry path is not seen firing in failed runs. Successful runs were not read, so whether it fired and saved a run is not known.
- Windows-install jobs in 47050687900 (pre-merge) and 47128719571 failed with `Process completed with exit code 1` after the download step had run, not with a download error. I did not trace those further; 47128719571's other failure is the edge test in #1587.

Recommended closing comment:
> This is the failure #1490 describes (same run 47034381726, job 144006896521, artifact 15685366821), and #1494 fixed it: the dashboard-artifact action now downloads once more after 10 s when the first download fails. None of the 13 failed merge_group runs since #1494 merged (to 2026-12-03T17:04Z) contains "No artifacts found". Closing as a duplicate of #1490; the other downloads (`windows-scan`, `kvm.yml`, `release-build.yml`) do not have the retry.

## #1455 (edge agent tests fail when synced state writes are slow)

Decision: keep open.

Evidence:
- #1475 (merged 2026-12-03T05:40:59Z) says `Refs #1455 (left open ...)`, not Fixes. Its body and the issue's last comment (05:19Z) both name the leftover: `TestRelayedConnectionsCloseWithoutCarried` failed 1 of 200 under a 200 ms fsync delay with `relayed_test.go:311: a connection no Carried kept: connection still open`; the grace's close came more than 5 s after the first drop; 180 further runs did not reproduce it; cause not known.
- #1587 is a different test and message: `TestCarriedEndsAGraceThatFired`, `relayed_test.go:293: the grace closed a connection the edge listed`, 3 of 200 on origin/main with no fsync delay, seen in merge_group run 47128719571 (build-and-test). Different test, line and symptom (a close that should not have happened, versus a close that came late or not at all). Whether they share a root cause is not known; I did not test that. They should stay separate until a cause is found for either.
- Recurrence of the leftover: in the 14 failed merge_group runs read (see above) the only internal/edge/agent failure is `TestCarriedEndsAGraceThatFired` in 47128719571 (`internal/edge/agent 27.436s`). `TestRelayedConnectionsCloseWithoutCarried`, `TestCarriedReconciles`, `TestDrainHintIsBounded` and `TestRunSurvivesEdgeOutage` appear in none. Other edge failures: `internal/edge/edgetest` in 47079524996 (`TestRegionalRelayThatRefusesConnections`, 117.9 s) and a build failure of edgetest in 47084716434; neither is the agent package.
- main branch: 59 runs since 05:40Z (all returned by `gh run list --branch main --limit 100`), all conclusion success.
- Absence of failures in CI does not show the leftover is gone: it needed a 200 ms fsync delay to appear once in 200 runs, and CI disks are not delayed that way. Proving it is gone is the 200-run job on a quiet machine, which I did not do.

Recommended: do not close. If the lead wants a comment:
> #1475 fixed the timing faults in four of the five tests; the one it left is `TestRelayedConnectionsCloseWithoutCarried` failing 1 of 200 runs with a 200 ms fsync delay, cause unknown. No failure of that test has appeared in the 14 failed merge_group runs or in the 59 main runs since #1475 merged, but CI does not slow fsync, so that does not show it gone. The intermittent `TestCarriedEndsAGraceThatFired` failure in #1587 is a different test and symptom and is tracked there. Keeping this open until the volume run on a quiet machine.
