# #1595 on the test server: transcript

Branch `feat/home-unit` at 25c8b3d6a, merged onto `origin/main` 57aa7111e on
the machine as 11d8c8738 (tree 63ad65f1c). Main build: 57aa7111e, rebuilt
from source at the start. One-machine test server for session VMs
(`<server>`), mock agents, 2026-12-03 20:09-20:29 UTC, lock
/tmp/mm/host2.lock held throughout. Scripts: `scripts/` (remote.sh is the
#1596 proof's, with the changes its header lists under #1595). Every step
ran as `sh scripts/unit.sh /tmp/mm/verify/1595 <step> [args]`, in order, from
`sh scripts/run-1595.sh /tmp/mm/verify/1595 57aa7111e3453d06ca2d4b2bde339c98a1bd2971`.
Run ids are shown as `run-<id>`.

## What the pull request says should happen on this build

The description, section "Inert": "Nothing calls `Manager` yet; the calls
stream (R1) starts and stops units. A server with no host row behaves as
before. The home is never served inside the server process." The diff
confirms it: outside `internal/hosthome`, the only new reference is the
`vm-home` dispatch in `cmd/aether-server/main.go`.

## Step 1: baseline on main

Main rebuilt from 57aa7111e (no migration: schema 128 before and after).

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 baseline 57aa7111e3453d06ca2d4b2bde339c98a1bd2971
20:10:01 schema before the main rebuild: 128
20:10:02 rebuilt and installed main at 57aa7111e3453d06ca2d4b2bde339c98a1bd2971; schema now 128
20:10:05 launched W run-<id> agent=fake mode=standard task=ticks 5400
20:10:08 launched S run-<id> agent=claude mode=enhanced task=demo
20:10:16 closed C1: session run-<id> abandoned
20:10:22 closed C2: session run-<id> abandoned
20:10:25 reopen C2 on main: session run-<id> running
20:10:35 C2 after reopen: run-<id> Working claude enhanced ...
20:10:38 launched N run-<id> agent=claude mode=enhanced task=demo        (drive on main)
20:16:21 N matches [(asleep)] after 335s
20:16:23 N after wake (0s): run-<id> Waiting ...; ssh: awake
20:16:25 S matches [(asleep)]
main-restart-1 restart client_answers=0.42s recovery_done=0.26s recovery_took=51ms
main-restart-2 restart client_answers=0.35s recovery_done=0.20s recovery_took=33ms
main-restart-3 restart client_answers=0.33s recovery_done=0.21s recovery_took=34ms
20:17:27 snapshot after-restarts; vm units: 4 x aether-vm-run-<id>.service active running; home units: 0 aether-home-* units loaded
```

## Sessions running on main: any home unit?

H, a Standard `fake` session, launched beside W (working) and S (asleep).
A file written in H's home is read back; the home is a FUSE mount.

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 homeunits main
20:17:51 H matches [Working] after 0s
20:17:52 home in H: home-1595-main|1000:1000 700 /root|aether-home /root fuse.aether rw,nosuid,nodev,relatime,user_id=0,group_id=0,default_permissions,allow_other,max_read=1048576 0 0|
20:17:52 while running: 0 aether-home-* units loaded; vm-home processes: 0; data dir hosts/: ls: cannot access '/var/lib/aether/hosts': No such file or directory
20:17:52 aether-* units by kind: 1 aether-server.service; 5 aether-vm-run-<id>.service;
20:17:52 aether-server vm-* processes by command: 5 root vm-monitor;
20:17:52 after closing H: 0 aether-home-* units loaded
```

## Journal on main, baseline to update

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 jgrep main baseline
period 20:09:49 to 20:18:09, whole system journal 30445 lines: aether-home/vm-home 0; EPERM/operation not permitted 2; refused 0; Input/output error 0
eperm by source: 2 fwupd:
```

## Step 2: update to the branch

`docs/testing.md` conflicted (main and the branch each added one line at the
same place in the KVM test table). The step resolved it as the union of both
sides; that is the only change to the merge. The client binary differs from
main's: `docs/*.md` is embedded (`docs/embed.go`), and the build stamps the
commit.

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 update feat/home-unit
20:18:32 merge conflicts in: docs/testing.md
20:18:33 docs/testing.md resolved as the union of both sides: 1 table lines changed against main
20:18:33 branch feat/home-unit at 25c8b3d6a497bb9bab7e0902ddba76dc1827b8a8 merged onto main 57aa7111e3453d06ca2d4b2bde339c98a1bd2971: 11d8c87385a1fd1dfc980ba7a95b2001350c53a4
 cmd/aether-server/main.go | 5 +, docs/testing.md | 1 +, internal/hosthome/* (6 files) ... 8 files changed, 599 insertions(+)
20:18:36 server stopped; database copied: aether.db 3555328 bytes
20:18:36 client binary differs from main's; replaced
branch-first-start start client_answers=0.28s recovery_done=0.17s recovery_took=43ms
branch-restart-1 restart client_answers=0.35s recovery_done=0.20s recovery_took=42ms
branch-restart-2 restart client_answers=0.30s recovery_done=0.19s recovery_took=34ms
branch-restart-3 restart client_answers=0.32s recovery_done=0.18s recovery_took=26ms
```

## Step 3: drive on the branch

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 drive branch-drive
20:20:20 W working: ticks.log last line then [tick 595 ...] 5 s later [tick 600 ...]
20:20:22 wake S: session run-<id> needs-attention
20:20:22 S after wake: run-<id> Waiting ...; ssh: awake
20:20:26 reopen C1: session run-<id> running
20:20:36 C1 after reopen: run-<id> Working claude enhanced ...
20:20:40 launched N run-<id> agent=claude mode=enhanced task=demo
20:26:23 N matches [(asleep)] after 335s
20:26:25 N after wake (0s): run-<id> Waiting ...; ssh: awake
20:26:26 N matches [Closed]
20:26:27 snapshot after-drive; home units: 0 aether-home-* units loaded
```

Schema version 128 and `.schema runs` (md5 a0bb2acf...) are the same in all
four snapshots (main after restarts, branch after update, branch after drive,
main after restore). `cloudfield-server status` after the drive, main against
branch, differs only in free disk and the count time:

```
$ diff main-drive/after-drive/server-status.txt branch-drive/after-drive/server-status.txt
< disk     Cloudfield data filesystem: 412.9 GiB free of 439.8 GiB; ...
> disk     Cloudfield data filesystem: 412.5 GiB free of 439.8 GiB; ...
<          (counted by the server 3s ago, at 2026-12-03T20:16:21Z; ...)
>          (counted by the server 14s ago, at 2026-12-03T20:26:12Z; ...)
```

## Sessions running on the branch: any home unit?

Same check as on main, with W working and S awake (woken by the drive).

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 homeunits branch
20:26:55 home in H: home-1595-branch|1000:1000 700 /root|aether-home /root fuse.aether rw,nosuid,...|
20:26:55 while running: 0 aether-home-* units loaded; vm-home processes: 0; data dir hosts/: ls: cannot access '/var/lib/aether/hosts': No such file or directory
20:26:55 aether-* units by kind: 1 aether-server.service; 5 aether-vm-run-<id>.service;
20:26:55 aether-server vm-* processes by command: 5 root vm-monitor;
20:26:55 after closing H: 0 aether-home-* units loaded
```

## Root test of the branch on this machine, three times

As root, on the merged source, the server running: build the server, then
`AETHER_VM_TEST_SERVER=<bin> go test -count=1 -tags kvm -run
'^TestKVMHomeUnitServesItsShare$' -v ./internal/hosthome/`, with a 20 ms
poller recording each unit once its main process runs `vm-home`.

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 roottest
source at 11d8c87385a1fd1dfc980ba7a95b2001350c53a4; systemd 255 (255.4-1ubuntu8.19); libseccomp libseccomp2:amd64 2.5.5-1ubuntu3.1; kernel 7.0.0-1020-azure; go version go1.26.11 linux/amd64
before: 0 aether-home units; /opt: containerd
run 1 exit=0 in 1.2340s: --- PASS: TestKVMHomeUnitServesItsShare (0.32s) PASS ok ... 0.335s; units caught by the poller: 2
run 1 uids of the units' processes: 65498 63480
run 2 exit=0 in 1.0016s: --- PASS: TestKVMHomeUnitServesItsShare (0.31s) ...; units caught by the poller: 2
run 2 uids of the units' processes: 65498 63480
run 3 exit=0 in 1.0011s: --- PASS: TestKVMHomeUnitServesItsShare (0.31s) ...; units caught by the poller: 2
run 3 uids of the units' processes: 65498 63480
journal since start: 30 lines naming aether-home; matching system call|syscall|seccomp|ambient|capabilit: 0
after: 0 aether-home units; /opt: containerd
```

One unit as the poller caught it (run 1; the second is the same with
`hosthometest2` and uid 63480):

```
Restart=on-failure
MemoryMax=268435456
MemorySwapMax=0
CapabilityBoundingSet=cap_chown cap_dac_override cap_dac_read_search cap_fowner cap_fsetid
AmbientCapabilities=cap_chown cap_dac_override cap_dac_read_search cap_fowner cap_fsetid
User=aether-home-run-hosthometest1
DynamicUser=yes
PrivateDevices=yes
ProtectHome=yes
ProtectSystem=strict
NoNewPrivileges=yes
SystemCallFilter=~connect io_uring_enter io_uring_register io_uring_setup open_by_handle_at
SystemCallArchitectures=native
RestrictAddressFamilies=AF_UNIX
  UID   GID COMMAND
65498 65498 /opt/aether-home-kvm<n>/aether-server vm-home /opt/aether-home-kvm<n>/data/hosts/homes/run-hosthometest1/home-<n>.json
Uid: 65498 x4  Gid: 65498 x4  Groups: 65498  CapEff/CapAmb: 000000000000001f  NoNewPrivs: 1  Seccomp: 2
```

The 30 journal lines are systemd's Starting, Started, Stopping,
"Deactivated successfully" and Stopped for the two test units, five per unit
per run.

## Journal on the branch, update to restore

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 jgrep branch update
period 20:18:32 to 20:27:53, whole system journal 34297 lines: aether-home/vm-home 30; EPERM/operation not permitted 0; refused 0; Input/output error 0
```

All 30 aether-home lines name `hosthometest1` or `hosthometest2`, the root
test's units. Server WARN/ERROR lines: main, baseline to update, 11; branch,
update to restore, 7; every one `WARN vm runtime: build the browser's disk
image=aether/browser:test error=... No such image: aether/browser:test`.

## Step 5: restore main

```
$ sh scripts/unit.sh /tmp/mm/verify/1595 restore
20:28:15 database copy and main binaries restored; source at 57aa7111e3453d06ca2d4b2bde339c98a1bd2971
restore-start start client_answers=0.30s recovery_done=0.18s recovery_took=41ms
20:28:26 active: active
$ sh /tmp/mm/spike/out/a/scripts/h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 1084 ...
N (run-<id>) in restored database: 0
N leftovers:
warnings since restore: WARN vm runtime: build the browser's disk image=aether/browser:test ... (1 line)
session run-<id> abandoned   (W)
session run-<id> abandoned   (S)
active
```

Afterwards: installed server and client `cmp` equal to main's saved
binaries, source at 57aa7111e with a clean tree, schema 128, no
`aether-home-*` or `cfverify-*` unit active, `/opt` holds only `containerd`
as before, the root test's binary directory removed.
