# #1541 on the test server: transcript

Branch `feat/host-vm` at 26f3b20b8, merged on the machine onto
`origin/main` 7da87341d (schema v128) as the scratch commit 3c79d0db6 (no
conflict). The server was already on main 7da87341d, rebuilt by the #1524
proof just before (`/tmp/mm/verify/1524b/`), with that proof's restored
database. One-machine test server for session VMs (`<server>`), mock
agents, 2026-12-03 13:50-14:06 UTC. Scripts in `scripts/` (`run-1541.sh`
is the order; `unit.sh`, `remote.sh`, `after-restore-check.sh` are the
#1524 proof's, copied). Full outputs in `raw/out/<step>/`.

## Step 1: baseline on main

```
$ sh scripts/run-1541.sh /tmp/mm/verify/1541 7da87341d...
main build: commit 7da87341d..., binaries saved to /var/lib/aether/verify/main-bin
launched W run-nwwaycysh3 fake standard "ticks 5400"; S run-73wrffk4hs claude enhanced
C1 run-hdrnn10ek9, C2 run-ydm6en5dt0 closed (abandoned); C2 reopened on main: Working; closed again
N run-5zyfg0xaf1: turn ended Waiting; (asleep) after 320s; wake: Waiting, ssh: awake; closed
main-restart-1 restart client_answers=0.33s recovery_done=0.21s recovery_took=39ms
main-restart-2 restart client_answers=0.28s recovery_done=0.14s recovery_took=24ms
main-restart-3 restart client_answers=0.30s recovery_done=0.16s recovery_took=36ms
W Working, S Waiting (asleep); schema 128
```

## Files and journal lines on main, for comparison

```
$ sh scripts/unit.sh /tmp/mm/verify/1541 newfiles main baseline
written since: 158 distinct paths (run ids folded); generations.json/journal files under the data directory: 0 [];
server journal lines naming hostvm or hostcall: 0
```

The search: `find /var/lib/aether /etc/aether -xdev \( -name generations.json
-o -name '.generations.*' -o -name '.journal-*' -o -iname '*journal*' \)`
outside `checkouts/` and `build/`; `journalctl -u aether-server | grep -i -E
'hostvm|hostcall'`.

## Step 2: update to the branch merged with main

```
$ sh scripts/unit.sh /tmp/mm/verify/1541 update feat/host-vm
branch feat/host-vm at 26f3b20b8... merged onto main 7da87341d...: 3c79d0db6... tree 25312194...
server stopped; database copied (/var/lib/aether/verify/db-main/)
client binary differs from main's; replaced
branch-first-start start client_answers=0.25s recovery_done=0.16s recovery_took=43ms
branch-restart-1 restart client_answers=0.30s recovery_done=0.16s recovery_took=22ms
branch-restart-2 restart client_answers=0.27s recovery_done=0.15s recovery_took=36ms
branch-restart-3 restart client_answers=0.29s recovery_done=0.18s recovery_took=32ms
```

No migration: `migration-lines.txt` (journal lines matching `migrat` since
the update) is empty; schema 128 before and after, one row per version;
`.schema runs` identical to the baseline's.

## Step 3: sessions as they were, new launch, sleep, wake, close

```
$ sh scripts/unit.sh /tmp/mm/verify/1541 drive branch-drive
W working: ticks.log [tick 526 ...] 5 s later [tick 531 ...]
wake S: needs-attention; S after wake: Waiting; ssh: awake
reopen C1: session run-hdrnn10ek9 running; after reopen: Working; closed again
launched N run-42bzkf2fas; turn ended: Waiting
N (asleep) after 340s; wake: Waiting; ssh: awake; closed
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(nothing)
```

## Step 4: nothing of the host VM service appears

```
$ sh scripts/unit.sh /tmp/mm/verify/1541 newfiles branch update
written since: 123 distinct paths (run ids folded); generations.json/journal files under the data directory: 0 [];
server journal lines naming hostvm or hostcall: 0
```

Paths written on the branch that main's run did not write
(`newfiles-*/written-since.txt`): the new session's git refs and objects,
evidence refs, a scheduler record, the database copy, and the new server
binary's own copies (`runtime/bin/aether-server-<hash>`,
`vm/images/helpers/<hash>/helper.raw`, `vm/run-<id>/helper.img`), which any
changed server binary writes. No `generations.json`, no journal file.

WARN and ERROR lines: main baseline to update 9, all `WARN vm runtime: build
the browser's disk image=aether/browser:test`; branch update to restore 6,
the same line.

## Step 5: restore

```
$ sh scripts/unit.sh /tmp/mm/verify/1541 restore
database copy and main binaries restored; source at 7da87341d...
restore-start start client_answers=0.23s recovery_done=0.16s recovery_took=49ms
active: active
$ sh h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 931 ...
N (run-42bzkf2fas) in restored database: 0; N leftovers: (none)
warnings since restore: the aether/browser:test WARN only
session run-nwwaycysh3 abandoned / session run-73wrffk4hs abandoned
active
```
