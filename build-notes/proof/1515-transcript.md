# Proof of #1515 on `<server>` (2026-12-03, 07:25-09:05 UTC)

All commands run from the lead's sandbox with the scripts in
`/tmp/mm/verify/1515/scripts/`: copies of `/tmp/mm/verify/1459/scripts/`
(whose `update` merges the branch onto the saved main commit), with `snap`
extended to list the `aether-vm-*` units and their `cgroup.events`, plus
`kvm-remote.sh` for part 1 and `state-check.sh`. Full outputs in `raw/`;
each step's log is `raw/out/<step>/steps.log`. Part 1 (the KVM tests) is in
`kvm.md`.

## Lock and starting state

The lock was free; no `cfverify`, `a1` or `aether-vm-*` unit; no session
tap, only the server's `aether-vmproxy` link (`raw/state-before.txt`).

```
$ mkdir /tmp/mm/host2.lock     # owner written
$ h.sh -u state-check.sh
== server
active
== source HEAD
b38b324531580d2050fcda8147daf39beee6cf03
== units
== taps
aether-vmproxy   UNKNOWN ...
```

## Part 1 (07:26-08:10): KVM tests with the server stopped

See `kvm.md`. The server was stopped from 07:26:48 to 08:10:16 and answered
a client call 1 s after its start.

## Step 1: baseline on origin/main a3e8036d5

`origin/main` (a3e8036d5) is the branch's merge base and one dashboard
commit (#1474) past the installed b38b32453, so main was rebuilt at it.

```
$ sh baseline.sh /tmp/mm/verify/1515 a3e8036d5fb9311d40de0cffa4a590730256bde4
08:12:07 rebuilt and installed main at a3e8036d5fb9311d40de0cffa4a590730256bde4
08:12:09 launched W run-5t4sqjgf8n agent=fake mode=standard task=ticks 5400
08:12:12 launched S run-zv8qqh81sr agent=claude mode=enhanced task=demo
08:12:19 closed C1: session run-p8400fpc38 abandoned
08:12:20 closed C2: session run-63t1qfh9tv abandoned
08:12:24 reopen C2 on main: session run-63t1qfh9tv running
08:12:34 C2 after reopen: run-63t1qfh9tv Working
08:12:37 launched N run-j98e11ccr3 agent=claude mode=enhanced task=demo
08:18:19 N matches [(asleep)] after 335s
08:18:21 N after wake (0s): Waiting ...; ssh: awake
08:18:23 S matches [(asleep)]: run-zv8qqh81sr Waiting (asleep)
main-restart-1 restart client_answers=0.25s recovery_done=0.19s recovery_took=34ms
main-restart-2 restart client_answers=0.21s recovery_done=0.13s recovery_took=26ms
main-restart-3 restart client_answers=0.19s recovery_done=0.13s recovery_took=38ms
08:19:24 W Working; S Waiting (asleep)
schema_version 126 (rows per version: 126|1 125|1 124|1)
```

The VM units after main's three restarts (`raw/out/baseline/after-restarts/vm-cgroups.txt`):

```
aether-vm-run-5t4sqjgf8n.service populated 1 frozen 0     # W, working
aether-vm-run-63t1qfh9tv.service populated 1 frozen 0     # C2, closed
aether-vm-run-j98e11ccr3.service populated 1 frozen 0     # N, closed
aether-vm-run-p8400fpc38.service populated 1 frozen 0     # C1, closed
```

S, asleep on disk, has no unit. A closed session's VM stays up for
`lingerTimeout` (10 min, `internal/runtime/vm/lifecycle.go` on main) after
its agent exits, then powers off; the journal shows each closed session's
unit `Deactivated successfully` 10 min after its close on both builds (C1
closed 08:12:19, unit gone 08:22:20; C2 08:12:35 / 08:22:35; main's N
08:18:22 / gone by 08:29:11).

## Kill, a parent ending its subsession, a kept sandbox across a restart, on main

```
$ sh unit.sh /tmp/mm/verify/1515 paths main-paths
08:19:56 kill K: session run-dwm4v2namh running
08:20:11 K after kill: Closed; db: abandoned|killed
08:20:14 subsession start --harness fake --mode standard exit=0: {..."run_id":"run-mxx0vf2brz","parent_run_id":"run-mpt4j4he9q",...}
08:20:19 child before parent kill: Working; db: running|run-mpt4j4he9q|
08:20:19 kill P: session run-mpt4j4he9q running
08:20:24 child 5s after parent kill: Completed; db: completed|stopped by parent session run-mpt4j4he9q
08:20:32 R closed: db abandoned|closed; retained container
main-paths-restart restart client_answers=0.22s recovery_done=0.15s recovery_took=36ms
08:20:52 R after restart: Closed (asleep); db abandoned|closed; retained container
08:21:10 R after reopen: Working; ssh: reopened
```

Second view, the journal: K's unit `aether-vm-run-dwm4v2namh.service:
Deactivated successfully` at 08:19:57 (kill at 08:19:56); P's at 08:20:20
(kill at 08:20:19).

## Step 2: update to the branch merged onto main

The branch had moved to bbeb43fd6 by the time `update` fetched it (part 1
ran on 95c01ded1; see the verdict). The merge onto a3e8036d5 was a
fast-forward to the branch head.

```
$ sh update-to-branch.sh feat/vm-host-api /tmp/mm/verify/1515
08:21:17 branch feat/vm-host-api at bbeb43fd6f3f358efc1327d10a0f0ff4d6e61799 merged onto main a3e8036d5fb9311d40de0cffa4a590730256bde4: bbeb43fd6f3f358efc1327d10a0f0ff4d6e61799 tree 3a5b5fb1109b9c83467839b2c72f399bb350a0a4
$ cat raw/out/update/diffstat.txt
 internal/runtime/vm/engine.go        |   8 +-
 internal/runtime/vm/host.go          | 191 +++++++++++++++++++++++++
 internal/runtime/vm/host_test.go     | 269 +++++++++++++++++++++++++++++++++++
 internal/runtime/vm/kvm_host_test.go |  48 +++++++
 internal/runtime/vm/lifecycle.go     |  91 ++++++++++--
 5 files changed, 592 insertions(+), 15 deletions(-)
08:21:21 server stopped; database copied: -rw------- 1 root root 2473984 Dec  3 08:21 aether.db
08:21:21 client binary differs from main's; replaced
branch-first-start start client_answers=0.18s recovery_done=0.11s recovery_took=32ms
branch-restart-1 restart client_answers=0.22s recovery_done=0.13s recovery_took=34ms
branch-restart-2 restart client_answers=0.20s recovery_done=0.13s recovery_took=36ms
branch-restart-3 restart client_answers=0.21s recovery_done=0.13s recovery_took=29ms
```

The client changed by its build only (the pull request touches no client
package). No migration: `raw/out/update/migration-lines.txt` is empty,
schema stays 126 with one row per version, and `.schema runs` before and
after is identical (`diff` empty). `cloudfield-server status` after the
update differs from the baseline's only in free memory, free disk and the
count's time. After the update and three restarts W is `Working/running`,
S `Waiting/needs-attention` asleep on disk, C1, C2, N `Closed/abandoned`
(`raw/out/update/after-update/session-details.txt`), as in the baseline.

## Step 3: drive on the branch

```
$ sh drive.sh /tmp/mm/verify/1515
08:23:26 W working: ticks.log last line then [tick 657 ...] 5 s later [tick 663 ...]
08:23:28 wake S: session run-zv8qqh81sr needs-attention
08:23:28 S after wake: Waiting; ssh: awake
08:23:32 reopen C1: session run-p8400fpc38 running
08:23:42 C1 after reopen: Working
08:23:45 launched N run-zgm6h0zre1 agent=claude mode=enhanced task=demo
08:29:07 N matches [(asleep)] after 315s
08:29:09 N after wake (0s): Waiting; ssh: awake
08:29:10 N matches [Closed]: Closed (asleep)
```

```
$ sh unit.sh /tmp/mm/verify/1515 paths branch-paths
08:29:37 kill K: session run-6mexbhhw3f running
08:29:53 K after kill: Closed; db: abandoned|killed
08:30:01 child before parent kill: Working; db: running|run-73z8zxdb11|
08:30:01 kill P: session run-73z8zxdb11 running
08:30:06 child 5s after parent kill: Completed; db: completed|stopped by parent session run-73z8zxdb11
08:30:14 R closed: db abandoned|closed; retained container
branch-paths-restart restart client_answers=0.21s recovery_done=0.17s recovery_took=40ms
08:30:34 R after restart: Closed (asleep); db abandoned|closed; retained container
08:30:53 R after reopen: Working; ssh: reopened
```

Journal: K's unit deactivated at 08:29:38 (kill 08:29:37), P's at 08:30:02
(kill 08:30:01), 1 s each as on main. VM units after the drive
(`raw/out/branch-drive/after-drive/vm-cgroups.txt`): W, C1 (reopened and
closed again at 08:23:43), main's R (closed 08:21:11) and the new N, all
`populated 1 frozen 0`; main's N and C2 are gone 10 min after their closes,
as on main.

Journal, warnings and errors (`raw/journal-warnings-both.txt`): the only
WARN/ERROR line in either period is the same
`WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"`
(16 times on main from the baseline to the update, 12 times on the branch
from the update to the end of `branch-paths`; every `vm runtime` line in
both periods is this one). `comm -13` of the normalised warning lists
(`baseline/journal-main.warnings.norm`, `branch-drive/journal-branch.warnings.norm`)
is empty.

## Step 5: restore main

```
$ sh restore-main.sh /tmp/mm/verify/1515
08:31:30 database copy and main binaries restored; source at a3e8036d5fb9311d40de0cffa4a590730256bde4
restore-start start client_answers=0.19s recovery_done=0.14s recovery_took=56ms
08:31:41 active: active
schema_version 126; binaries = the saved main binaries (sha256 a3e6dd2b..., 4fa6424a...)
$ h.sh -u after-restore-check.sh <restore epoch>
W ticks.log: tick 1159 ...
N (run-zgm6h0zre1) in restored database: 0
N leftovers:
warnings since restore:
... WARN vm runtime: build the browser's disk image=aether/browser:test ...
session run-5t4sqjgf8n abandoned
session run-zv8qqh81sr abandoned
active
```

The branch-only sessions (K, P, its child, R, N of the branch) are not in
the restored database, and nothing of them is left: no VM directory, no
checkout, no scheduler sidecar, no unit (`raw/branch-only-leftovers.txt`).

## Part 1 again on the new head (bbeb43fd6)

See `kvm.md`, last section.
