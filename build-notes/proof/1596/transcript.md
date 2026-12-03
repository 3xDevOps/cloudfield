# #1596 on the test server: transcript

Branch `feat/home-estale-renamed` at 903079d9f, merged onto `origin/main`
c692ad498 on the machine as 445d9f898. Main build: c692ad498. One-machine
test server for session VMs (`<server>`), mock agents, 2026-12-03
17:28-19:03 UTC. Every step ran from this sandbox with
`sh scripts/unit.sh /tmp/mm/verify/1596 <step> [args]` (as user cf in the
transient unit `cfverify-<step>`), in the order of `scripts/run-1596.sh`.
`scripts/remote.sh` is the #1524 proof's with two new steps (`renames`,
`staleio`); `vm-rename.sh` and `vm-gitsave.sh` are new in-VM scripts; the
workload, hello, loop, check and eio scripts are the #1524 ones unchanged.
Full step logs: raw/out/<step>/steps.log (raw/runner.log has only the first
lines: unit.sh's scrub rewrote it while the runner still wrote to it).

## Step 1: baseline on main

Main rebuilt from c692ad498, database copied first with the server stopped
(`/var/lib/aether/verify/db-pre-1596/`), main installed. No migration.

```
17:28:44 schema before the main rebuild: 128
17:28:46 rebuilt and installed main at c692ad4984742659937b5362cc326913a4664a20; schema now 128
17:28:48 launched W run-k96q5f08cz agent=fake mode=standard task=ticks 5400
17:28:51 launched S run-mzks05dvtt agent=claude mode=enhanced task=demo
17:29:05 C1 matches [Closed] ... C2 matches [Closed]
17:29:08 reopen C2 on main: session run-menszchhc9 running
17:35:04 N matches [(asleep)] after 335s
17:35:06 N after wake (0s): ... Waiting ...; ssh: awake
17:35:08 S matches [(asleep)] after 0s: run-mzks05dvtt Waiting (asleep)
```

Three timed restarts on main (raw/out/timings.txt):

```
main-restart-1 restart client_answers=0.41s recovery_done=0.28s recovery_took=49ms
main-restart-2 restart client_answers=0.32s recovery_done=0.19s recovery_took=48ms
main-restart-3 restart client_answers=0.35s recovery_done=0.20s recovery_took=30ms
```

## Main: file workload, script starts, mock-agent launches (homework main)

The home in the VM is the FUSE home service:

```
home in the VM: HOME=/root uid=1000(ubuntu) ... aether-home /root fuse.aether rw,nosuid,nodev,relatime,user_id=0,group_id=0,default_permissions,allow_other,max_read=1048576
workload 1: create-2000 30.878 append-10000 120.788 rename-1000 19.672 git-init-commit 115.532 read-checksum 15.723 check files=2001 big_lines=10000 g=1000 f=1000 sum=a8a302ff8449f801 ... clean=0
workload 2: create-2000 30.380 append-10000 119.029 rename-1000 18.515 git-init-commit 116.476 read-checksum 15.013 ... sum=a8a302ff8449f801 ... clean=0
workload 3: create-2000 29.303 append-10000 115.384 rename-1000 18.874 git-init-commit 114.309 read-checksum 15.325 ... sum=a8a302ff8449f801 ... clean=0
exec of a script in the home: 20 of 20 started and answered
mock agent launches: 20 of 20 answered pong
```

## Main: rename writer and cat reader (renames main)

Two sessions RA and RB of the same member (admin). Both mount the same home;
a file written in RA reads back in RB:

```
file written in RA, read in RB: [shared-main]
```

One session, two shells (`sh $HOME/verify/rename.sh <label> both` in RA:
writer `printf 'version %d\n' $i > f.tmp; mv f.tmp f` 2,000 times, reader
`cat f` in a loop until the writer is done):

```
one session, run 1: writer: 2000 renames in 171.7 s, failed steps 0, final [version 2000]|reader: 4909 reads, 104 failed, 0 not a whole version|  reader stderr:     104 cat: f: No such file or directory
one session, run 2: writer: 2000 renames in 165.6 s, failed steps 0, final [version 2000]|reader: 4943 reads, 133 failed, 0 not a whole version|  reader stderr:     133 cat: f: No such file or directory
one session, run 3: writer: 2000 renames in 134.3 s, failed steps 0, final [version 2000]|reader: 4930 reads, 107 failed, 0 not a whole version|  reader stderr:     107 cat: f: No such file or directory
```

Two sessions (reader in RB started first, writer in RA 3 s later):

```
two sessions, run 1: writer in RA writer: 2000 renames in 184.1 s, failed steps 0 | reader in RB reader: 6501 reads, 0 failed, 0 not a whole version
two sessions, run 2: writer in RA writer: 2000 renames in 172.0 s, failed steps 0 | reader in RB reader: 6298 reads, 0 failed, 0 not a whole version
two sessions, run 3: writer in RA writer: 2000 renames in 170.4 s, failed steps 0 | reader in RB reader: 6357 reads, 0 failed, 0 not a whole version
```

50 editor-style saves (write `.notes.txt.swp`, `mv` over `notes.txt`), each
followed by `git status --porcelain` and `git commit -a`:

```
gitsave: 50 rounds in 49.1 s; failed saves 0, git status 0, git commit 0; commits 51 (want 51); lines 51 (want 51); clean 0; fsck 0 lines; stderr 0 lines
```

## Main: error text counts (staleio main)

`grep -c` over every VM directory touched since the baseline started
(console.log, monitor logs, the VM unit's journal) and the server journal:

```
period 17:28:35 to 18:15:01: 28 VMs touched; Stale file handle: VM logs 0, VM unit journals 0, server journal 0; Input/output error: VM logs 0, VM unit journals 0, server journal 0
```

Per VM: raw/out/staleio-main/per-vm.txt.

## Step 2: update to the branch

```
18:15:47 branch feat/home-estale-renamed at 903079d9f... merged onto main c692ad498...: 445d9f898... 
18:15:52 server stopped; database copied: ... aether.db
18:15:52 client binary differs from main's; replaced
```

Diff against main (raw/out/update/diffstat.txt): docs/testing.md,
docs/vm-guest.md, internal/guest/home/fs_linux.go (+11 -1),
internal/guest/home/rename_kvm_linux_test.go (new). No migration line
(raw/out/update/migration-lines.txt empty); schema 128, one row per version;
`.schema runs` identical to the baseline's. `cloudfield-server status`
differs only in free memory, free disk and the time of its count.

```
branch-first-start start client_answers=0.29s recovery_done=0.14s recovery_took=29ms
branch-restart-1 restart client_answers=0.31s recovery_done=0.23s recovery_took=58ms
branch-restart-2 restart client_answers=0.31s recovery_done=0.17s recovery_took=32ms
branch-restart-3 restart client_answers=0.33s recovery_done=0.19s recovery_took=33ms
```

## Step 3: sessions after the update (drive)

```
W working: ... ticks.log last line then [tick 2795 ...] 5 s later [tick 2800 ...]
wake S: session run-mzks05dvtt needs-attention
S after wake: ... Waiting ...; ssh: awake
reopen C1: session run-vz0447bg0k running
C1 after reopen: run-vz0447bg0k Working ...
launched N run-pyrej86bd8
N matches [(asleep)] after 320s
N after wake (0s): ... ssh: awake
N matches [Closed]
```

## Branch: file workload, script starts, mock-agent launches

```
workload 1: create-2000 31.244 append-10000 117.588 rename-1000 19.319 git-init-commit 117.641 read-checksum 15.641 ... sum=a8a302ff8449f801 ... clean=0
workload 2: create-2000 30.867 append-10000 118.348 rename-1000 19.118 git-init-commit 117.404 read-checksum 15.523 ... sum=a8a302ff8449f801 ... clean=0
workload 3: create-2000 29.565 append-10000 117.727 rename-1000 18.864 git-init-commit 119.022 read-checksum 15.408 ... sum=a8a302ff8449f801 ... clean=0
exec of a script in the home: 20 of 20 started and answered
mock agent launches: 20 of 20 answered pong
```

## Branch: rename writer and cat reader

```
file written in RA, read in RB: [shared-branch]
one session, run 1: writer: 2000 renames in 167.3 s, failed steps 0, final [version 2000]|reader: 4919 reads, 0 failed, 0 not a whole version|
one session, run 2: writer: 2000 renames in 169.3 s, failed steps 0, final [version 2000]|reader: 4929 reads, 0 failed, 0 not a whole version|
one session, run 3: writer: 2000 renames in 135.7 s, failed steps 0, final [version 2000]|reader: 4925 reads, 0 failed, 0 not a whole version|
two sessions, run 1: writer in RA writer: 2000 renames in 182.1 s, failed steps 0 | reader in RB reader: 5896 reads, 0 failed, 0 not a whole version
two sessions, run 2: writer in RA writer: 2000 renames in 172.0 s, failed steps 0 | reader in RB reader: 5801 reads, 0 failed, 0 not a whole version
two sessions, run 3: writer in RA writer: 2000 renames in 170.1 s, failed steps 0 | reader in RB reader: 5789 reads, 0 failed, 0 not a whole version
gitsave: 50 rounds in 51.6 s; failed saves 0, git status 0, git commit 0; commits 51 (want 51); lines 51 (want 51); clean 0; fsck 0 lines; stderr 0 lines
```

## Branch: error text counts

```
period 18:15:46 to 19:02:29: 29 VMs touched; Stale file handle: VM logs 0, VM unit journals 0, server journal 0; Input/output error: VM logs 0, VM unit journals 0, server journal 0
```

## Journal warnings, both builds

WARN/ERROR lines in the server journal, baseline to update (main) and since
the update (branch), times and run ids removed, counted:

```
     33 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: ...
     29 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: ...
```

The same missing-image warning only, on both builds. No new kind of line.

## Step 5: restore

```
database copy and main binaries restored; source at c692ad4984742659937b5362cc326913a4664a20
restore-start start client_answers=0.22s recovery_done=0.20s recovery_took=60ms
active: active
```

After-restore check (raw/after-restore-check.txt): W still ticking
(`tick 5384`), N not in the restored database and nothing left of it, the
only warning since the restore the same missing-image one; W and S then
closed with `--outcome abandoned`. Installed server and client `cmp` equal
to /var/lib/aether/verify/main-bin/.
