# #1524 (second head) on the test server: transcript

Branch `feat/home-kept-results`. The brief named head 680b21580; the lead
then said the head moved to 4662545f2 ("refuse a call read late from a
connection the guest dropped", one commit on top of 680b21580). The update
step fetched the branch after that push, so every branch result below is
from 4662545f2, merged on the machine onto `origin/main` 7da87341d (schema
v128) as the scratch commit 2ac93ece0 (12 files, `raw/out/update/diffstat.txt`;
no conflict). Nothing was run on 680b21580. One-machine test server for
session VMs (`<server>`), mock agents, 2026-12-03 12:08-13:45 UTC.

Scripts in `scripts/`: `run-1524b.sh` (the order, runs in the lead's
sandbox), `unit.sh` (one step as a transient unit on the machine),
`remote.sh` (the steps, on the machine; changes from the first proof listed
in its header), `vm-*.sh` (in the session VM, from the home; `vm-eio.sh` is
new). Full outputs in `raw/out/<step>/`. The runner's own log was lost
(`unit.sh` rewrites every file under `raw/` when it scrubs, which unlinked
the open log); each step's `steps.log` has the same lines.

## Step 1: baseline, main rebuilt

```
$ sh scripts/run-1524b.sh /tmp/mm/verify/1524b 7da87341d...
schema before the main rebuild: 127
database copied before main migrates it (/var/lib/aether/verify/db-pre-v128/)
rebuilt and installed main at 7da87341d...; schema now 128
launched W run-k7b6za92xb fake standard "ticks 5400"; S run-6hpz9zfxdc claude enhanced
C1 run-wrnhzrv0gd, C2 run-3fgawtgbfp closed (abandoned); C2 reopened on main: Working; closed again
N run-vj2gw7vx1t: turn ended Waiting; (asleep) after 335s; wake: Waiting, ssh: awake; closed
main-restart-1 restart client_answers=0.29s recovery_done=0.21s recovery_took=47ms
main-restart-2 restart client_answers=0.27s recovery_done=0.18s recovery_took=45ms
main-restart-3 restart client_answers=0.28s recovery_done=0.16s recovery_took=37ms
W Working, S Waiting (asleep); schema 128
```

## File workload, script starts and mock-agent launches on main (session H-main)

```
home in the VM: HOME=/root ... aether-home /root fuse.aether rw,... fuseblk
workload 1: create-2000 29.499 append-10000 114.401 rename-1000 18.267 git-init-commit 111.095 read-checksum 14.678
workload 2: create-2000 28.632 append-10000 111.608 rename-1000 17.641 git-init-commit 109.633 read-checksum 14.636
workload 3: create-2000 28.142 append-10000 112.044 rename-1000 17.798 git-init-commit 110.434 read-checksum 14.618
check files=2001 big_lines=10000 g=1000 f=1000 sum=a8a302ff8449f801 clean=0      (every run)
memory before: MemoryCurrent 731791360 (vm-monitor RSS 55060 KiB); after: 666554368 (49868 KiB)
exec of a script in the home: 20 of 20 started and answered
mock agent launches: 20 of 20 answered pong     (launch to turn end: median 4.21 s, 3.98-4.56)
```

## Append loop across a sleep and wake on main (one cycle)

One line every 200 ms (`vm-loop.sh`, started with `setsid -f`, its stderr
to `/tmp/loop-<label>.err` in the VM):

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b sleeptest main-p02 0.2 1
loop on L started: 48 lines after 5 s; L's VM unit CPU over 20 s: .405 cores
L-main-p02 matches [(asleep)] after 310s
cycle 1: L asleep: loop file 1571 lines, 30 s later 1571 (host side)
cycle 1: wake L: session run-19bjxhew1j needs-attention
cycle 1: L after wake: Waiting; loop file 1576 lines, 20 s later 1668
loop check in the VM: end: next 1672; 1671 lines, 0 out of place, last 1671; duplicates 0
loop check host side: 1671 lines, 0 out of place; duplicates 0
EIO in the VM: loop stderr: 0 lines; matching: 0 | kernel log: 0 lines | journal: no journalctl in the VM
EIO host side: console.log 0, monitor.log 0, monitor.log.1 0, unit journal 0, server journal lines naming the run 0
```

## Server restart with an appending session, on main

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b restarttest main
loop on R: 117 lines 20 s after the start
main-loop-restart restart client_answers=0.45s recovery_done=1.77s recovery_took=1.514s
after the restart: loop file 122 lines, 30 s later 261; R Waiting; W Working
loop check in the VM: end: next 265; 264 lines, 0 out of place, last 264; duplicates 0
loop check host side: 264 lines, 0 out of place; duplicates 0
EIO in the VM: loop stderr 0 lines, matching 0; host side: every count 0
```

## "Input/output error" over the whole main drive

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b eiocount main baseline
grep -c 'Input/output error' since 12:08:39: 30 VMs touched, sum of their console+monitor logs 0,
sum of their unit journals 0, nonzero VMs 0; server journal 0
```

## Step 2: update to the branch merged with main

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b update feat/home-kept-results
branch feat/home-kept-results at 4662545f2... merged onto main 7da87341d...: 2ac93ece0... tree 846a908a...
server stopped; database copied (/var/lib/aether/verify/db-main/)
client binary differs from main's; replaced
branch-first-start start client_answers=0.25s recovery_done=0.14s recovery_took=38ms
branch-restart-1 restart client_answers=0.29s recovery_done=0.19s recovery_took=54ms
branch-restart-2 restart client_answers=0.30s recovery_done=0.19s recovery_took=45ms
branch-restart-3 restart client_answers=0.28s recovery_done=0.15s recovery_took=33ms
```

`migration-lines.txt` is empty; schema 128 before and after;
`.schema runs` identical to the baseline's (`diff` prints nothing).

## Step 3: sessions as they were, new launch, sleep, wake, close

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b drive branch-drive
W working: ticks.log [tick 2146 ...] 5 s later [tick 2151 ...]
wake S: needs-attention; S after wake: Waiting; ssh: awake
reopen C1: session run-wrnhzrv0gd running; after reopen: Working; closed again
launched N run-08tjmrh683; turn ended: Waiting
N (asleep) after 340s; wake: Waiting; ssh: awake; closed
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(nothing)
```

## File workload, script starts and launches on the branch (session H-branch)

```
workload 1: create-2000 30.802 append-10000 117.840 rename-1000 18.688 git-init-commit 119.017 read-checksum 15.807
workload 2: create-2000 30.082 append-10000 118.768 rename-1000 18.831 git-init-commit 117.104 read-checksum 15.527
workload 3: create-2000 29.276 append-10000 118.675 rename-1000 19.285 git-init-commit 115.107 read-checksum 15.440
check files=2001 big_lines=10000 g=1000 f=1000 sum=a8a302ff8449f801 clean=0      (every run)
memory before: MemoryCurrent 762331136 (vm-monitor RSS 54504 KiB); after: 651333632 (49400 KiB)
exec of a script in the home: 20 of 20 started and answered
mock agent launches: 20 of 20 answered pong     (median 4.21 s, 4.00-4.56)
EIO host side for H-branch: every count 0
```

## Append loop across five sleeps and wakes in a row on the branch

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b sleeptest branch-p02 0.2 5
loop on L started: 47 lines after 5 s; L's VM unit CPU over 20 s: .412 cores
cycle 1: asleep after 320s: 1611 lines, 30 s later 1611; wake; after wake 1617, 20 s later 1709
cycle 2: asleep: 3113, 30 s later 3113; wake; after wake 3117, 20 s later 3211
cycle 3: asleep: 4639, 30 s later 4639; wake; after wake 4645, 20 s later 4738
cycle 4: asleep: 6171, 30 s later 6171; wake; after wake 6177, 20 s later 6270
cycle 5: asleep: 7708, 30 s later 7708; wake; after wake 7713, 20 s later 7807
sleep and wake cycles done: 5 of 5
loop check in the VM: end: next 7810; 7809 lines, 0 out of place, last 7809; duplicates 0
loop check host side: 7809 lines, 0 out of place; duplicates 0
EIO in the VM: loop stderr: 0 lines; matching: 0 | kernel log: 0 lines | journal: no journalctl in the VM
EIO host side: console.log 0, monitor.log 0, monitor.log.1 0, unit journal aether-vm-run-c0edkgy555 0,
server journal lines naming run-c0edkgy555 0
```

## Server restart with an appending session, on the branch

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b restarttest branch
loop on R: 119 lines 20 s after the start
branch-loop-restart restart client_answers=0.34s recovery_done=0.77s recovery_took=573ms
after the restart: loop file 123 lines, 30 s later 265; R Waiting; W Working
loop check in the VM: end: next 268; 267 lines, 0 out of place, last 267; duplicates 0
loop check host side: 267 lines, 0 out of place; duplicates 0
EIO in the VM: loop stderr 0 lines, matching 0; host side: every count 0
```

## The two KVM-tagged tests as root, three times each (source 2ac93ece0)

```
$ sudo go test -count=1 -tags kvm -run '^TestKVMRepeatedCallsRunAtMostOnce$' -v ./internal/guest/home/   # x3
run 1/2/3 exit=0: --- PASS: TestKVMRepeatedCallsRunAtMostOnce (0.01s)
  replay_kvm_linux_test.go:172: exclusive create across a restart: exit status 2: sh: 1: cannot create excl: Input/output error
  replay_kvm_linux_test.go:172: append across a restart: exit status 1: sh: 1: echo: echo: I/O error
  replay_kvm_linux_test.go:172: rename across a restart: exit status 1: mv: cannot move 'ra' to 'rb': Input/output error
  replay_kvm_linux_test.go:201: append lost before the service read it: <nil>:
$ sudo go test -count=1 -tags kvm -run '^TestKVMStartExecsAProgramFromASlowHome$' -v ./internal/guest/helper/   # x3
run 1/2/3 exit=0: --- PASS: TestKVMStartExecsAProgramFromASlowHome (0.72s)
  process_home_linux_test.go:127: started and ended in 512.795096ms / 512.182813ms / 511.346535ms
```

The same four log lines in all three runs of the first test: the guest saw
EIO for an exclusive create, an append and a rename cut by a file-service
restart, and the append lost before the service read it ran with no error.

## "Input/output error" over the whole branch drive

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b eiocount branch update
grep -c 'Input/output error' since 12:44:16: 40 VMs touched, sum of their console+monitor logs 0,
sum of their unit journals 0, nonzero VMs 0; server journal 0
```

## Journal, second view

WARN and ERROR lines, main from the baseline to the update
(`raw/main-warnings-baseline-to-update.log`, 39) and the branch from the
update to the restore (`raw/branch-warnings-since-update.log`, 34), by kind:

```
main:   35 WARN vm runtime: build the browser's disk image=aether/browser:test ...
         2 WARN sshd: stop ssh execution; will retry ... / 2 ERROR sshd: ssh execution left running ...
branch: 30 WARN vm runtime: build the browser's disk image=aether/browser:test ...
         2 WARN sshd: stop ssh execution; will retry ... / 2 ERROR sshd: ssh execution left running ...
```

One sshd pair per detached loop (two loops per build), as in the first
proof; no other kind of line.

## Step 5: restore

```
$ sh scripts/unit.sh /tmp/mm/verify/1524b restore
database copy and main binaries restored; source at 7da87341d...
restore-start start client_answers=0.27s recovery_done=0.24s recovery_took=112ms
active: active
$ sh h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 5400 ...        (W's task had ended on its own)
N (run-08tjmrh683) in restored database: 0; N leftovers: (none)
warnings since restore: the aether/browser:test WARN only
session run-k7b6za92xb abandoned / session run-6hpz9zfxdc abandoned
active
```
