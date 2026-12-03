# #1521 on the test server: transcript

Branch `feat/host-stage` at d112aa719 (`gh pr view 1521`: head
d112aa7196f2, draft, open), merged on the machine onto `origin/main`
61b8fc6c8 (schema v128) as the scratch commit 10693f5fc, tree 6152851d6, no
conflict (the same tree `git merge-tree origin/main origin/feat/host-stage`
gives in the sandbox). The diff against main is three new files under
`internal/hoststage/` (600 lines). One-machine test server for session VMs
(`<server>`), mock agents, 2026-12-03 14:09-14:27 UTC. Scripts in
`scripts/` (`run-1521.sh` is the order; `remote.sh`, `unit.sh`,
`after-restore-check.sh` are the #1541 proof's, with the changes listed in
`remote.sh`'s header). Full outputs in `raw/out/<step>/`.

`raw/runner.log` holds only the first lines: `unit.sh` rewrites every file
under `raw/` with `perl -pi` (new inode) while the runner still writes to
the old one. The per-step `steps.log` files carry the whole run.
`raw/cfverify-*.log` may end with lines from the #1541 run (systemd's
`file:` output does not truncate); the `steps.log` files do not.

## Step 1: main rebuilt, baseline

The server was on main 7da87341d; rebuilt at 61b8fc6c8 after copying the
database with the server stopped.

```
$ sh scripts/run-1521.sh /tmp/mm/verify/1521 61b8fc6c8e7d4483489af823189c9bb01dd59be0
schema before the main rebuild: 128
database copied before the main rebuild: aether.db aether.db-shm aether.db-wal  (/var/lib/aether/verify/db-pre-1521/)
rebuilt and installed main at 61b8fc6c8...; schema now 128
tree main-before: 2503 entries, 65 kinds after folding
launched W run-605nqbpfhr fake standard "ticks 5400"; S run-gf5zr14q7d claude enhanced
C1 run-s6ec5nbp38, C2 run-r8gvpqvwe4 closed (abandoned); C2 reopened on main: Working; closed again
N run-eat1262rjf: turn ended Waiting; (asleep) after 330s; wake: Waiting, ssh: awake; closed
main-restart-1 restart client_answers=0.29s recovery_done=0.28s recovery_took=87ms
main-restart-2 restart client_answers=0.29s recovery_done=0.18s recovery_took=37ms
main-restart-3 restart client_answers=0.31s recovery_done=0.16s recovery_took=27ms
W Working, S Waiting (asleep); schema 128
tree main-after: 2565 entries, 65 kinds after folding
```

The tree listing: `sudo find /var/lib/aether -xdev -mindepth 1 -maxdepth 2
-printf '%y %P\n'`, kept raw (`tree-*.raw.txt`) and with run ids and hex
strings of 12 or more characters folded (`tree-*.txt`).

## Step 2: update to the branch merged with main

```
$ sh scripts/unit.sh /tmp/mm/verify/1521 update feat/host-stage
branch feat/host-stage at d112aa719... merged onto main 61b8fc6c8...: 10693f5fc... tree 6152851d6...
tree branch-before: 2565 entries, 65 kinds after folding
server stopped; database copied (/var/lib/aether/verify/db-main/)
client binary differs from main's; replaced
branch-first-start start client_answers=0.24s recovery_done=0.14s recovery_took=36ms
branch-restart-1 restart client_answers=0.29s recovery_done=0.18s recovery_took=37ms
branch-restart-2 restart client_answers=0.30s recovery_done=0.22s recovery_took=48ms
branch-restart-3 restart client_answers=0.29s recovery_done=0.19s recovery_took=44ms
```

The client differs because Go stamps the commit into the binary (main's
`go version -m` shows `vcs.revision=61b8fc6c8...`; the branch build was
made at 10693f5fc).

No migration: `update/migration-lines.txt` (journal lines matching `migrat`
since the update) is empty; schema 128 before the update, after it and after
the drive, one row per version; `.schema runs` byte-identical before and
after (`cmp`).

## Step 3: sessions as they were, new launch, sleep, wake, close

```
$ sh scripts/unit.sh /tmp/mm/verify/1521 drive branch-drive
W working: ticks.log [tick 538 ...] 5 s later [tick 543 ...]
wake S: needs-attention; S after wake: Waiting; ssh: awake
reopen C1: session run-s6ec5nbp38 running; after reopen: Working; closed again
launched N run-m9gxvn9ksb; turn ended: Waiting
N (asleep) after 310s; wake: Waiting; ssh: awake; closed
tree branch-after: 2586 entries, 65 kinds after folding
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(nothing)
```

`cloudfield-server status` before the restarts on main against after the
branch drive differs only in free memory and disk and in the VM counts (S
was woken in the drive: 1 awake / 2 asleep on disk before, 2 / 1 after).

## Step 4: nothing of hoststage appears

```
$ diff raw/out/tree-main-before.txt raw/out/tree-main-after.txt
(nothing)
$ diff raw/out/tree-branch-before.txt raw/out/tree-branch-after.txt
(nothing)
$ diff raw/out/tree-main-after.txt raw/out/tree-branch-after.txt
(nothing)
$ sh scripts/unit.sh /tmp/mm/verify/1521 newfiles main baseline
written since: 146 distinct paths (run ids folded); server journal lines matching hoststage: 0
$ sh scripts/unit.sh /tmp/mm/verify/1521 newfiles branch update
written since: 128 distinct paths (run ids folded); server journal lines matching hoststage: 0
```

The journal search: `journalctl -u aether-server --since <step start> | grep
-i -E 'hoststage|host.?stage'`. Files written on the branch that main's run
did not write (`comm -13` of the two `written-since.txt` path lists): the
new session's git ref, objects and evidence refs, a scheduler record and a
terminal record, the database copy, and the new server binary's own copies
(`runtime/bin/aether-server-<hash>`, `vm/images/helpers/<hash>/helper.raw`).
Every one is of a kind main's run wrote too.

WARN and ERROR lines: main baseline to update 10, branch update to restore
6, all `WARN vm runtime: build the browser's disk image=aether/browser:test`.

## The package's own tests, as root, three times

`grep -rl '^//go:build' internal/hoststage` finds nothing, so there are no
tagged tests; only the plain run.

```
$ sh scripts/unit.sh /tmp/mm/verify/1521 hosttest
source at 10693f5fc...; build tags in internal/hoststage: (none)
go test -count=1 -race ./internal/hoststage/... run 1 as root exit=0 in 40.8s: 4 PASS, 0 FAIL, 0 SKIP, races 0; ok internal/hoststage 1.122s
go test -count=1 -race ./internal/hoststage/... run 2 as root exit=0 in 2.2s: 4 PASS, 0 FAIL, 0 SKIP, races 0; ok internal/hoststage 1.139s
go test -count=1 -race ./internal/hoststage/... run 3 as root exit=0 in 2.1s: 4 PASS, 0 FAIL, 0 SKIP, races 0; ok internal/hoststage 1.132s
```

Ran: TestTransfersAreKeptOnlyWhenTheirDigestMatches,
TestServeRefusesBadHeaders, TestStagerRefusesWhatItHasNoRoomFor,
TestRemoveLeftovers. Skipped: none. Run 1's time includes building the race
runtime.

## Step 5: restore

```
$ sh scripts/unit.sh /tmp/mm/verify/1521 restore
database copy and main binaries restored; source at 61b8fc6c8...
restore-start start client_answers=0.29s recovery_done=0.19s recovery_took=37ms
active: active
$ sh h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 956 ...
N (run-m9gxvn9ksb) in restored database: 0; N leftovers: (none)
warnings since restore: the aether/browser:test WARN only
session run-605nqbpfhr abandoned / session run-gf5zr14q7d abandoned
active
```

Installed `aether-server` and `aether` are `cmp`-equal to main's saved
binaries.
