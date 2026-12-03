# #1590 proof on the machine "primary" (<primary>): transcript

Every block is a command run on <primary> through scripts2/h.sh or a transient unit started by scripts2/unit.sh (REMOTE=remote-mm.sh), with its trimmed output. Full outputs: raw/. Scripts: raw/scripts/.

## 0. What is on the machine before (read only)
```
machine <primary> at 17:07:11.610949015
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
System time     : 0.000036815 seconds fast of NTP time
Last offset     : +0.000055568 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1580*' 'cfverify*' 'aether-host*' 'aether.slice' --all --no-legend
  aether.slice loaded active active Aether session containers
$ nft list tables
table ip security
table ip filter
table ip nat
table ip6 nat
table ip6 filter
table ip raw
table inet aether_vm
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze cgroup.events
0
populated 0
frozen 0
$ systemctl list-unit-files aether-host*
$ ls -l /usr/lib/systemd/system-sleep/
total 12
-rwxr-xr-x 1 root root  92 Oct  6  2022 hdparm
-rwxr-xr-x 1 root root 227 Jan  9  2024 sysstat.sleep
-rwxr-xr-x 1 root root 219 Feb 12  2024 unattended-upgrades
$ systemctl list-timers --all aether-host*
aethervm links: 0
```

## 1. Rebuild origin/main 27ccd4be6 and install it; database copied before (db-1590-oldmain) and after its first start (db-1590-main)
`unit.sh raw/mb mainbuild 27ccd4be60120a1ad58bd3de75f70e238f25d3b3`

```
2026-12-03T17:08:17+00:00 built main 27ccd4be60120a1ad58bd3de75f70e238f25d3b3; schema before: 128; host_ops rows 0
2026-12-03T17:08:17+00:00 server stopped; database (old main 893487673283de1469e7d11b1c3887abb94ab981) copied to /var/lib/aether/verify/db-1590-oldmain
2026-12-03T17:10:28+00:00 schema after: 128; hosts rows 0; host_ops rows 0
2026-12-03T17:10:28+00:00 server stopped; database (new main) copied to /var/lib/aether/verify/db-1590-main: total 1432 -rw------- 1 root root 1462272 Dec  3 17:10 aether.db 
2026-12-03T17:10:29+00:00 main 27ccd4be60120a1ad58bd3de75f70e238f25d3b3 installed, binaries saved to /var/lib/aether/verify/main-bin; active: active
2026-12-03T17:10:29+00:00 MAINBUILD-DONE
```

## 2. Baseline on main: W working, S asleep, C1 and C2 closed (C2 reopened and closed), a launch/sleep/wake/close (N), three timed restarts
`unit.sh raw/one baseline`

```
2026-12-03T17:10:44+00:00 main build: commit 27ccd4be60120a1ad58bd3de75f70e238f25d3b3, binaries saved to /var/lib/aether/verify/main-bin
2026-12-03T17:10:46+00:00 launched W run-za6z4jvv8y agent=fake mode=standard task=ticks 14400
2026-12-03T17:10:48+00:00 launched S run-p99z72a8j8 agent=claude mode=enhanced task=demo
2026-12-03T17:10:50+00:00 launched C1 run-ta0pj3ng2s agent=claude mode=enhanced task=demo
2026-12-03T17:10:53+00:00 launched C2 run-sc1ngy20p4 agent=claude mode=enhanced task=demo
2026-12-03T17:10:53+00:00 W matches [Working] after 0s: run-za6z4jvv8y Working fake standard admin admin ticks 14400 ticks 14400
2026-12-03T17:10:55+00:00 closed C1: session run-ta0pj3ng2s abandoned
2026-12-03T17:11:00+00:00 closed C2: session run-sc1ngy20p4 abandoned
2026-12-03T17:11:00+00:00 C1 matches [Closed] after 0s: run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:11:00+00:00 C2 matches [Closed] after 0s: run-sc1ngy20p4 Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:11:03+00:00 reopen C2 on main: session run-sc1ngy20p4 running 
2026-12-03T17:11:13+00:00 C2 after reopen: run-sc1ngy20p4 Working claude enhanced admin admin Reply with exactly the word p
2026-12-03T17:11:14+00:00 C2 matches [Closed] after 0s: run-sc1ngy20p4 Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T17:16:50+00:00 S matches [(asleep)] after 0s: run-p99z72a8j8 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:16:51+00:00 snapshot before-restarts
2026-12-03T17:17:51+00:00 W matches [Working] after 0s: run-za6z4jvv8y Working fake standard admin admin ticks 14400 ticks 14400
2026-12-03T17:17:51+00:00 S matches [(asleep)] after 0s: run-p99z72a8j8 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:17:52+00:00 snapshot after-restarts
2026-12-03T17:17:52+00:00 BASELINE-DONE
```

The main drive (N on main):
```
2026-12-03T17:11:15+00:00 launched N run-dxx044c8n4 agent=claude mode=enhanced task=demo
2026-12-03T17:11:20+00:00 N turn ended: run-dxx044c8n4 Waiting claude enhanced admin admin demo demo
2026-12-03T17:16:47+00:00 N matches [(asleep)] after 325s: run-dxx044c8n4 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:16:48+00:00 wake N: session run-dxx044c8n4 needs-attention 
2026-12-03T17:16:49+00:00 N after wake (0s): run-dxx044c8n4 Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T17:16:49+00:00 N matches [Closed] after 0s: run-dxx044c8n4 Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T17:16:50+00:00 snapshot after-drive
2026-12-03T17:16:50+00:00 DRIVE-DONE
```

Main's restarts:
```
main-restart-1 restart client_answers=0.23s recovery_done=0.17s recovery_took=46ms
main-restart-2 restart client_answers=0.20s recovery_done=0.13s recovery_took=25ms
main-restart-3 restart client_answers=0.20s recovery_done=0.13s recovery_took=25ms
```

Main's database, journal, binary and data-directory checks (`unit.sh raw/one extra main baseline`):
```
$ sqlite3 -readonly aether.db 'select max(version) from schema_migrations'
128
$ sqlite3 -readonly aether.db 'select count(*) from hosts / host_ops'
0
0
$ journalctl -u aether-server --since <baseline start> | grep -c -i -E 'hostvm|hostfreeze|admit|reservation|freeze|fence'
0
$ journalctl -u aether-server --since <baseline start> | wc -l
59
$ go tool nm /usr/local/bin/aether-server | grep -c -E 'internal/hostvm|internal/hostfreeze'
0
$ find /var/lib/aether (build, verify, spike* left out) -newer <baseline start> -iname '*host*' -o -iname '*admit*' -o -iname '*reserv*' -o -iname '*freeze*' -o -iname '*fence*'
(end of list)
$ sha256sum /usr/local/bin/aether-server
8092b3a23c1a88b0c56ed7e47ca274cd647272b0bb91b67a7ce2350454bfa8cf  /usr/local/bin/aether-server
```

## 3. Update to feat/host-admit ca5c9fe2a merged with main 27ccd4be6 (local branch verify-1590, never pushed)
`unit.sh raw/one update feat/host-admit verify-1590`

```
2026-12-03T17:18:41+00:00 branch feat/host-admit at ca5c9fe2a636698b8005d5544c1c03698f83a2a5 merged with main 27ccd4be60120a1ad58bd3de75f70e238f25d3b3 in local branch verify-1590 (never pushed): 5fe16467eb66f9be6fbe33d31
2026-12-03T17:18:45+00:00 snapshot before-update
2026-12-03T17:18:45+00:00 server stopped; database copied: total 1472 -rw------- 1 root root 1503232 Dec  3 17:18 aether.db 
2026-12-03T17:18:45+00:00 client binary differs from main's; replaced
2026-12-03T17:20:06+00:00 snapshot after-update
2026-12-03T17:20:06+00:00 UPDATE-DONE
```

```
 internal/hostvm/admit.go       | 129 ++++++++++++++++++++++
 internal/hostvm/admit_test.go  | 237 +++++++++++++++++++++++++++++++++++++++++
 internal/hostvm/hostvm.go      |  37 +++++--
 internal/hostvm/hostvm_test.go |  38 +++++--
 4 files changed, 421 insertions(+), 20 deletions(-)
```

Migration lines in the journal since the update (grep -i migrat):
```
(0 lines)
```

Branch start and restarts:
```
verify-1590-first-start start client_answers=0.18s recovery_done=0.12s recovery_took=25ms
verify-1590-restart-1 restart client_answers=0.19s recovery_done=0.14s recovery_took=31ms
verify-1590-restart-2 restart client_answers=0.25s recovery_done=0.16s recovery_took=36ms
verify-1590-restart-3 restart client_answers=0.20s recovery_done=0.15s recovery_took=45ms
```

## 4. Drive on the branch: W still working, S wakes, C1 reopens and closes, a new N launches, sleeps, wakes, closes
`unit.sh raw/one drive branch-drive`

```
2026-12-03T17:20:16+00:00 snapshot before-drive
2026-12-03T17:20:21+00:00 W working: run-za6z4jvv8y Working fake standard adm; ticks.log last line then [tick 558 1796318415.979158019] 5 s later [tick 563 1796318421.086526276]
2026-12-03T17:20:21+00:00 S matches [(asleep)] after 0s: run-p99z72a8j8 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:20:23+00:00 wake S: session run-p99z72a8j8 needs-attention 
2026-12-03T17:20:23+00:00 S after wake: run-p99z72a8j8 Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T17:20:23+00:00 C1 matches [Closed] after 0s: run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:20:26+00:00 reopen C1: session run-ta0pj3ng2s running 
2026-12-03T17:20:36+00:00 C1 after reopen: run-ta0pj3ng2s Working claude enhanced admin admin demo demo
2026-12-03T17:20:37+00:00 C1 matches [Closed] after 0s: run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:20:39+00:00 launched N run-86wcp40e4h agent=claude mode=enhanced task=demo
2026-12-03T17:20:44+00:00 N turn ended: run-86wcp40e4h Waiting claude enhanced admin admin demo demo
2026-12-03T17:26:01+00:00 N matches [(asleep)] after 315s: run-86wcp40e4h Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:26:02+00:00 wake N: session run-86wcp40e4h needs-attention 
2026-12-03T17:26:02+00:00 N after wake (0s): run-86wcp40e4h Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T17:26:03+00:00 N matches [Closed] after 0s: run-86wcp40e4h Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T17:26:04+00:00 snapshot after-drive
2026-12-03T17:26:04+00:00 DRIVE-DONE
```

Branch WARN/ERROR kinds since the update (normalised):
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

Main WARN/ERROR kinds in the baseline (normalised):
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

Branch's database, journal, binary and data-directory checks (`unit.sh raw/one extra branch update`):
```
$ sqlite3 -readonly aether.db 'select max(version) from schema_migrations'
128
$ sqlite3 -readonly aether.db 'select count(*) from hosts / host_ops'
0
0
$ journalctl -u aether-server --since <update start> | grep -c -i -E 'hostvm|hostfreeze|admit|reservation|freeze|fence'
0
$ journalctl -u aether-server --since <update start> | wc -l
59
$ go tool nm /usr/local/bin/aether-server | grep -c -E 'internal/hostvm|internal/hostfreeze'
0
$ find /var/lib/aether (build, verify, spike* left out) -newer <update start> -iname '*host*' -o -iname '*admit*' -o -iname '*reserv*' -o -iname '*freeze*' -o -iname '*fence*'
(end of list)
$ sha256sum /usr/local/bin/aether-server
6ce7b714272107551971accdfc9dcdd520ddb6ada6353c469adec36dce0657e0  /usr/local/bin/aether-server
```

The data directory's paths, normalised (run ids, long hex and numbers masked), before the update and after the branch's drive:
```
$ diff before-verify-1590.txt after-branch-drive.txt   (normalised path lists of /var/lib/aether; build, verify, spike* left out)
77a78
> /var/lib/aether/checkouts/run-<id>.diffsnap/refs/heads/cloudfield/run-demo-86wcp40e4h
209a211
> /var/lib/aether/repos/ws-pk7q5e1tss.git/logs/refs/heads/cloudfield/run-demo-86wcp40e4h
307a310,311
> /var/lib/aether/repos/ws-pk7q5e1tss.git/objects/4d
> /var/lib/aether/repos/ws-pk7q5e1tss.git/objects/4d/<hex>
423a428
> /var/lib/aether/repos/ws-pk7q5e1tss.git/refs/heads/cloudfield/run-demo-86wcp40e4h
$ diff main-after-baseline.txt before-verify-1590.txt
(no difference)
$ diff before-verify-1580.txt after-branch-drive-1580.txt
```

## 5. The package tests on the machine, three times
`unit.sh raw/one tests 1590`: `go test -count=1 -race -v ./internal/hostvm/...` in /var/lib/aether/build/cloudfield at verify-1590, CGO_ENABLED=1

```
2026-12-03T17:26:16+00:00 tests at 5fe16467eb66f9be6fbe33d317f36359a89d909e (verify-1590)
2026-12-03T17:26:33+00:00 run 1 [./internal/hostvm/...] exit 0 in 17.512s; 20 PASS lines so far, 0 FAIL
2026-12-03T17:26:37+00:00 run 2 [./internal/hostvm/...] exit 0 in 3.8176s; 20 PASS lines so far, 0 FAIL
2026-12-03T17:26:41+00:00 run 3 [./internal/hostvm/...] exit 0 in 3.7712s; 20 PASS lines so far, 0 FAIL
2026-12-03T17:26:41+00:00 TESTS-DONE
```

Run 1, result lines (runs 2 and 3 in raw/one/raw/out/tests-1590/):
```
--- PASS: TestAdmitHoldsRoomUntilTheBootEnds (0.00s)
--- PASS: TestSpendTakesOnlyAFreshReservationOfItsOwnRun (0.00s)
--- PASS: TestReservationsNobodyFinishesExpire (0.00s)
--- PASS: TestACreateHoldsItsRoomForAsLongAsItRuns (0.00s)
--- PASS: TestReleaseGivesBackARunsUnspentRoomToo (0.00s)
--- PASS: TestAdmitMeasuresUnderItsLock (0.00s)
--- PASS: TestAdmitRefusesAMachineItCannotMeasureOrWithNoDisk (0.00s)
--- PASS: TestACreateWithoutAReservationIsRefused (0.07s)
--- PASS: TestACreateForASessionWithAVMKeepsItsRoom (0.10s)
--- PASS: TestTheServiceGivesRoomBackWhenAStartEnds (0.46s)
--- PASS: TestCreateBootAndListCarryTheSecretsOnlyInTheList (0.06s)
--- PASS: TestARepeatIsAnsweredFromTheJournalAfterARestart (0.05s)
--- PASS: TestDestroyAndEndDropTheEgressList (0.11s)
--- PASS: TestCallsTheHostCannotServeAreRefusedBeforeTheEngine (0.10s)
--- PASS: TestHoldsAndTheGroupWaitForTheirOwner (0.11s)
--- PASS: TestAStopInAFrozenGroupIsRefused (0.06s)
--- PASS: TestARefusedNewerCreateLeavesTheVMItsGenerationAndList (0.07s)
--- PASS: TestAMalformedEnvironmentEntryIsNotRepeated (0.03s)
--- PASS: TestAnEngineCallHasADeadline (0.06s)
--- PASS: TestAHalfMadeVMListsByTheCreateThatMadeIt (0.08s)
ok  	github.com/3xDevOps/cloudfield/internal/hostvm	2.388s
```

## 6. Restore
P then went on to the #1580 build (/tmp/mm/verify/1580). The restore to main 27ccd4be6 with db-1590-main ran at the end of that proof:

```
2026-12-03T17:51:30+00:00 database copy and main binaries restored; source at 27ccd4be60120a1ad58bd3de75f70e238f25d3b3
2026-12-03T17:53:52+00:00 snapshot after-restore
2026-12-03T17:53:52+00:00 active: active
2026-12-03T17:53:52+00:00 RESTORE-DONE
```

```
cloud-hypervisor: 0
2026/12/03 17:51:30 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
31
27ccd4be60120a1ad58bd3de75f70e238f25d3b3
  verify-1580
  verify-1590
active
active
active
memory   30.0 GiB available of 31.3 GiB; the server keeps 3.1 GiB, and a launch needs at least 0.5 GiB above that
         (more while other starts have yet to take theirs; the wake of a VM saved to disk needs what it saved)
stall    the running aether-server unit's cgroup over 60s, which refuses launches: 0.0%, limit 10%
```

