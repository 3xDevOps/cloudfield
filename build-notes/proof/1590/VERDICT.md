PASS (a one-machine server on the #1590 build behaves as on main; no migration; no new file under the data directory; no journal line from hostvm; the hostvm tests pass three times under -race)

## Build

- PR #1590 head: `origin/feat/host-admit` ca5c9fe2a636 (the head named in the brief).
- Main: `origin/main` 27ccd4be6012 (#1585). P was on main 893487673 before.
- Merged on <primary> into the local branch `verify-1590`: merge commit 5fe16467eb66, clean, never pushed. The diff against main is the PR's 4 files, all in internal/hostvm (raw/one/raw/out/update-verify-1590/diffstat.txt).
- Baseline: main 27ccd4be6 rebuilt with `go build` (CGO_ENABLED=0) as in #1579 and #1583. Database copied before (`/var/lib/aether/verify/db-1590-oldmain`, main 893487673, schema 128) and after main's first start (`db-1590-main`, schema 128, hosts 0, host_ops 0).
- Server sha256: main 8092b3a2..., branch 6ce7b714.... The client differs by checksum and was replaced; the PR touches no client code.

## Shown (BRIEF.md steps 1-5, main then branch, driven the same way)

- **Main.** W (fake, `ticks 14400`) Working; S (Enhanced mock claude) asleep; C1 and C2 closed, C2 reopened (Working) and closed; N launched, ended its turn, slept after 325 s, woke in 0 s (ssh `awake`), closed.
- **After the update to the branch.** W still Working (ticks.log tick 558 to 563 in 5 s); S woke, ssh `awake`; C1 reopened as Working and closed; a new N launched, ended its turn, slept after 315 s, woke in 0 s (ssh `awake`), closed.
- **No migration.** Schema 128 before and after; 0 `migrat` lines in the journal since the update.
- **No new file under the data directory.** `find /var/lib/aether` (build, verify, spike* left out) for anything newer than the update named `*host*`, `*admit*`, `*reserv*`, `*freeze*`, `*fence*`: none. The normalised path list before the update and after the branch's drive differs only by N's session branch refs and one git object in the workspace repository (raw/datadir-diff.txt); main's own drive added the same kind of entries.
- **No journal line from hostvm.** `grep -c -i -E 'hostvm|hostfreeze|admit|reservation|freeze|fence'` over the aether-server journal: 0 of 59 lines on main since the baseline, 0 of 59 lines on the branch since the update. `go tool nm` finds 0 `internal/hostvm` symbols in the branch's server binary (nothing imports the package's service).
- **Journal.** WARN/ERROR kinds on the branch: only the `browser's disk image` WARN, which main logs too.
- **Tests.** `go test -count=1 -race -v ./internal/hostvm/...` on <primary> at verify-1590, three times: exit 0 each, 20 PASS, 0 FAIL, 0 SKIP (17.5 s with the build, 3.8 s, 3.8 s). The 10 tests the branch adds or changes are among them (TestAdmitHoldsRoomUntilTheBootEnds, TestSpendTakesOnlyAFreshReservationOfItsOwnRun, TestReservationsNobodyFinishesExpire, TestACreateHoldsItsRoomForAsLongAsItRuns, TestReleaseGivesBackARunsUnspentRoomToo, TestAdmitMeasuresUnderItsLock, TestAdmitRefusesAMachineItCannotMeasureOrWithNoDisk, TestACreateWithoutAReservationIsRefused, TestACreateForASessionWithAVMKeepsItsRoom, TestTheServiceGivesRoomBackWhenAStartEnds).

## Restart timings (from `systemctl restart`: client answers / `recovery: sessions done`)

| Restart | main 27ccd4be6 | branch 5fe16467e |
| --- | --- | --- |
| first start | 0.15 s / not found (no session yet) | 0.18 s / 0.12 s |
| 1 | 0.23 s / 0.17 s | 0.19 s / 0.14 s |
| 2 | 0.20 s / 0.13 s | 0.25 s / 0.16 s |
| 3 | 0.20 s / 0.13 s | 0.20 s / 0.15 s |

Recovery itself (`took=`): main 46, 25, 25 ms; branch 25, 31, 36, 45 ms.

## Not shown

- **The new paths.** Nothing starts the host's VM service on this build (the PR says so; no hostvm symbol is linked into the server), so admit, spend, the holds and their expiry were not exercised on a machine. Only their inertness on a server was shown; the package tests cover the paths.
- **A host.** No host was joined in this part; the #1580 part joined one on a different build.

## Restore

P went on to the #1580 build (/tmp/mm/verify/1580) and was restored at its end: the proof's sessions closed, server stopped, `db-1590-main` put back (schema 128, all host tables 0), main 27ccd4be6 binaries reinstalled (server 8092b3a2...), source detached at 27ccd4be6, local branches verify-1590 and verify-1580 kept and never pushed; server active, client answers in 0.16 s, only WARN the `browser's disk image` line, 0 cloud-hypervisor processes, spike-proxy and spike-serve active.
