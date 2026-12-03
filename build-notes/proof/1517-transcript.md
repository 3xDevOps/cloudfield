# #1517 transcript: host calls, one-machine behaviour unchanged

All commands run from the lead's sandbox with `s=/tmp/mm/verify/scripts2`
and `R=/tmp/mm/verify/1517-scripts/remote-1517.sh` (the #1516 copy with the
merge branch `verify-1517` and a `check` step for the database and
journal; kept in raw/scripts/). Each step runs on `<server>` as user cf in
a transient unit. Full outputs under raw/out/.

The branch before the rebase (2604539f2, base `feat/host-store`) conflicted
with main; the stop is in raw/merge-tree-before-rebase.txt. After the
rebase it merges cleanly:

```
$ git fetch -q origin main feat/host-calls
$ git log -1 --format=%H origin/main; git log -1 --format=%H origin/feat/host-calls
85ed6cddd1e1c2698558a2550ea41b6bc1d30edc
12fd609df15c36f1fe40e57f4833a5e5b06d9d2e
$ git merge-base origin/main origin/feat/host-calls
14fb5e97efe73d33d75e5b24e79b981eda442138
$ git merge-tree --write-tree origin/main origin/feat/host-calls
e15f5cbbdd8c9a5694fd8fc3fa264c5e1d51cb31
exit=0
```

Step 1, baseline: main moved since #1516's proof, so rebuild `origin/main`
85ed6cddd, launch W, S, C1, C2, drive a launch, sleep, wake and close, three
timed restarts.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 baseline 85ed6cddd1e1c2698558a2550ea41b6bc1d30edc
rebuilt and installed main at 85ed6cddd1e1c2698558a2550ea41b6bc1d30edc
reopen C2 on main: session run-2x1hhbajmd running
N matches [(asleep)] after 340s ... wake N ... ssh: awake ... N matches [Closed]
main-restart-1 restart client_answers=0.24s recovery_done=0.18s recovery_took=39ms
main-restart-2 restart client_answers=0.18s recovery_done=0.13s recovery_took=26ms
main-restart-3 restart client_answers=0.18s recovery_done=0.13s recovery_took=28ms
schema_version 127; rows per version, last 3: 127|1 126|1 125|1
```

Step 2: merge the branch into main's commit in a scratch branch, build,
stop, copy the database, install, time the first start and three restarts.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 update feat/host-calls
branch feat/host-calls at 12fd609df15c36f1fe40e57f4833a5e5b06d9d2e merged with main 85ed6cddd1e1c2698558a2550ea41b6bc1d30edc in local branch verify-1517 (never pushed): 694d6268f2cc05b6c1c10c13db7fb3e59ff90be2
server stopped; database copied: -rw------- 1 root root 1388544 Dec  3 09:39 aether.db
client binary differs from main's; replaced
branch-first-start start client_answers=0.16s recovery_done=0.11s recovery_took=22ms
branch-restart-1 restart client_answers=0.17s recovery_done=0.12s recovery_took=21ms
branch-restart-2 restart client_answers=0.18s recovery_done=0.13s recovery_took=26ms
branch-restart-3 restart client_answers=0.18s recovery_done=0.12s recovery_took=29ms
```

The client differs byte-wise though no client file changed (the build
stamps the source revision).

Step 3a: the migration and the new table, read-only in the database, and
the journal since the update.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 check after-update
$ select version, count(*) from schema_migrations where version >= 126 group by version
126|1
127|1
128|1
$ select count(*) from host_ops
0
$ select sql from sqlite_master where tbl_name = 'host_ops'
CREATE TABLE host_ops (id TEXT PRIMARY KEY, host_id TEXT NOT NULL REFERENCES hosts(id), ... answered_at INTEGER)
CREATE INDEX idx_host_ops_run ON host_ops(run_id, generation, seq)
CREATE INDEX idx_host_ops_open ON host_ops(host_id) WHERE state IN ('sent', 'unknown')
$ select machine, vm_generation from runs order by created_at desc limit 3
run-s6dehtkdey|[]|0
run-2x1hhbajmd|[]|0
run-cx8ex01850|[]|0
$ pragma integrity_check
ok
$ journalctl -u aether-server since the update | grep -i -E 'host.?call|host_ops|host op|hostcall|hostproto' | wc -l
0
$ journalctl -u aether-server since the update | grep -i migrat
(none: the server logs no migration line)
```

Against main's snapshot, the only schema difference is `host_ops` and its
two indexes (`diff schema-hosts.sql`); `runs` is identical.

Step 3b: the sessions from step 1 on the branch, then a new launch, sleep,
wake and close.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 drive branch-drive
W working: ticks.log last line then [tick 582 ...] 5 s later [tick 587 ...]
wake S: session run-2aett7f4ms needs-attention
S after wake: Waiting ...; ssh: awake
reopen C1: session run-cx8ex01850 running
C1 after reopen: run-cx8ex01850 Working
launched N run-4qrz0shsvv ... N matches [(asleep)] after 335s
wake N: session run-4qrz0shsvv needs-attention; ssh: awake
N matches [Closed]
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(empty: no new warning or error line)
```

Step 4: the same checks after the drive.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 check after-drive
126|1  127|1  128|1
$ select count(*) from host_ops
0
$ select machine, vm_generation from runs order by created_at desc limit 3
run-4qrz0shsvv|[]|0
run-s6dehtkdey|[]|0
run-2x1hhbajmd|[]|0
$ select count(*) from runs where machine <> '' or vm_generation <> 0
0
$ pragma integrity_check
ok
host-call journal lines: 0
```

Step 5: restore main's binaries and the database copy from step 2, start,
check, close W and S.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1517 restore
database copy and main binaries restored; source at 85ed6cddd1e1c2698558a2550ea41b6bc1d30edc
restore-start start client_answers=0.16s recovery_done=0.11s recovery_took=32ms
active: active
$ sh $s/h.sh -u $s/after-restore-check.sh <restore epoch>
W ticks.log: tick 973 ...
N (run-4qrz0shsvv) in restored database: 0
N leftovers:
warnings since restore:
WARN vm runtime: build the browser's disk image=aether/browser:test error="... No such image: aether/browser:test"
session run-6dvdyy51v1 abandoned
session run-2aett7f4ms abandoned
active
$ select max(version) from schema_migrations; host_ops objects
127
0
```

That one warning is in every journal of this proof, main's included. The
installed `aether-server` equals main's saved binary.
