# Proof of #1459 on `<server>` (2026-12-03, 06:15-06:43 UTC)

All commands run from the lead's sandbox with the scripts in
`/tmp/mm/verify/1459/scripts/` (copies of `/tmp/mm/verify/scripts/`;
`remote.sh` extended with the steps `paths`, `active`, `inert`, `putback`,
`cleanup`, and `update` merges the branch onto the saved main commit). Full
outputs in `raw/`; each step's log is `raw/out/<step>/steps.log`.

## Lock and starting state

The lock was free; the server ran main b3207e1d2 at schema 125.

```
$ mkdir /tmp/mm/host2.lock   # owner written
$ h.sh 'systemctl is-active aether-server; sudo git -C /var/lib/aether/build/cloudfield rev-parse HEAD'
active
b3207e1d2eb1a2dd6ee21eb0de3e71544e121aad
$ sqlite3 -readonly aether.db 'select max(version) from schema_migrations'
125
```

## Step 1: baseline on origin/main b38b32453

Main has moved past the branch's merge base (3155192ae) by #1255, #1475,
#1489, so main was rebuilt from `origin/main` and the branch was merged onto
it for step 2 (installing the bare branch would have taken #1255 back out).

```
$ sh baseline.sh /tmp/mm/verify/1459 b38b324531580d2050fcda8147daf39beee6cf03
06:17:23 rebuilt and installed main at b38b324531580d2050fcda8147daf39beee6cf03
06:17:26 launched W run-p36h3ph3we agent=fake mode=standard task=ticks 5400
06:17:28 launched S run-fbfkncwpkv agent=claude mode=enhanced task=demo
06:17:37 closed C1: session run-3wczd473qh abandoned
06:17:43 closed C2: session run-x6ea15qyee abandoned
06:17:46 reopen C2 on main: session run-x6ea15qyee running
06:23:37 N matches [(asleep)] after 330s
06:23:39 N after wake (0s): Waiting ...; ssh: awake
06:23:41 S matches [(asleep)]: run-fbfkncwpkv Waiting (asleep)
main-restart-1 restart client_answers=0.27s recovery_done=0.18s recovery_took=38ms
main-restart-2 restart client_answers=0.20s recovery_done=0.13s recovery_took=34ms
main-restart-3 restart client_answers=0.21s recovery_done=0.14s recovery_took=33ms
06:24:42 W Working; S Waiting (asleep)
schema_version 126 (rows per version: 126|1 125|1 124|1)
```

## (a) on main: kill, parent ends its subsession, kept sandbox across a restart

```
$ sh unit.sh /tmp/mm/verify/1459 paths main-paths
06:25:18 machine set: 0
06:25:21 kill K: session run-a82p3czk63 running
06:25:36 K after kill: Closed; db: abandoned|killed
06:25:38 subsession options exit=0: {"ok":true,"result":{"allowed":true,...
06:25:39 subsession start --harness fake --mode standard exit=0: {"ok":true,"result":{"run_id":"run-chebhzm7s4","parent_run_id":"run-8rzw80mx5v",...,"state":"queued"
06:25:44 child before parent kill: Working; db: running|run-8rzw80mx5v|
06:25:44 kill P: session run-8rzw80mx5v running
06:25:49 child 5s after parent kill: Completed; db: completed|stopped by parent session run-8rzw80mx5v
06:25:57 R closed: db abandoned|closed; retained container
main-paths-restart restart client_answers=0.26s recovery_done=0.21s
06:26:17 R after restart: Closed (asleep); db abandoned|closed; retained container
06:26:20 reopen R: session run-2mkmf6jays running
06:26:36 R after reopen: Working; ssh: reopened
06:26:37 machine set: 0
```

The subsession was started from inside the parent's VM with
`cloudfield ssh <parent> '/usr/local/bin/aether-internal subsession start --harness fake --mode standard ...'`.

## (c) on main: the ended row C2 with machine='host-a'

```
$ sh unit.sh /tmp/mm/verify/1459 inert main-inert-ended C2
06:26:45 before stop: run-x6ea15qyee Closed (asleep)
06:26:45 state before: sidecar 1403acab57215489; checkout 618635ec0df4c0d9 files 3; vm active populated 1 frozen 0
06:26:45 set machine: run-x6ea15qyee|abandoned|host-a; machine set: 1
main-inert-ended-start start client_answers=0.26s recovery_done=0.11s recovery_took=32ms
06:27:46 state after: sidecar 1403acab57215489; checkout 618635ec0df4c0d9 files 3; vm active populated 1 frozen 0
06:27:46 row diff: only machine
06:27:46 listed: run-x6ea15qyee Closed (asleep)
$ sh unit.sh /tmp/mm/verify/1459 putback main-putback C2
06:28:03 machine put back for C2; machine set: 0
06:28:23 C2: Closed (asleep); db abandoned||closed; retained container
```

Main ignores `machine` and lists the row as before, `Closed (asleep)`. In
this case its recovery changed nothing visible: row, sidecar checksum,
checkout and VM were the same after the start.

## Step 2: update to the branch

```
$ sh update-to-branch.sh mm-1a-scheduler /tmp/mm/verify/1459
06:28:41 branch mm-1a-scheduler at 086d82893f89fdfa058174f601d85b9dbe145c05 merged onto main b38b32453...: c625426497c5 tree 75bd9a0a808c
diffstat main..built: 8 files in internal/scheduler, 373 insertions(+), 5 deletions(-)
06:28:49 server stopped; database copied: aether.db 2400256 bytes
06:28:49 client binary differs from main's; replaced
migration lines in the journal: none
branch-first-start start client_answers=0.18s recovery_done=0.12s recovery_took=36ms
branch-restart-1 restart client_answers=0.21s recovery_done=0.14s recovery_took=23ms
branch-restart-2 restart client_answers=0.22s recovery_done=0.15s recovery_took=39ms
branch-restart-3 restart client_answers=0.21s recovery_done=0.12s recovery_took=27ms
schema_version 126 (126|1 125|1 124|1); .schema runs identical to main's
```

## Step 3: drive on the branch

```
$ sh drive.sh /tmp/mm/verify/1459
06:30:29 W working; ticks.log [tick 760 ...] 5 s later [tick 766 ...]
06:30:32 S after wake: Waiting; ssh: awake
06:30:46 C1 after reopen: Working
06:36:32 N matches [(asleep)] after 335s
06:36:34 N after wake (0s): Waiting; ssh: awake
06:36:35 N Closed (asleep)
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(empty; both have one line: WARN vm runtime: build the browser's disk image=aether/browser:test ... No such image)
```

## (a) on the branch: same commands

```
$ sh unit.sh /tmp/mm/verify/1459 paths branch-paths
06:36:54 machine set: 0
06:37:12 K after kill: Closed; db: abandoned|killed
06:37:15 subsession start --harness fake --mode standard exit=0: {"ok":true,"result":{"run_id":"run-pffsajjp6f","parent_run_id":"run-5xz8810nqf",...
06:37:20 child before parent kill: Working; db: running|run-5xz8810nqf|
06:37:25 child 5s after parent kill: Completed; db: completed|stopped by parent session run-5xz8810nqf
06:37:33 R closed: db abandoned|closed; retained container
branch-paths-restart restart client_answers=0.26s recovery_done=0.22s recovery_took=41ms
06:37:53 R after restart: Closed (asleep); db abandoned|closed; retained container
06:38:12 R after reopen: Working; ssh: reopened
06:38:13 machine set: 0
```

## (c) on the branch: the ended row C2, then a working row A

```
$ sh branch-inert.sh /tmp/mm/verify/1459
06:38:24 before stop: run-x6ea15qyee Closed (asleep)
06:38:24 state before: sidecar 1403acab57215489; checkout 65e7307f14ed07c5 files 3; vm inactive (saved to disk)
06:38:24 set machine: run-x6ea15qyee|abandoned|host-a; machine set: 1
branch-inert-ended-start start client_answers=0.20s recovery_done=0.12s recovery_took=35ms
06:39:24 state after: sidecar 1403acab57215489; checkout 65e7307f14ed07c5 files 3; vm inactive
06:39:24 row diff: only machine
06:39:24 listed: run-x6ea15qyee Closed
06:39:24 journal lines naming run-x6ea15qyee: 0
journal: recovery: reconnecting sessions sessions=2 ... sessions done sessions=2 took=35ms

06:39:31 launched A run-6wx3r916d4 agent=fake mode=standard task=ticks 5400 (Working)
06:39:47 state before: sidecar 72b082dae7ea9230; checkout a00cdd6a505d9c25; vm active populated 1 frozen 0
06:39:47 set machine: run-6wx3r916d4|running|host-a; machine set: 2
branch-inert-active-start start client_answers=0.20s recovery_done=0.10s recovery_took=34ms
06:40:48 state after: sidecar 72b082dae7ea9230; checkout ae9eb5451d57200c; vm active populated 1 frozen 0
06:40:48 row diff: only machine (status running, reason empty)
06:40:48 listed: run-6wx3r916d4 Working
06:40:48 journal lines naming run-6wx3r916d4: 0
journal: recovery: reconnecting sessions sessions=2 (W, S) ... sessions done sessions=2 took=34ms
$ cloudfield kill run-6wx3r916d4
aether: rpc error -32603: stop session run-6wx3r916d4: it is on machine "host-a", and this server cannot stop a session on another machine
(exit 1)
06:40:53 row after kill: only machine differs; vm active populated 1 frozen 0

06:41:10 machine put back for C2 A; machine set: 0
branch-putback-start start client_answers=0.22s recovery_done=0.15s recovery_took=58ms
06:41:30 C2: Closed (asleep); db abandoned||closed; retained container
06:41:30 A: Working; db running||
06:41:36 A ticks.log [tick 118 ...] then 5 s later [tick 123 ...]
06:41:36 W: Working, ticks [tick 1417 ...]
```

A's checkout is its VM's `disk.qcow2` overlay; its mtime moves as the guest
writes `ticks.log`, which is why its metadata checksum changed. A was launched
at 06:39:31 and was at tick 118 at 06:41:31: one tick a second through the
stop, the start with machine set, the refused kill and the put-back start.

## Cleanup, step 5 restore, after-restore check

```
$ sh unit.sh /tmp/mm/verify/1459 cleanup K-branch-paths CH-branch-paths P-branch-paths R-branch-paths N A
deleted run-mk570e5hvr / run-pffsajjp6f / run-5xz8810nqf / run-2ecj19cyak / run-8crbbhv4zy / run-6wx3r916d4
$ sh restore-main.sh /tmp/mm/verify/1459
06:42:25 database copy and main binaries restored; source at b38b324531580d2050fcda8147daf39beee6cf03
06:42:36 active: active; schema_version 126
$ h.sh -u after-restore-check.sh <restore epoch>
W ticks.log: tick 1484 ...
N (run-8crbbhv4zy) in restored database: 0; N leftovers: (none)
warnings since restore: the same browser-image WARN as on main
session run-p36h3ph3we abandoned
session run-fbfkncwpkv abandoned
active
$ rmdir /tmp/mm/host2.lock   # owner file removed first
```
