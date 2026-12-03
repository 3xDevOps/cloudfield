# #1579 proof on the machine "primary": transcript

Every block below is a command run on <primary> (through scripts2/h.sh or a transient unit started by scripts2/unit.sh) and its trimmed output. Full outputs are in raw/.

## 0. What is on the machine before (read only)
```
machine <primary> at 16:36:47.560425404
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
inactive active inactive inactive active active 
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ ls /usr/local/bin
aether
aether-server
cloud-hypervisor
cloudfield
cloudfield-server
$ ls /var/lib | grep -E 'aether|cf-'
aether
$ ls /etc/systemd/system | grep -E 'aether|cf'
aether-server.service
aether.slice
$ timedatectl show -p NTPSynchronized
NTPSynchronized=yes
System time     : 0.000011761 seconds slow of NTP time
Last offset     : -0.000018588 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1579*' 'cfverify*' --all --no-legend
```

## 1. Rebuild main 893487673 and install it; database copied before (db-1579-oldmain) and after its start (db-1579-main)
`unit.sh raw/mb mainbuild 893487673283de1469e7d11b1c3887abb94ab981` (remote-1579.sh mainbuild)

```
2026-12-03T16:36:59+00:00 built main 893487673283de1469e7d11b1c3887abb94ab981; schema before: 128; host_ops rows 0
2026-12-03T16:37:00+00:00 server stopped; database (old main a4cce67a340dfefff739529590814d3472157bb4) copied to /var/lib/aether/verify/db-1579-oldmain
2026-12-03T16:39:11+00:00 schema after: 128; hosts rows 0; host_ops rows 0
2026-12-03T16:39:11+00:00 server stopped; database (new main) copied to /var/lib/aether/verify/db-1579-main: total 1432 -rw------- 1 root root 1462272 Dec  3 16:39 aether.db 
2026-12-03T16:39:12+00:00 main 893487673283de1469e7d11b1c3887abb94ab981 installed, binaries saved to /var/lib/aether/verify/main-bin; active: active
2026-12-03T16:39:12+00:00 MAINBUILD-DONE
```

## 2. Baseline on main: W working, S asleep, C1 and C2 closed, a launch/sleep/wake/close (N), three timed restarts
`unit.sh raw/one baseline`

```
2026-12-03T16:39:18+00:00 main build: commit 893487673283de1469e7d11b1c3887abb94ab981, binaries saved to /var/lib/aether/verify/main-bin
2026-12-03T16:39:21+00:00 launched W run-msg7ph7r88 agent=fake mode=standard task=ticks 5400
2026-12-03T16:39:22+00:00 launched S run-d0g7wg78ga agent=claude mode=enhanced task=demo
2026-12-03T16:39:25+00:00 launched C1  agent=claude mode=enhanced task=demo
2026-12-03T16:39:26+00:00 launched C2 run-3xnh81xmkr agent=claude mode=enhanced task=demo
2026-12-03T16:39:26+00:00 W matches [Working] after 0s: run-msg7ph7r88 Working fake standard admin admin ticks 5400 ticks 5400
2026-12-03T16:39:26+00:00 closed C1: usage: cloudfield close <session-id> --outcome merged|abandoned [--force]
2026-12-03T16:39:32+00:00 closed C2: session run-3xnh81xmkr abandoned
2026-12-03T16:40:32+00:00 TIMEOUT C1 did not match [Closed] in 60s: 
2026-12-03T16:40:32+00:00 C2 matches [Closed] after 0s: run-3xnh81xmkr Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:40:35+00:00 reopen C2 on main: session run-3xnh81xmkr running 
2026-12-03T16:40:45+00:00 C2 after reopen: run-3xnh81xmkr Working claude enhanced admin admin Reply with exactly the word p
2026-12-03T16:40:45+00:00 C2 matches [Closed] after 0s: run-3xnh81xmkr Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:46:32+00:00 S matches [(asleep)] after 0s: run-d0g7wg78ga Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T16:46:32+00:00 snapshot before-restarts
2026-12-03T16:47:33+00:00 W matches [Working] after 0s: run-msg7ph7r88 Working fake standard admin admin ticks 5400 ticks 5400
2026-12-03T16:47:33+00:00 S matches [(asleep)] after 0s: run-d0g7wg78ga Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T16:47:34+00:00 snapshot after-restarts
2026-12-03T16:47:34+00:00 BASELINE-DONE
2026-12-03T16:48:10+00:00 C1 run-q2ckp233sa failed to boot on main (interrupted system call mounting the home); replacement C1 launched by hand: run-p6awtm7v34 [session run-p6awtm7v34 running]
2026-12-03T16:48:16+00:00 close C1: session run-p6awtm7v34 abandoned 
2026-12-03T16:48:21+00:00 C1 now: run-p6awtm7v34 Closed (asleep) claude enhanced admin admin Reply with exactly th
```

C1's launch failed to boot (the known EINTR flake on this machine); the launch output:
```
session run-msg7ph7r88 running
session run-d0g7wg78ga running
cloudfield: rpc error -32603: session run-q2ckp233sa failed: provisioning: start container: runtime: the host could not start the container now: vm runtime: VM run-q2ckp233sa failed to boot: mount volumes: mount home 0 at /root: interrupted system call
session run-3xnh81xmkr running
session run-p6awtm7v34 running
```

The main drive (N on main):
```
2026-12-03T16:40:47+00:00 launched N run-7fk8c4w2cc agent=claude mode=enhanced task=demo
2026-12-03T16:40:52+00:00 N turn ended: run-7fk8c4w2cc Waiting claude enhanced admin admin demo demo
2026-12-03T16:46:29+00:00 N matches [(asleep)] after 335s: run-7fk8c4w2cc Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T16:46:30+00:00 wake N: session run-7fk8c4w2cc needs-attention 
2026-12-03T16:46:30+00:00 N after wake (0s): run-7fk8c4w2cc Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T16:46:31+00:00 N matches [Closed] after 0s: run-7fk8c4w2cc Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:46:32+00:00 snapshot after-drive
2026-12-03T16:46:32+00:00 DRIVE-DONE
```

C1 replaced by hand on main (replace-c1.sh), after the restarts:
```
2026-12-03T16:48:10+00:00 C1 run-q2ckp233sa failed to boot on main (interrupted system call mounting the home); replacement C1 launched by hand: run-p6awtm7v34 [session run-p6awtm7v34 running]
2026-12-03T16:48:16+00:00 close C1: session run-p6awtm7v34 abandoned 
2026-12-03T16:48:21+00:00 C1 now: run-p6awtm7v34 Closed (asleep) claude enhanced admin admin Reply with exactly th
```

Main's restarts:
```
main-restart-1 restart client_answers=0.22s recovery_done=0.16s recovery_took=32ms
main-restart-2 restart client_answers=0.27s recovery_done=0.15s recovery_took=35ms
main-restart-3 restart client_answers=0.22s recovery_done=0.15s recovery_took=28ms
```

Main's database and journal checks (extra main):
```
$ sqlite3 -readonly aether.db 'select max(version) from schema_migrations'
128
$ sqlite3 -readonly aether.db 'select count(*) from host_ops'
0
$ sqlite3 -readonly aether.db 'select count(*) from hosts'
0
$ journalctl -u aether-server --since <baseline start> | grep -c -i -E 'hostcall|prune|host_ops|host call'
0
$ journalctl -u aether-server --since <baseline start> | wc -l
61
$ go tool nm /usr/local/bin/aether-server | grep -c -E 'internal/hostcall'
0
$ go tool nm /usr/local/bin/aether-server | grep -E 'PruneHostOps|hostcall\.\(\*Caller\)'
(none)
$ sha256sum /usr/local/bin/aether-server
d75da9df6e7f794de4a86a3d6c07a401121c6c9b00d95ae5cde368a3358819fb  /usr/local/bin/aether-server
```

## 3. Update to feat/host-caller f03645cda merged with main 893487673 (local branch verify-1579, never pushed)
`unit.sh raw/one update feat/host-caller`

```
2026-12-03T16:48:42+00:00 branch feat/host-caller at f03645cdaa8a3bba45b3c9548fe1ff8eee63a93b merged with main 893487673283de1469e7d11b1c3887abb94ab981 in local branch verify-1579 (never pushed): 5d7782562ca48ee179afda68581b98086e71536d
2026-12-03T16:48:55+00:00 snapshot before-update
2026-12-03T16:48:55+00:00 server stopped; database copied: total 1480 -rw------- 1 root root 1511424 Dec  3 16:48 aether.db 
2026-12-03T16:48:55+00:00 client binary differs from main's; replaced
2026-12-03T16:50:17+00:00 snapshot after-update
2026-12-03T16:50:17+00:00 UPDATE-DONE
```

```
 internal/hostcall/caller.go           | 213 ++++++++++++++++++++
 internal/hostcall/caller_test.go      | 368 ++++++++++++++++++++++++++++++++++
 internal/hostcall/closed_link_test.go | 119 +++++++++++
 internal/hostcall/runner.go           |  91 ++++++++-
 internal/hostcall/runner_test.go      | 106 ++++++++++
 internal/store/host_ops.go            |  24 +++
 internal/store/host_ops_test.go       |  56 ++++++
 7 files changed, 972 insertions(+), 5 deletions(-)
```

Migration lines in the journal since the update (grep -i migrat):
```
(0 lines)
```

Branch start and restarts:
```
branch-first-start start client_answers=0.19s recovery_done=0.12s recovery_took=24ms
branch-restart-1 restart client_answers=0.22s recovery_done=0.14s recovery_took=27ms
branch-restart-2 restart client_answers=0.22s recovery_done=0.16s recovery_took=31ms
branch-restart-3 restart client_answers=0.20s recovery_done=0.15s recovery_took=29ms
```

Session list after the update (this proof's sessions):
```
ID              STATUS            AGENT   MODE        MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE           
run-msg7ph7r88  Working           fake    standard    admin   admin                           ticks 5400      
run-d0g7wg78ga  Waiting (asleep)  claude  enhanced    admin   admin                           Reply with exact
run-3xnh81xmkr  Closed (asleep)   claude  enhanced    admin   admin                           Reply with exact
run-p6awtm7v34  Closed (asleep)   claude  enhanced    admin   admin                           Reply with exact
```

## 4. Drive on the branch: W still working, S wakes, C1 reopens and closes, new N launches, sleeps, wakes, closes
`unit.sh raw/one drive branch-drive`

```
2026-12-03T16:50:32+00:00 snapshot before-drive
2026-12-03T16:50:38+00:00 W working: run-msg7ph7r88 Working fake standard adm; ticks.log last line then [tick 658 1796316632.269770052] 5 s later [tick 663 1796316637.363044030]
2026-12-03T16:50:38+00:00 S matches [(asleep)] after 0s: run-d0g7wg78ga Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T16:50:39+00:00 wake S: session run-d0g7wg78ga needs-attention 
2026-12-03T16:50:40+00:00 S after wake: run-d0g7wg78ga Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T16:50:40+00:00 C1 matches [Closed] after 0s: run-p6awtm7v34 Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:50:43+00:00 reopen C1: session run-p6awtm7v34 running 
2026-12-03T16:50:53+00:00 C1 after reopen: run-p6awtm7v34 Working claude enhanced admin admin Reply with exactly the word p
2026-12-03T16:50:53+00:00 C1 matches [Closed] after 0s: run-p6awtm7v34 Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:50:55+00:00 launched N run-emmtppds0n agent=claude mode=enhanced task=demo
2026-12-03T16:51:00+00:00 N turn ended: run-emmtppds0n Waiting claude enhanced admin admin demo demo
2026-12-03T16:56:42+00:00 N matches [(asleep)] after 340s: run-emmtppds0n Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T16:56:43+00:00 wake N: session run-emmtppds0n needs-attention 
2026-12-03T16:56:44+00:00 N after wake (0s): run-emmtppds0n Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T16:56:44+00:00 N matches [Closed] after 0s: run-emmtppds0n Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T16:56:45+00:00 snapshot after-drive
2026-12-03T16:56:45+00:00 DRIVE-DONE
```

Database after the drive (host tables):
```
schema_version 128
== host tables (v127, #1437): row counts
hosts 0
host_join_codes 0
host_workspaces 0
host_members 0
host_ops 0
== sqlite_master entries named host*
table|host_join_codes
table|host_members
table|host_ops
table|host_workspaces
table|hosts
index|idx_host_members_member
index|idx_host_ops_open
index|idx_host_ops_run
index|idx_host_workspaces_workspace
index|sqlite_autoindex_host_members_1
index|sqlite_autoindex_host_ops_1
index|sqlite_autoindex_host_workspaces_1
index|sqlite_autoindex_hosts_1
index|sqlite_autoindex_hosts_2
```

Branch WARN/ERROR kinds since the update (normalised):
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

Main WARN/ERROR kinds in the baseline (normalised):
```
ERROR scheduler: provisioning failed run=run-<id> error="start container: runtime: the host could not start the container now: vm runtime: VM run-<id> failed to boot: mount volumes: mount home 0 at /root: interrupted system call"
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

Branch's database, journal and binary checks (extra branch):
```
$ sqlite3 -readonly aether.db 'select max(version) from schema_migrations'
128
$ sqlite3 -readonly aether.db 'select count(*) from host_ops'
0
$ sqlite3 -readonly aether.db 'select count(*) from hosts'
0
$ journalctl -u aether-server --since <baseline start> | grep -c -i -E 'hostcall|prune|host_ops|host call'
0
$ journalctl -u aether-server --since <baseline start> | wc -l
120
$ go tool nm /usr/local/bin/aether-server | grep -c -E 'internal/hostcall'
0
$ go tool nm /usr/local/bin/aether-server | grep -E 'PruneHostOps|hostcall\.\(\*Caller\)'
  dc2f80 T github.com/3xDevOps/cloudfield/internal/store.(*DB).PruneHostOps
$ sha256sum /usr/local/bin/aether-server
7105dbce659557a01693a2dada3cf7ede17080fdf59b569c7c26f84a6e264a5e  /usr/local/bin/aether-server
```

## 5. The package tests on the machine, three times (-race)
`unit.sh raw/one tests`, in /var/lib/aether/build/cloudfield at verify-1579

```
2026-12-03T16:57:17+00:00 tests at 5d7782562ca48ee179afda68581b98086e71536d (verify-1579)
2026-12-03T16:58:43+00:00 run 1 [./internal/hostcall/... -run .] exit 0 in 85.829s; 21 PASS lines so far, 0 FAIL
2026-12-03T16:59:02+00:00 run 1 [./internal/store/ -run '^(TestHostOp|TestPruneHostOps)'] exit 0 in 18.888s; 24 PASS lines so far, 0 FAIL
2026-12-03T16:59:54+00:00 run 2 [./internal/hostcall/... -run .] exit 0 in 51.915s; 21 PASS lines so far, 0 FAIL
2026-12-03T17:00:08+00:00 run 2 [./internal/store/ -run '^(TestHostOp|TestPruneHostOps)'] exit 0 in 14.838s; 24 PASS lines so far, 0 FAIL
2026-12-03T17:01:01+00:00 run 3 [./internal/hostcall/... -run .] exit 0 in 52.202s; 21 PASS lines so far, 0 FAIL
2026-12-03T17:01:15+00:00 run 3 [./internal/store/ -run '^(TestHostOp|TestPruneHostOps)'] exit 0 in 14.672s; 24 PASS lines so far, 0 FAIL
2026-12-03T17:01:15+00:00 TESTS-DONE
```

Run 1, result lines (runs 2 and 3 in raw/one/raw/out/tests/):
```
--- PASS: TestLastIsTheRunsLastCallAcrossARestart (0.06s)
--- PASS: TestRepeatOfAnUnseenCall (0.03s)
--- PASS: TestRepeatWaitsForARunningCall (0.05s)
--- PASS: TestEndCutsTheRunShort (0.10s)
--- PASS: TestCallsOfOneRunRunInOrder (0.10s)
--- PASS: TestRestartAnswersAnUnfinishedCallInterrupted (0.07s)
--- PASS: TestClosedRunnerRefuses (0.01s)
--- PASS: TestRestartKeepsADayAndEachRunsLast (0.09s)
--- PASS: TestJournalHoldsNoEnvironment (0.03s)
--- PASS: TestAfterAnInterruptedCall (0.00s)
--- PASS: TestPruneOnAServerWithNoHost (0.10s)
--- PASS: TestCallMustBeAfterTheRunsLast (0.06s)
--- PASS: TestCallOnAClosedLinkFails (48.90s)
--- PASS: TestCallRunsOnceAndRepeatsItsAnswer (0.03s)
--- PASS: TestUnansweredCallGoesAgainWhole (48.75s)
--- PASS: TestHostErrorTextIsCut (49.20s)
--- PASS: TestReusedRequestKeepsEachCallApart (49.15s)
--- PASS: TestResendAfterTheAnswerKeepsNothing (49.34s)
--- PASS: TestResendAfterRestartAsksByID (49.21s)
--- PASS: TestResendRefusedWhileOnItsWay (49.43s)
--- PASS: TestCallIsRecordedBeforeItLeaves (49.54s)
ok  	github.com/3xDevOps/cloudfield/internal/hostcall	50.616s
--- PASS: TestHostOpsMigrationFromV127 (12.86s)
--- PASS: TestPruneHostOps (12.94s)
--- PASS: TestHostOpRecordAndAnswer (12.95s)
ok  	github.com/3xDevOps/cloudfield/internal/store	13.976s
```

## 6. Restore main 893487673 with db-1579-main
`unit.sh raw/restore restore`

```
2026-12-03T17:01:40+00:00 database copy and main binaries restored; source at 893487673283de1469e7d11b1c3887abb94ab981
2026-12-03T17:04:02+00:00 snapshot after-restore
2026-12-03T17:04:02+00:00 active: active
2026-12-03T17:04:02+00:00 RESTORE-DONE
```

```
restore-start start client_answers=0.17s recovery_done=0.00s recovery_took=NOT-FOUND
```

```
schema_version 128
hosts 0
host_join_codes 0
host_workspaces 0
host_members 0
host_ops 0
```

```
d75da9df6e7f794de4a86a3d6c07a401121c6c9b00d95ae5cde368a3358819fb  /usr/local/bin/aether-server
c38f82a80e75c3fd79f6010d306f7132dcea9691c435d29ada1d8c5416200007  /usr/local/bin/aether
```

## 7. What is on the machine after
```
machine <primary> at 17:04:29.042931494
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
inactive active inactive inactive active active 
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ ls /usr/local/bin
aether
aether-server
cloud-hypervisor
cloudfield
cloudfield-server
$ ls /var/lib | grep -E 'aether|cf-'
aether
$ ls /etc/systemd/system | grep -E 'aether|cf'
aether-server.service
aether.slice
$ timedatectl show -p NTPSynchronized
NTPSynchronized=yes
System time     : 0.000015995 seconds fast of NTP time
Last offset     : +0.000011115 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1579*' 'cfverify*' --all --no-legend
```

