# PR #1436 (`mm-1a-store`, ad0be9854) on a one-machine test server

Server: a real Cloudfield server for session VMs on `<server>`, mock agents
only (HOWTO.md). Scripts: `/tmp/mm/verify/scripts/`. Full outputs: `raw/`.
Sessions: W `fake` Standard `ticks 5400` (working), S Enhanced `demo` (asleep
after the 5 min idle default), C1 and C2 closed, N a new launch per drive.

## 1. Baseline on main

The server was rebuilt at the branch's merge base with main, so the update
carries only this pull request.

```
$ sh scripts/baseline.sh /tmp/mm/verify/1436 b3207e1d2eb1a2dd6ee21eb0de3e71544e121aad
04:19:30 rebuilt and installed main at b3207e1d2eb1a2dd6ee21eb0de3e71544e121aad
04:19:33 launched W run-apx6mp6ntw agent=fake mode=standard task=ticks 5400
04:19:35 launched S run-pfsgd762s8 agent=claude mode=enhanced task=demo
04:19:43 closed C1: session run-qr1615e8p0 abandoned
04:19:49 closed C2: session run-2gz2r6cvdj abandoned
04:19:53 reopen C2 on main: session run-2gz2r6cvdj running
04:20:04 C2 matches [Closed]                       (closed again)
```

A launch, a sleep, a wake and a close on main (raw/out/main-drive/steps.log):

```
04:20:07 launched N run-1nfzs4a31n agent=claude mode=enhanced task=demo
04:25:44 N matches [(asleep)] after 330s
04:25:45 wake N: session run-1nfzs4a31n needs-attention
04:25:45 N after wake (0s): run-1nfzs4a31n Waiting ...; ssh: awake
04:25:46 N matches [Closed] ...
```

Three timed restarts on main (`systemctl restart` to the first answered
`cloudfield sessions`; to the journal line `scheduler: recovery: sessions done`):

```
main-restart-1 restart client_answers=0.21s recovery_done=0.14s recovery_took=25ms
main-restart-2 restart client_answers=0.19s recovery_done=0.14s recovery_took=31ms
main-restart-3 restart client_answers=0.19s recovery_done=0.13s recovery_took=27ms
```

State after the restarts (`cloudfield sessions`, first rows):

```
run-apx6mp6ntw  Working           fake    standard  ...  ticks 5400
run-pfsgd762s8  Waiting (asleep)  claude  enhanced  ...  demo
run-qr1615e8p0  Closed (asleep)   claude  enhanced  ...  demo
run-2gz2r6cvdj  Closed (asleep)   claude  enhanced  ...  demo
```

The database, read-only (`sqlite3 -readonly /var/lib/aether/aether.db`):

```
schema_version 125
pragma table_info(runs), last: 51|spare|INTEGER|1|0|0
CREATE VIEW visible_runs AS SELECT rowid, * FROM runs WHERE spare = 0
select count(*) from runs where machine <> '' or vm_generation <> 0
Error: in prepare, no such column: machine        (column absent on main)
```

`sudo cloudfield-server status`: `VMs 1 awake, ... 1 asleep on disk ...`
(raw/out/baseline/after-restarts/server-status.txt).

## 2. Update to the branch

```
$ sh scripts/update-to-branch.sh mm-1a-store /tmp/mm/verify/1436
04:27:02 branch mm-1a-store at ad0be985438257bdcfcf1ad2f9ed56c4907309bb; main build was b3207e1d2...
 internal/domain/domain.go                |   5 ++
 internal/store/machine_migration_test.go | 126 +++++++
 internal/store/migrate.go                |   6 ++
 internal/store/runs.go                   |  10 +--
04:27:15 server stopped; database copied: -rw------- 1 root root 1753088 Dec  3 04:27 aether.db
04:27:15 client binary differs from main's; replaced
branch-first-start start client_answers=0.16s recovery_done=0.10s recovery_took=25ms
branch-restart-1 restart client_answers=0.18s recovery_done=0.13s recovery_took=25ms
branch-restart-2 restart client_answers=0.18s recovery_done=0.12s recovery_took=23ms
branch-restart-3 restart client_answers=0.16s recovery_done=0.12s recovery_took=23ms
```

The server prints no line for a migration; the database shows it ran once:

```
schema_version 126
$ sqlite3 -readonly aether.db "select version, count(*) from schema_migrations where version >= 124 group by version"
124|1
125|1
126|1
pragma table_info(runs): 52|machine|TEXT|1|''|0   53|vm_generation|INTEGER|1|0|0
pragma table_info(visible_runs): 53|machine|TEXT|0||0   54|vm_generation|INTEGER|0||0
select count(*) from runs where machine <> '' or vm_generation <> 0          -> 0
select count(*) from visible_runs where machine <> '' or vm_generation <> 0  -> 0
```

## 3. Sessions after the update, and a launch, sleep, wake and close

```
$ sh scripts/drive.sh /tmp/mm/verify/1436
04:29:05 W working: ... Working; ticks.log last line then [tick 554 ...] 5 s later [tick 559 ...]
04:29:05 S matches [(asleep)]: run-pfsgd762s8 Waiting (asleep)
04:29:06 wake S: session run-pfsgd762s8 needs-attention
04:29:06 S after wake: run-pfsgd762s8 Waiting ...; ssh: awake
04:29:06 C1 matches [Closed]: run-qr1615e8p0 Closed (asleep)
04:29:10 reopen C1: session run-qr1615e8p0 running
04:29:20 C1 after reopen: run-qr1615e8p0 Working       (then closed again)
04:29:24 launched N run-nyg2eeveyz agent=claude mode=enhanced task=demo
04:35:01 N matches [(asleep)] after 330s
04:35:02 wake N: session run-nyg2eeveyz needs-attention
04:35:02 N after wake (0s): run-nyg2eeveyz Waiting ...; ssh: awake
04:35:03 N matches [Closed]
```

W's terminal output went on across the update (`cloudfield logs`, last lines):

```
tick 557 1796272142.125078513
tick 558 1796272143.139318822
tick 559 1796272144.159347666
```

Second view, the database after the drive (all sessions on this server, generation 0):

```
W run-apx6mp6ntw|running||0
S run-pfsgd762s8|needs-attention||0
C1 run-qr1615e8p0|abandoned||0
C2 run-2gz2r6cvdj|abandoned||0
N run-nyg2eeveyz|abandoned||0
select count(*) from runs where machine <> '' or vm_generation <> 0 -> 0
```

`cloudfield-server status` reads as before; the one difference is the VM
count, `2 asleep on disk` against `1`: the server counts once a minute and
the count was taken while N was still asleep, a second before it closed.

Journal, WARN and ERROR lines with times, ids and durations normalised,
branch against main (`comm -13`): none new. The only warning on the branch
is the one main prints on this machine at every start and launch:

```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

## 5. Restore to main

```
$ sh scripts/restore-main.sh /tmp/mm/verify/1436
04:35:47 database copy and main binaries restored; source at b3207e1d2eb1a2dd6ee21eb0de3e71544e121aad
restore-start start client_answers=0.15s recovery_done=0.10s recovery_took=30ms
schema_version 125;  rows per version, last 3: 125|1 124|1 123|1
binaries: d6d44861... aether-server, cc66013f... aether (the main build's)
active
```

After the restore W still ticked (`tick 979`), the journal had only the
browser-image warning, and N, launched after the copy, is not in the restored
database. W and S were then closed on main so the next proof starts clean
(raw/after-restore-check.txt).
