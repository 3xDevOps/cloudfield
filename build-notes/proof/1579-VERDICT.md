PASS (a one-machine server on the branch behaves as on main; no migration; host_ops stays empty; nothing from hostcall or about pruning in the journal; nothing runs a prune; the package tests pass three times under -race)

## Build

- PR #1579 head: `origin/feat/host-caller` f03645cdaa8a (the head named in the brief; `gh pr view 1579` still showed it at the start, draft, open).
- Main: `origin/main` 893487673283 (#1548). The merge base was 09d28b534.
- On <primary>, the branch was merged with that main into the local branch `verify-1579`. The merge commit is 5d7782562ca4. The merge was clean and was never pushed.
- The diff against main is the PR's 7 files (raw/one/raw/out/update/diffstat.txt): internal/hostcall and internal/store/host_ops.go. No server, cmd or migration file is in it.
- Baseline: main 893487673 was rebuilt with `go build` (CGO_ENABLED=0), as in the #1583 proof.
  - The database was copied before main was installed: `/var/lib/aether/verify/db-1579-oldmain` (main a4cce67a3, schema 128, host_ops 0).
  - It was copied again after main's first start: `db-1579-main` (schema 128, host_ops 0, no sessions of this proof).
  - `db-main` is the copy the update step took with the proof's sessions open.
- Server sha256: main d75da9df..., branch 7105dbce.... The client also differs by checksum, so it was replaced as well. The PR touches no client code.

## Shown (one machine, main then branch, driven the same way)

- **Sessions on main.**
  - W (fake, `ticks 5400`) was Working.
  - S (Enhanced mock claude) was asleep.
  - C2 was closed, reopened (Working) and closed again.
  - N launched, ended its turn, slept after 335 s, woke in 0 s (ssh `awake`) and closed.
- **Sessions after the update to the branch.**
  - W was still Working: ticks.log went from tick 658 to 663 in 5 s.
  - S woke, and ssh answered `awake`.
  - C1 reopened as Working and was closed again.
  - The new N launched, ended its turn, slept after 340 s, woke in 0 s (ssh `awake`) and closed.
- **Status and session list.** `cloudfield-server status` has the same lines as on main once numbers are masked. The session-list header is the same.
- **Schema.** It was 128 before and after the update. The journal since the update has 0 `migrat` lines, so no migration ran.
- **`select count(*) from host_ops`.** The table was read read-only with sqlite3:
  - main: 0 before the baseline, 0 after the restarts, 0 after main's drive
  - branch: 0 before the update, 0 after it, 0 before the drive and 0 after it
  - 0 after the restore
  - `hosts` was 0 throughout.
- **Journal.**
  - `grep -i -E 'hostcall|prune|host_ops|host call'` over the whole aether-server journal since the baseline started matched 0 of 61 lines on main and 0 of 120 lines through the branch's drive.
  - Branch WARN/ERROR kinds: only the `browser's disk image` WARN, which main logs too.
  - Main had one more kind: the ERROR for C1's boot failure (see "Not shown").
- **Prune at start.** Nothing runs a prune at start, so the start does not even make the one cheap query.
  - In the code at f03645cda, the only call of `store.PruneHostOps` is in `(*hostcall.Caller).Prune` (internal/hostcall/caller.go:155-159), which is a daily ticker loop.
  - `git grep 'internal/hostcall"'` finds no importer of the hostcall package anywhere in the tree, and `NewCaller` has no caller.
  - In the branch's binary, `go tool nm` finds 0 `internal/hostcall` symbols. It does find the method `store.(*DB).PruneHostOps`, which the linker kept because `*DB` satisfies the store interface, but no code calls it.
  - With no host row, nothing about host calls runs.
- **Tests.** Each command ran three times on <primary>, at verify-1579, with `CGO_ENABLED=1`:
  - `go test -count=1 -race -v ./internal/hostcall/... -run .`
  - `go test -count=1 -race -v ./internal/store/ -run '^(TestHostOp|TestPruneHostOps)'`

  The brief's pattern `HostOps|Caller|Runner|Prune` would miss most of the branch's tests, so all of hostcall was run. In each run, hostcall had 21 PASS and 0 FAIL, including all 12 tests the branch adds: TestCallIsRecordedBeforeItLeaves, TestUnansweredCallGoesAgainWhole, TestResendAfterRestartAsksByID, TestAfterAnInterruptedCall, TestPruneOnAServerWithNoHost, TestReusedRequestKeepsEachCallApart, TestResendRefusedWhileOnItsWay, TestHostErrorTextIsCut, TestResendAfterTheAnswerKeepsNothing, TestCallOnAClosedLinkFails, TestEndCutsTheRunShort and TestRepeatOfAnUnseenCall. The store ran 3 tests (TestPruneHostOps, TestHostOpRecordAndAnswer, TestHostOpsMigrationFromV127), all PASS. The hostcall runs took 85.8 s, 51.9 s and 52.2 s, and the store runs 18.9 s, 14.8 s and 14.7 s. The 8 caller tests each take about 49 s.

## Restart timings (client answers / recovery done, from `systemctl restart`)

| Restart | main 893487673 | branch (5d7782562) |
| --- | --- | --- |
| first start | 0.15 s / not found | 0.19 s / 0.12 s |
| 1 | 0.22 s / 0.16 s | 0.22 s / 0.14 s |
| 2 | 0.27 s / 0.15 s | 0.22 s / 0.16 s |
| 3 | 0.22 s / 0.15 s | 0.20 s / 0.15 s |

The recovery itself (the `took=` value) was 28-35 ms on main and 24-31 ms on the branch.

## Not shown, and deviations

- **The new paths.** Nothing constructs a Caller, so the record-before-send, resend, prune and end-cut paths were not exercised on the server. Only their inertness was shown; the tests cover the paths themselves.
- **Main's first start.** It found no `recovery: sessions done` line, because there were no sessions to recover. The same was true for the restore start. Both #1583 starts were the same.
- **C1 on main.** The baseline's C1 failed to boot on main with `mount home 0 at /root: interrupted system call`: the known EINTR flake noted in HOWTO-2. After main's three restarts, `replace-c1.sh` launched a replacement C1 (run-p6awtm7v34) on main and closed it. So main's restarts ran with W, S and C2 present but not C1. The failed run stays `Failed` in main's database.
- **The raw logs.** The `cfverify-*.log` files in raw/ carry leftover lines from older proofs after this run's `*-DONE` line, because systemd's `StandardOutput=file:` does not truncate. Read each one up to its DONE line, or use `out/*/steps.log`.

## Restore

- Server stopped, `db-1579-main` put back (schema 128, hosts 0, host_ops 0), and main 893487673's binaries reinstalled (server d75da9df...).
- Source detached at 893487673. The local branch `verify-1579` was kept and never pushed.
- Server active; client answered in 0.17 s. The only WARN is the `browser's disk image` line.
- No cloud-hypervisor process was left, spike-proxy and spike-serve stayed active, and linkmon and port 22 were not touched.
