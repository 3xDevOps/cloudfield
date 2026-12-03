# #1524 on the test server: transcript

Branch `feat/home-kept-results` at f01d90a0d (newer than the brief's
d2a40c6f8: one commit, "keep a VM from filling the host log with refused
repeats", `gh pr view 1524` shows it as the head), merged on the machine
onto `origin/main` 85ed6cddd (schema v127) as the scratch commit 2b837d232
(10 files, `raw/out/update/diffstat.txt`). The server was already on main
85ed6cddd from the #1522 proof, with that proof's restored database. One-
machine test server for session VMs (`<server>`), mock agents, 2026-12-03
09:48-12:00 UTC. Scripts in `scripts/` (`remote.sh` runs on the machine,
`unit.sh` runs one of its steps from the lead's sandbox, `vm-*.sh` run in
the session VM from the home). Full outputs in `raw/out/<step>/`.

## Step 1: baseline on main

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 baseline
launched W run-2whh4v265z agent=fake mode=standard task=ticks 5400
launched S run-nw3g0hy8ch agent=claude mode=enhanced task=demo
C1 run-1cjdvm4x2j, C2 run-kegtmwf1xd closed (abandoned); C2 reopened on main: Working; closed again
N run-ar54td47d8: turn ended Waiting; (asleep) after 310s; wake: Waiting, ssh: awake; closed
main-restart-1 restart client_answers=0.29s recovery_done=0.24s recovery_took=60ms
main-restart-2 restart client_answers=0.21s recovery_done=0.14s recovery_took=32ms
main-restart-3 restart client_answers=0.21s recovery_done=0.14s recovery_took=37ms
W Working, S Waiting (asleep); schema 127
```

## The home in a session VM

```
$ cloudfield ssh <H> 'echo HOME=$HOME; id; grep " $HOME " /proc/mounts; stat -f -c "%T" $HOME'
HOME=/root
uid=1000(ubuntu) gid=1000(ubuntu) groups=1000(ubuntu)
aether-home /root fuse.aether rw,nosuid,nodev,relatime,user_id=0,group_id=0,default_permissions,allow_other,max_read=1048576 0 0
fuseblk
```

## File workload on main (session H-main, `scripts/vm-wl.sh`, 3 runs)

```
$ cloudfield ssh run-gcqw7r557m "sh \$HOME/verify/wl.sh main-1"     # and main-2, main-3
workload 1: create-2000 30.168 append-10000 115.492 rename-1000 17.917 git-init-commit 116.936 read-checksum 15.162
workload 2: create-2000 30.428 append-10000 119.596 rename-1000 18.395 git-init-commit 113.431 read-checksum 15.158
workload 3: create-2000 29.561 append-10000 115.293 rename-1000 18.233 git-init-commit 114.801 read-checksum 15.360
check files=2001 big_lines=10000 g=1000 f=1000 sum=a8a302ff8449f801 clean=0      (every run)
```

The VM's unit before and after (`mem-before.txt`, `mem-after.txt`): the
monitor is the process `aether-server vm-monitor /var/lib/aether/vm/<run>`.

```
before: MemoryCurrent 756178944   vm-monitor RSS 55376 KiB
after:  MemoryCurrent 643637248   vm-monitor RSS 49636 KiB
```

A script in the home, 20 times: `cloudfield ssh <H> "\$HOME/verify/hello.sh <k>"`
answered `hello <k>` 20 of 20 times (`hello.txt`).

## A home write loop across a sleep, on main

The brief's loop (one line every 10 ms, `scripts/vm-loop.sh`, detached in a
fresh session L):

```
10:39:35 loop on L started: 381 lines after 5 s (host side)
10:39:55 L's VM unit CPU over 20 s with the loop: 1.651 cores; loop file 1116 lines
10:55:03 TIMEOUT L-main did not match [(asleep)] in 900s: Waiting
10:56:09 loop check in the VM: end: next 41400; 41399 lines, 0 out of place, last 41399; duplicates 0
```

The VM never fell asleep: a VM using over half a core in the guest stays
awake (`internal/scheduler/sleep.go`, `guestBusyPercent = 50`). Each append
through the home costs a file-service round trip, so the loop wrote about
45 lines a second, not 100. The same loop with one line every 200 ms:

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 sleeptest main-p02 0.2
10:58:12 loop on L started: 49 lines after 5 s (host side)
10:58:32 L's VM unit CPU over 20 s with the loop: .330 cores; loop file 143 lines
11:03:39 L-main-p02 matches [(asleep)]
11:04:09 L asleep: loop file 1578 lines, 30 s later 1578 (host side)
11:04:11 wake L: session run-13a9fq9t8e needs-attention; after wake: Waiting
11:04:47 loop check in the VM: end: next 1728; 1727 lines, 0 out of place, last 1727; duplicates 0
11:04:47 loop check host side: 1727 lines, 0 out of place; duplicates 0
```

## The mock agent from the home, 20 launches on main

`cloudfield session demo --agent claude --mode enhanced` (the agent is
`$HOME/.local/bin/acp-mock`), wait for the turn to end, `cloudfield logs`,
close; 20 times (`homework-main/launches.txt`):

```
A1 run-9yfn76h924 4.2607s Waiting claude pong=1
...
A20 run-3jz8tse79r 4.9951s Waiting claude pong=1
mock agent launches: 20 of 20 answered pong      (launch to turn end: median 4.46 s, 4.11-5.00)
```

## Step 2: update to the branch merged with main

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 update feat/home-kept-results
11:05:03 branch feat/home-kept-results at f01d90a0d... merged onto main 85ed6cddd...: 2b837d232... tree d0143498...
11:05:08 server stopped; database copied (/var/lib/aether/verify/db-main/)
11:05:08 client binary differs from main's; replaced
branch-first-start start client_answers=0.24s recovery_done=0.15s recovery_took=44ms
branch-restart-1 restart client_answers=0.24s recovery_done=0.18s recovery_took=55ms
branch-restart-2 restart client_answers=0.26s recovery_done=0.15s recovery_took=40ms
branch-restart-3 restart client_answers=0.27s recovery_done=0.20s recovery_took=61ms
```

No migration line, schema 127, `.schema runs` identical to the baseline's.

## Step 3: sessions as they were, new launch, sleep, wake, close

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 drive branch-drive
11:06:47 W working: ticks.log [tick 4524 ...] 5 s later [tick 4529 ...]
11:06:49 wake S: needs-attention; S after wake: Waiting; ssh: awake
11:06:53 reopen C1: session run-1cjdvm4x2j running; after reopen: Working; closed again
11:07:07 launched N run-4bk2hsxm0w; turn ended: Waiting
11:12:54 N (asleep) after 340s; wake: Waiting; ssh: awake; closed
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(nothing)
```

## File workload on the branch (session H-branch, same script)

```
workload 1: create-2000 29.847 append-10000 115.889 rename-1000 18.251 git-init-commit 113.754 read-checksum 15.618
workload 2: create-2000 29.946 append-10000 116.566 rename-1000 19.410 git-init-commit 109.344 read-checksum 13.883
workload 3: create-2000 27.393 append-10000 109.755 rename-1000 17.446 git-init-commit 107.591 read-checksum 14.456
check files=2001 big_lines=10000 g=1000 f=1000 sum=a8a302ff8449f801 clean=0      (every run)
before: MemoryCurrent 748105728   vm-monitor RSS 54500 KiB
after:  MemoryCurrent 632680448   vm-monitor RSS 48180 KiB
exec of a script in the home: 20 of 20 started and answered
```

## The write loop across a sleep, on the branch

The first branch attempt started the loop with `setsid nohup bash ... &`
as on main, and nothing ran (0 lines). `scripts/probe-detach.sh` showed the
same on W, a VM launched on main whose helper and monitor are main's: a
loop started with `setsid nohup ... &` or `nohup ... &` was gone after the
ssh exec ended, one started with `setsid -f` kept running (the exec ends
with `dev-exec: owned descendants did not exit after SIGKILL`, exit 255, on
both VMs). On main that race had gone the other way four times. The branch
runs below start the same loop with `setsid -f`.

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 sleeptest branch          # 10 ms
11:33:15 loop on L started: 478 lines after 5 s (host side)
11:33:35 L's VM unit CPU over 20 s with the loop: 1.696 cores; loop file 1408 lines
TIMEOUT: not asleep in 900 s (as on main)
11:49:48 loop check in the VM: end: next 47100; 47099 lines, 0 out of place, last 47099; duplicates 0
$ sh scripts/unit.sh /tmp/mm/verify/1524 sleeptest branch-p02 0.2  # 200 ms
11:52:05 loop on L started: 49 lines after 5 s (host side)
11:52:25 L's VM unit CPU over 20 s with the loop: .352 cores; loop file 143 lines
11:57:27 L-branch-p02 matches [(asleep)] after 300s
11:57:57 L asleep: loop file 1533 lines, 30 s later 1533 (host side)
11:57:59 wake L: session run-39fp6ms3f9 needs-attention; after wake: Waiting
11:58:36 loop check in the VM: end: next 1680; 1679 lines, 0 out of place, last 1679; duplicates 0
11:58:36 loop check host side: 1679 lines, 0 out of place; duplicates 0
```

## The mock agent from the home, 20 launches on the branch

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 launches branch
A20 run-wnktnz3yzh 4.2866s Waiting claude pong=1
mock agent launches: 20 of 20 answered pong      (launch to turn end: median 4.07 s, 3.91-4.44)
```

## The KVM-tagged test, three times on the branch build

```
$ go test -c -tags kvm -o helper.test ./internal/guest/helper     # source at 2b837d232
$ sudo ./helper.test -test.run TestKVMStartExecsAProgramFromASlowHome -test.v -test.count=1   # x3
run 1 exit=0: --- PASS: TestKVMStartExecsAProgramFromASlowHome (0.72s) PASS
run 2 exit=0: --- PASS: TestKVMStartExecsAProgramFromASlowHome (0.72s) PASS
run 3 exit=0: --- PASS: TestKVMStartExecsAProgramFromASlowHome (0.72s) PASS
```

## Journal, second view

WARN and ERROR lines, main from the baseline to the update
(`raw/main-warnings-baseline-to-update.log`) and the branch from the update
to the restore (`raw/branch-warnings-since-update.log`), counted by kind:

```
main:   36 WARN vm runtime: build the browser's disk image=aether/browser:test ...
         4 WARN sshd: stop ssh execution; will retry ... / 4 ERROR sshd: ssh execution left running ...   (the 4 detached loops)
branch: 30 WARN vm runtime: build the browser's disk image=aether/browser:test ...
         4 WARN sshd: stop ssh execution; will retry ... / 4 ERROR sshd: ssh execution left running ...   (W's and L's probe, the 2 loops)
```

One pair per detached loop on either build (`error="runtime: managed
execution unavailable: command exit record unavailable: ..."`); no other
kind of line.

## Step 5: restore

```
$ sh scripts/unit.sh /tmp/mm/verify/1524 restore
11:59:16 database copy and main binaries restored; source at 85ed6cddd...
restore-start start client_answers=0.37s recovery_done=0.20s recovery_took=0s
11:59:27 active: active
$ sh h.sh -u scripts/after-restore-check.sh <restore epoch>
W ticks.log: tick 5400 ...        (W's task, 5400 ticks, had ended on its own)
N (run-4bk2hsxm0w) in restored database: 0; N leftovers: (none)
warnings since restore: the aether/browser:test WARN only
session run-2whh4v265z abandoned / session run-nw3g0hy8ch abandoned
active
```

## Attempts that did not count

- `raw/attempt1/`: the first workload on main ran with the 10 ms loop (then
  calling `/usr/bin/sleep` per line) in another VM at the same time; that
  VM used about 1.7 cores and the workload took twice as long (create 61 s,
  append 228 s). Stopped; the workload was run again alone.
- `homework-main`'s own sleep part: a stop file left by attempt 1 ended the
  loop at 99 lines; superseded by `sleeptest-main`.
- `sleeptest-main-p02` first run (`aborted.txt`): the step had not put the
  new `loop.sh` into the home; run again.
- `sleeptest-branch-aborted/`: the `setsid nohup ... &` start above.
