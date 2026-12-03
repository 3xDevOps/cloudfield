# #1522 on the test server: transcript

Branch `feat/host-stage-sources` at 2e0c170a5, merged on the machine onto
`origin/main` 85ed6cddd (schema v127) as the scratch commit 5c1b8bd77
(the merge base was a3e8036d5, so this was a real merge; it holds only the
pull request's five files: `diffstat.txt`). One-machine test server for
session VMs (`<server>`), mock agents, 2026-12-03 09:20-09:50 UTC. Scripts in
`scripts/` (`remote.sh` runs on the machine; `unit.sh` runs one step of it
from the lead's sandbox). Full outputs in `raw/out/<step>/`.

## Step 1: main rebuilt, its migration, baseline sessions

The server ran main a3e8036d5 at schema 126. Rebuild main 85ed6cddd, copy
the database with the server stopped before main migrates it, install, start.

```
$ sh scripts/baseline.sh /tmp/mm/verify/1522 85ed6cddd1e1c2698558a2550ea41b6bc1d30edc
09:25:59 schema before the main rebuild: 126
09:25:59 database copied before main migrates it: aether.db 2478080 (to /var/lib/aether/verify/db-pre-main/)
09:26:00 rebuilt and installed main at 85ed6cddd...; schema now 127
09:26:03 launched W run-04kyf9rpem agent=fake mode=standard task=ticks 5400
09:26:05 launched S run-w0b106x83z agent=claude mode=enhanced task=demo
09:26:08 launched C1 run-1v3cmrrjpg ... / 09:26:12 launched C2 run-y0zq1n5yw8 ...
09:26:13 closed C1: session run-1v3cmrrjpg abandoned
09:26:22 reopen C2 on main: session run-y0zq1n5yw8 running   (closed again 09:26:33)
09:26:35 launched N run-me8n84y9hc; 09:26:40 N turn ended: Waiting
09:32:23 N matches [(asleep)] after 340s; wake N: needs-attention; N after wake: Waiting; ssh: awake
09:32:26 N Closed
09:32:26 S matches [(asleep)]
main-restart-1 restart client_answers=0.22s recovery_done=0.17s recovery_took=49ms
main-restart-2 restart client_answers=0.20s recovery_done=0.14s recovery_took=38ms
main-restart-3 restart client_answers=0.32s recovery_done=0.13s recovery_took=32ms
09:33:28 W Working, S Waiting (asleep)
```

## The touched path on main: a session from an `aether/` image only in Docker

Docker on the machine held no `aether/` image (`docker images 'aether/*'`
was empty). Make one as a saved environment was made, `docker commit` of a
container of the standard image with one file changed, point
`standard-image` at it, launch a session.

```
$ sh scripts/unit.sh /tmp/mm/verify/1522 dockerimg main
09:35:54 made aether/verify-1522:main with docker commit: sha256:8e685f18c9c2...
         docker images aether/*: aether/verify-1522:main 8e685f18c9c2 2.86GB 697MB
09:35:54 config set standard-image aether/verify-1522:main: /etc/aether/server.conf: standard-image = aether/verify-1522:main (was unset, meaning ghcr.io/3xdevops/aether-standard:latest)
dockerimg-main-restart restart client_answers=0.22s recovery_done=0.15s recovery_took=37ms
09:36:27 launched D-main run-c9rcpcpmx9 agent=fake mode=standard task=ticks 600
09:36:27 D-main Working 31.832 s after the launch call
09:36:27 in D: main tick 1 1796290587.010475435          (cat /etc/verify-1522; tail -1 /workspace/ticks.log)
09:36:27 tags.json now: {"aether/verify-1522:main":"sha256:0a46f125...","ghcr.io/3xdevops/aether-standard:latest":"sha256:8ec5d332..."}
```

The VM image store's spool directory `vm/images/tmp/` was empty afterwards
(`store-ls.txt`). Then a reference that does not exist:

```
$ cloudfield session "ticks 60" --agent fake --mode standard      # standard-image = aether/verify-1522:missing
aether: rpc error -32603: session run-4538ks1c3j failed: provisioning: scheduler: resolve environment user: vm runtime: image aether/verify-1522:missing: runtime: save image aether/verify-1522:missing: Error response from daemon: No such image: aether/verify-1522:missing
$ cloudfield sessions run-4538ks1c3j
status     Failed
reason     provisioning: scheduler: resolve environment user: vm runtime: image aether/verify-1522:missing: runtime: save image aether/verify-1522:missing: Error response from daemon: No such image: aether/verify-1522:missing
journal: ERROR scheduler: provisioning failed run=run-4538ks1c3j error="scheduler: resolve environment user: vm runtime: image aether/verify-1522:missing: runtime: save image ..."
```

`/etc/aether/server.conf` was put back (`cmp` equal) and the server restarted.

## Step 2: update to the branch merged with main

```
$ sh scripts/update-to-branch.sh feat/host-stage-sources /tmp/mm/verify/1522
09:37:17 branch feat/host-stage-sources at 2e0c170a5... merged onto main 85ed6cddd...: 5c1b8bd771eb... tree 82fc41e1...
09:37:27 server stopped; database copied (/var/lib/aether/verify/db-main/)
09:37:27 client binary differs from main's; replaced
branch-first-start start client_answers=0.17s recovery_done=0.11s recovery_took=31ms
branch-restart-1 restart client_answers=0.20s recovery_done=0.12s recovery_took=26ms
branch-restart-2 restart client_answers=0.22s recovery_done=0.16s recovery_took=35ms
branch-restart-3 restart client_answers=0.22s recovery_done=0.14s recovery_took=40ms
```

No migration line; schema 127 before and after; `.schema runs` identical
(`diff baseline/after-restarts/schema-runs.sql update/after-update/schema-runs.sql`
prints nothing). `cloudfield-server status` after the drive differs from
the baseline's only in GiB figures and the time of the count.

## Step 3: every session as it was, new launch, sleep, wake, close

```
$ sh scripts/drive.sh /tmp/mm/verify/1522
09:39:03 W working: Working; ticks.log last line then [tick 759 ...] 5 s later [tick 765 ...]
09:39:03 S matches [(asleep)]; wake S: needs-attention; S after wake: Waiting; ssh: awake
09:39:09 reopen C1: session run-1v3cmrrjpg running; C1 after reopen: Working; closed again
09:39:22 launched N run-dmsdq2mb0b; 09:39:27 turn ended: Waiting
09:44:44 N matches [(asleep)] after 315s; wake N; N after wake: Waiting; ssh: awake; closed
```

Journal, second view: `comm -13 baseline/journal-main.warnings.norm
branch-drive/journal-branch.warnings.norm` prints nothing. The only WARN in
either is `vm runtime: build the browser's disk image=aether/browser:test
error="runtime: save image aether/browser:test: Error response from daemon:
No such image: aether/browser:test"`, the same on both.

## The touched path on the branch: same commands

```
$ sh scripts/unit.sh /tmp/mm/verify/1522 dockerimg branch
09:45:01 made aether/verify-1522:branch with docker commit: sha256:05e43750265f...
09:45:35 launched D-branch run-d4azykr847 agent=fake mode=standard task=ticks 600
09:45:35 D-branch Working 33.338 s after the launch call
09:45:35 in D: branch tick 1 1796291135.191902719
09:45:35 tags.json now: {"aether/verify-1522:branch":"sha256:b2e35baa...", "aether/verify-1522:main":"sha256:0a46f125...", ...}
$ cloudfield session "ticks 60" --agent fake --mode standard      # standard-image = aether/verify-1522:missing
aether: rpc error -32603: session run-s8yx0ff72d failed: provisioning: scheduler: resolve environment user: vm runtime: image aether/verify-1522:missing: runtime: save image aether/verify-1522:missing: Error response from daemon: No such image: aether/verify-1522:missing
```

The journal's error line for the missing image, run id removed, is
byte-identical on both builds (`diff` prints nothing). The spool directory
was empty afterwards. The two images got different config digests (they
were committed separately), so each build spooled and built a full base disk.

## Step 5: restore

```
$ sh scripts/restore-main.sh /tmp/mm/verify/1522
09:46:46 database copy and main binaries restored; source at 85ed6cddd...
restore-start start client_answers=0.22s recovery_done=0.20s recovery_took=85ms
09:46:57 active: active   (schema 127)
$ sh h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 1235 ...
N (run-dmsdq2mb0b) in restored database: 0
N leftovers: (none)
warnings since restore: the same aether/browser:test WARN
session run-04kyf9rpem abandoned / session run-w0b106x83z abandoned
active
```

## The package's tests on both builds (supplement)

```
$ sh h.sh -f scripts/pkgtests.sh 85ed6cddd... 5c1b8bd77...
main   exit=0: ok internal/vmimage 7.775s  ok internal/gitengine 7.350s
main   TestStoreLocalImagesComeFromDocker PASS
branch exit=0: ok internal/vmimage 8.213s  ok internal/gitengine 7.590s
branch TestStoreLocalImagesComeFromDocker PASS
branch -tags integration TestCheckoutFromTheBasePack PASS
```
