# #1580 proof on the machines "primary" (<primary>) and "host1" (<host>): transcript

Blocks marked P ran on <primary>, H on <host>, through scripts2/h.sh, hh.sh, transient units (scripts2/unit.sh with REMOTE=remote-mm.sh, systemd-run) and the scripts in raw/scripts/. Full outputs: raw/. The freeze timer's journal lines (four per push, every 2 s: Stopping, Deactivated, Stopped, Started) are left out below and kept in raw/.

## 0. Both machines before (read only)
H:
```
machine <host> at 17:07:10.617435426
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T17:06:00Z minute n=60 min_ms=0.59 p50_ms=0.81 p99_ms=1.48 max_ms=1.48 over_1s=0
2026-12-03T17:07:00Z minute n=60 min_ms=0.68 p50_ms=0.98 p99_ms=1.75 max_ms=1.75 over_1s=0
drop lines: 0
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ ls /usr/local/bin
cloud-hypervisor
linkmon.py
$ ls /var/lib | grep -E 'aether|cf-'
aether
$ ls /etc/systemd/system | grep -E 'aether|cf'
$ timedatectl show -p NTPSynchronized
NTPSynchronized=yes
System time     : 0.000000045 seconds fast of NTP time
Last offset     : -0.000001072 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1580*' 'cfverify*' 'aether-host*' 'aether.slice' --all --no-legend
  aether.slice loaded active active Slice /aether
$ nft list tables
table ip security
table ip filter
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

P: as in the #1590 transcript, section 0 (raw/survey-before-p.txt).

## 1. One machine: P on feat/host-freeze 04a6d2047 merged with main 27ccd4be6 (local branch verify-1580, never pushed)
P was on the #1590 build with the main baseline's sessions W (working), S (asleep), C1 and C2 (closed); main's baseline and restarts are in the #1590 transcript, sections 1 and 2.
`unit.sh raw/one update feat/host-freeze verify-1580`

```
2026-12-03T17:27:30+00:00 branch feat/host-freeze at 04a6d2047664a75037a4b2dbffab79739bf2186d merged with main 27ccd4be60120a1ad58bd3de75f70e238f25d3b3 in local branch verify-1580 (never pushed): 33267cfb3fbd0532da5990c1
2026-12-03T17:27:37+00:00 snapshot before-update
2026-12-03T17:27:37+00:00 server stopped; database copied: total 1492 -rw------- 1 root root 1523712 Dec  3 17:27 aether.db 
2026-12-03T17:27:37+00:00 client binary differs from main's; replaced
2026-12-03T17:29:04+00:00 snapshot after-update
2026-12-03T17:29:04+00:00 UPDATE-DONE
```

```
 cmd/aether-server/host.go                  |  13 +-
 cmd/aether-server/host_freeze.go           |  83 +++++
 cmd/aether-server/host_freeze_test.go      |  51 +++
 docs/machines.md                           |  54 ++-
 internal/hostfreeze/freeze.go              | 405 +++++++++++++++++++++
 internal/hostfreeze/freeze_test.go         | 563 +++++++++++++++++++++++++++++
 internal/hostfreeze/holds.go               | 131 +++++++
 internal/hostfreeze/holds_test.go          |  85 +++++
 internal/hostfreeze/link.go                | 152 ++++++++
 internal/hostfreeze/ops.go                 | 181 ++++++++++
 internal/hostfreeze/ops_test.go            | 175 +++++++++
 internal/hostfreeze/root_freeze_test.go    | 132 +++++++
 internal/hostlink/guard_test.go            | 120 ++++++
 internal/hostlink/link.go                  |  41 ++-
 internal/hostproto/hostpb/host.pb.go       |  21 +-
 internal/hostproto/hostpb/host.proto       |   3 +
 internal/serversetup/hostunit.go           | 103 +++++-
 internal/serversetup/hostunit_test.go      |  44 +++
 internal/serversetup/root_hostunit_test.go |  74 ++++
 19 files changed, 2415 insertions(+), 16 deletions(-)
```

Migration lines since the update: 0. Start and restarts:
```
verify-1580-first-start start client_answers=0.16s recovery_done=0.12s recovery_took=34ms
verify-1580-restart-1 restart client_answers=0.19s recovery_done=0.14s recovery_took=26ms
verify-1580-restart-2 restart client_answers=0.22s recovery_done=0.15s recovery_took=33ms
verify-1580-restart-3 restart client_answers=0.21s recovery_done=0.16s recovery_took=34ms
```

`unit.sh raw/one drive branch-drive-1580`

```
2026-12-03T17:29:08+00:00 snapshot before-drive
2026-12-03T17:29:13+00:00 W working: run-za6z4jvv8y Working fake standard adm; ticks.log last line then [tick 1078 1796318948.450874579] 5 s later [tick 1083 1796318953.569761854]
2026-12-03T17:29:13+00:00 S matches [(asleep)] after 0s: run-p99z72a8j8 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:29:15+00:00 wake S: session run-p99z72a8j8 needs-attention 
2026-12-03T17:29:15+00:00 S after wake: run-p99z72a8j8 Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T17:29:16+00:00 C1 matches [Closed] after 0s: run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:29:19+00:00 reopen C1: session run-ta0pj3ng2s running 
2026-12-03T17:29:29+00:00 C1 after reopen: run-ta0pj3ng2s Working claude enhanced admin admin demo demo
2026-12-03T17:29:29+00:00 C1 matches [Closed] after 0s: run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T17:29:31+00:00 launched N run-h90e2tkkep agent=claude mode=enhanced task=demo
2026-12-03T17:29:36+00:00 N turn ended: run-h90e2tkkep Waiting claude enhanced admin admin demo demo
2026-12-03T17:34:53+00:00 N matches [(asleep)] after 315s: run-h90e2tkkep Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T17:34:54+00:00 wake N: session run-h90e2tkkep needs-attention 
2026-12-03T17:34:54+00:00 N after wake (0s): run-h90e2tkkep Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T17:34:55+00:00 N matches [Closed] after 0s: run-h90e2tkkep Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T17:34:56+00:00 snapshot after-drive
2026-12-03T17:34:56+00:00 DRIVE-DONE
```

WARN/ERROR kinds since the update (normalised):
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

`unit.sh raw/one extra branch-1580 update`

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
62
$ find /var/lib/aether (build, verify, spike* left out) -newer <update start> -iname '*host*' -o -iname '*admit*' -o -iname '*reserv*' -o -iname '*freeze*' -o -iname '*fence*'
(end of list)
$ sha256sum /usr/local/bin/aether-server
a19da95689b29e552546be815b933d92f3f30e2c8f394059b3460b08d978e8fc  /usr/local/bin/aether-server
```

Data directory paths (normalised) before the update and after the drive:
```
86a87
> /var/lib/aether/checkouts/run-<id>.diffsnap/refs/heads/cloudfield/run-demo-h90e2tkkep
220a222
> /var/lib/aether/repos/ws-pk7q5e1tss.git/logs/refs/heads/cloudfield/run-demo-h90e2tkkep
399a402,403
> /var/lib/aether/repos/ws-pk7q5e1tss.git/objects/ed
> /var/lib/aether/repos/ws-pk7q5e1tss.git/objects/ed/<hex>
437a442
> /var/lib/aether/repos/ws-pk7q5e1tss.git/refs/heads/cloudfield/run-demo-h90e2tkkep
```

The server binary copied to H (copy-bin.sh):
```
a19da95689b29e552546be815b933d92f3f30e2c8f394059b3460b08d978e8fc  /usr/local/bin/aether-server
a19da95689b29e552546be815b933d92f3f30e2c8f394059b3460b08d978e8fc  /usr/local/bin/aether-server
total 86424
-rwxr-xr-x 1 root root 80778678 Dec  3 17:35 aether-server
-rwxr-xr-x 1 root root  7709448 Dec  3 03:06 cloud-hypervisor
lrwxrwxrwx 1 root root       13 Dec  3 17:35 cloudfield-server -> aether-server
-rwxr-xr-x 1 root root     2606 Dec  3 02:48 linkmon.py
```

## 2. H joins P; the units the join installed; the timer pushed back while linked
H before the join:
```
## H 17:35:43: never joined
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1580/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ sudo find /var/lib/cf-host-1580 -printf '%M %u:%g %s %p
'
absent: /var/lib/cf-host-1580
$ systemctl list-unit-files 'aether-host*'
UNIT FILE STATE PRESET

0 unit files listed.
$ systemctl cat aether-host.service
No files found for aether-host.service.
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host.service
stat: cannot statx '/etc/systemd/system/aether-host.service': No such file or directory
$ systemctl cat aether-host-freeze.timer
No files found for aether-host-freeze.timer.
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.timer
stat: cannot statx '/etc/systemd/system/aether-host-freeze.timer': No such file or directory
$ systemctl cat aether-host-freeze.service
No files found for aether-host-freeze.service.
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.service
stat: cannot statx '/etc/systemd/system/aether-host-freeze.service': No such file or directory
$ systemctl list-timers --all 'aether-host*'
NEXT LEFT LAST PASSED UNIT ACTIVATES

0 timers listed.
$ systemctl is-active aether-host aether-host-freeze.timer aether-host-freeze.service; is-enabled
inactive inactive inactive 
not-found not-found not-found 
$ ls -l /usr/lib/systemd/system-sleep/
total 12
-rwxr-xr-x 1 root root  92 Oct  6  2022 hdparm
-rwxr-xr-x 1 root root 227 Jan  9  2024 sysstat.sleep
-rwxr-xr-x 1 root root 219 Feb 12  2024 unattended-upgrades
$ stat -c '%A %U:%G %s %n' /usr/lib/systemd/system-sleep/aether-host
stat: cannot statx '/usr/lib/systemd/system-sleep/aether-host': No such file or directory
$ cat /usr/lib/systemd/system-sleep/aether-host
cat: /usr/lib/systemd/system-sleep/aether-host: No such file or directory
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 0
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
```

The join and what it wrote:
```
## P 17:35:46: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 18:05 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 17:35:46: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1580
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-cnhffgaqm0, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:5Ox/VAV0...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 17:36:16)

## H 17:36:26: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:35:56 UTC, round trip 1.1 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ sudo find /var/lib/cf-host-1580 -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1580
drwx------ root:root 4096 /var/lib/cf-host-1580/host
-rw------- root:root 76 /var/lib/cf-host-1580/host/freeze.jsonl
-rw------- root:root 0 /var/lib/cf-host-1580/host/freeze.lock
-rw------- root:root 111 /var/lib/cf-host-1580/host/link.json
-rw------- root:root 314 /var/lib/cf-host-1580/host/status.json
drwx------ root:root 4096 /var/lib/cf-host-1580/ssh
-rw------- root:root 387 /var/lib/cf-host-1580/ssh/host_ed25519_key
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 17:35:56 UTC; 32s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 553909 (aether-server)
      Tasks: 12 (limit: 35464)
$ journalctl -u aether-host --since @1796319345
2026-12-03T17:35:56.580109+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T17:35:56.601219+00:00 <host> aether-server[553909]: 2026/12/03 17:35:56 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:35:56.594233674Z\",\"by\":\"agent-start\",\"event\":\"frozen\"}"
2026-12-03T17:35:56.646094+00:00 <host> aether-server[553909]: 2026/12/03 17:35:56 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H: the units and the sleep hook the join wrote
$ systemctl list-unit-files 'aether-host*'
UNIT FILE                  STATE   PRESET
aether-host-freeze.service static  -
aether-host.service        enabled enabled
aether-host-freeze.timer   static  -

3 unit files listed.
$ systemctl cat aether-host.service
# /etc/systemd/system/aether-host.service
[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1580
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host.service
-rw-r--r-- root:root /etc/systemd/system/aether-host.service
$ systemctl cat aether-host-freeze.timer
# /etc/systemd/system/aether-host-freeze.timer
[Unit]
Description=Cloudfield host: freeze the session VMs when host serve stops answering
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
StartLimitIntervalSec=0

[Timer]
OnActiveSec=30s
AccuracySec=50ms
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.timer
-rw-r--r-- root:root /etc/systemd/system/aether-host-freeze.timer
$ systemctl cat aether-host-freeze.service
# /etc/systemd/system/aether-host-freeze.service
[Unit]
Description=Cloudfield host: freeze the session VMs
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md

[Service]
Type=oneshot
TimeoutStartSec=infinity
ExecStart=/usr/local/bin/aether-server host freeze-group --data-dir /var/lib/cf-host-1580
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.service
-rw-r--r-- root:root /etc/systemd/system/aether-host-freeze.service
$ systemctl list-timers --all 'aether-host*'
NEXT                        LEFT LAST PASSED UNIT                     ACTIVATES
Thu 2026-12-03 17:36:58 UTC  29s -         - aether-host-freeze.timer aether-host-freeze.service

1 timers listed.
$ systemctl is-active aether-host aether-host-freeze.timer aether-host-freeze.service; is-enabled
active active inactive 
enabled static static 
$ ls -l /usr/lib/systemd/system-sleep/
total 16
-rwxr-xr-x 1 root root 207 Dec  3 17:35 aether-host
-rwxr-xr-x 1 root root  92 Oct  6  2022 hdparm
-rwxr-xr-x 1 root root 227 Jan  9  2024 sysstat.sleep
-rwxr-xr-x 1 root root 219 Feb 12  2024 unattended-upgrades
$ stat -c '%A %U:%G %s %n' /usr/lib/systemd/system-sleep/aether-host
-rwxr-xr-x root:root 207 /usr/lib/systemd/system-sleep/aether-host
$ cat /usr/lib/systemd/system-sleep/aether-host
#!/bin/sh
# Cloudfield host: freeze the session VMs before this machine sleeps.
[ "$1" = pre ] || exit 0
exec /usr/local/bin/aether-server host freeze-group --data-dir '/var/lib/cf-host-1580' --reason sleep

## H: aether.slice and nft after host serve started
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 0 populated 0
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago

## H: freeze log
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root  76 Dec  3 17:35 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:36 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=
ExecMainStatus=0

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-cnhffgaqm0|<host>|joined|2026-12-03 17:35:56|<host>:60140|dev (unknown)|1|2026-12-03 17:35:56.250|<host>:53732| | SHA256:5Ox/VAV0...

## P: host list
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-cnhffgaqm0  <host>  joined  0            SHA256:5Ox/VAV0...  dev (unknown)  2026-12-03T17:35:56Z  2026-12-03T17:35:56Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0

## P: journal lines about hosts since the code was made
2026-12-03T17:35:56.236285+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: a host joined host=host-cnhffgaqm0 name="" key=SHA256:5Ox/VAV0... addr=<host>:60140
2026-12-03T17:35:56.250545+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:60140
2026-12-03T17:35:56.623550+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:53732
2026-12-03T17:35:56.647696+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true

## H: connections with <primary>
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:53732 <primary>:2222 users:(("aether-server",pid=553909,fd=6))
0      0      <host>:53744 <primary>:2222 users:(("aether-server",pid=553909,fd=7))
count: 2

linkmon active
2026-12-03T17:35:00Z minute n=60 min_ms=0.52 p50_ms=0.63 p99_ms=1.19 max_ms=1.19 over_1s=0
2026-12-03T17:36:00Z minute n=60 min_ms=0.43 p50_ms=0.63 p99_ms=1.83 max_ms=1.83 over_1s=0
drop lines in the log: 0
```

The freeze timer's journal right after the join (first 10 lines; then the same four lines every 2 s):
```
aether-host-freeze.service static  -
aether-host-freeze.timer   static  -
$ systemctl cat aether-host-freeze.timer
# /etc/systemd/system/aether-host-freeze.timer
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.timer
-rw-r--r-- root:root /etc/systemd/system/aether-host-freeze.timer
$ systemctl cat aether-host-freeze.service
# /etc/systemd/system/aether-host-freeze.service
$ stat -c '%A %U:%G %n' /etc/systemd/system/aether-host-freeze.service
-rw-r--r-- root:root /etc/systemd/system/aether-host-freeze.service
```

Every 5 s for 65 s (`systemctl show aether-host-freeze.timer -p ActiveState -p NextElapseUSecMonotonic -p LastTriggerUSec`, `list-timers`):
```
## H: every 5 s (UTC, uptime s, the timer's ActiveState, NextElapseUSecMonotonic, LastTriggerUSec, list-timers NEXT and LEFT)
17:36:40.961 uptime=53358.21 NextElapseUSecMonotonic=14h 49min 47.907314s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:10 UTC left: 29s -
17:36:45.975 uptime=53363.22 NextElapseUSecMonotonic=14h 49min 51.906938s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:14 UTC left: 28s -
17:36:50.987 uptime=53368.24 NextElapseUSecMonotonic=14h 49min 57.907825s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:20 UTC left: 29s -
17:36:55.999 uptime=53373.25 NextElapseUSecMonotonic=14h 50min 1.907791s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:24 UTC left: 28s -
17:37:01.012 uptime=53378.26 NextElapseUSecMonotonic=14h 50min 7.908269s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:30 UTC left: 29s -
17:37:06.024 uptime=53383.27 NextElapseUSecMonotonic=14h 50min 11.908301s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:34 UTC left: 28s -
17:37:11.036 uptime=53388.29 NextElapseUSecMonotonic=14h 50min 17.906416s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:40 UTC left: 29s -
17:37:16.048 uptime=53393.30 NextElapseUSecMonotonic=14h 50min 21.907387s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:44 UTC left: 28s -
17:37:21.060 uptime=53398.31 NextElapseUSecMonotonic=14h 50min 27.907884s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:50 UTC left: 29s -
17:37:26.072 uptime=53403.32 NextElapseUSecMonotonic=14h 50min 31.907513s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:37:54 UTC left: 28s -
17:37:31.083 uptime=53408.33 NextElapseUSecMonotonic=14h 50min 37.907481s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:38:00 UTC left: 29s -
17:37:36.096 uptime=53413.35 NextElapseUSecMonotonic=14h 50min 41.908063s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:38:04 UTC left: 28s -
17:37:41.108 uptime=53418.36 NextElapseUSecMonotonic=14h 50min 47.908211s LastTriggerUSec= ActiveState=active  list-timers-next: Thu 2026-12-03 17:38:10 UTC left: 29s -
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:35:56 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
```

## 3. A scratch unit in aether.slice, then three cuts of 75 s (iptables on H, P's port 2222 only)
```
## H 17:37:49: aether.slice before; host serve froze it at its start (agent-start); thawed by hand so the cut has something to freeze
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 0 populated 0
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:37:50.372
freeze=0 frozen 0 populated 0
$ systemd-run --unit=v1580-scratch --slice=aether.slice sleep infinity
exit 0
● v1580-scratch.service - /usr/bin/sleep infinity
     Loaded: loaded (/run/systemd/transient/v1580-scratch.service; transient)
  Transient: yes
     Active: active (running) since Thu 2026-12-03 17:37:51 UTC; 4ms ago
   Main PID: 555056 (sleep)
      Tasks: 1 (limit: 35464)
     Memory: 252.0K (peak: 256.0K)
        CPU: 984us
freeze=0 frozen 0 populated 1
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
```

### Cut 1
```
## cut 1: before
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:35:56 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
-P OUTPUT ACCEPT
linkmon active
2026-12-03T17:36:00Z minute n=60 min_ms=0.43 p50_ms=0.63 p99_ms=1.83 max_ms=1.83 over_1s=0
2026-12-03T17:37:00Z minute n=60 min_ms=0.43 p50_ms=0.61 p99_ms=1.17 max_ms=1.17 over_1s=0
drop lines in the log: 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:38:05.715
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:39:21.665
-P OUTPUT ACCEPT

```

H every 1 s, shown where a value changes (107 samples in raw/two/3-cut-1.txt):
```
17:37:59.321 exit=0 [link: connected since 2026-12-03 17:35:56 UTC, round trip 0.9 ms] [] freeze=0 frozen 0 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:38:34.290)
17:38:35.318 exit=3 [link: unreachable since 2026-12-03 17:38:34 UTC: the primary answered no heartbeat for 30s] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:38:49.719)
17:38:50.747 exit=3 [link: unreachable since 2026-12-03 17:38:34 UTC: dial tcp <primary>:2222: i/o timeout] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:39:28.797)
17:39:29.825 exit=0 [link: connected since 2026-12-03 17:39:29 UTC, round trip 0.0 ms] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:39:48.353)
```

H: aether-host journal; freeze log, fence record and the freeze service; P: host lines; H after the link came back; 20 s later; thawed by hand:
```
## H: aether-host journal
2026-12-03T17:38:34.660625+00:00 <host> aether-server[553909]: 2026/12/03 17:38:34 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=863.997353ms
2026-12-03T17:38:50.539833+00:00 <host> aether-server[553909]: 2026/12/03 17:38:50 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.636319648s
2026-12-03T17:39:07.188026+00:00 <host> aether-server[553909]: 2026/12/03 17:39:07 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=2.035637681s
2026-12-03T17:39:24.237460+00:00 <host> aether-server[553909]: 2026/12/03 17:39:24 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=5.530456337s
2026-12-03T17:39:29.801825+00:00 <host> aether-server[553909]: 2026/12/03 17:39:29 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H: freeze log, fence record, freeze service and timer journal since the cut began
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 146 Dec  3 17:38 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:40 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:38:34 UTC
ExecMainStatus=0
2026-12-03T17:38:34.712135+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:38:34.730895+00:00 <host> aether-server[556642]: 2026/12/03 17:38:34 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:38:34.725101802Z\",\"by\":\"timer\",\"event\":\"frozen\"}"
2026-12-03T17:38:34.731208+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:38:34.731342+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## P: host journal lines
2026-12-03T17:38:35.622726+00:00 <primary> aether-server[380016]: 2026/12/03 17:38:35 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:38:35.623303+00:00 <primary> aether-server[380016]: 2026/12/03 17:38:35 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:38:04.649Z
2026-12-03T17:39:29.776394+00:00 <primary> aether-server[380016]: 2026/12/03 17:39:29 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:60084
2026-12-03T17:39:29.803601+00:00 <primary> aether-server[380016]: 2026/12/03 17:39:29 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true

## H 17:40:07: after the link came back (no thaw by anyone yet)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:39:29 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T17:39:00Z minute n=60 min_ms=0.50 p50_ms=0.83 p99_ms=1.97 max_ms=1.97 over_1s=0
2026-12-03T17:40:00Z minute n=60 min_ms=0.50 p50_ms=0.84 p99_ms=1.47 max_ms=1.47 over_1s=0
drop lines in the log: 0

## H 17:40:18: 20 s later, still nobody thawed; then thawed by hand for the next step
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:40:19.756
freeze=0 frozen 0 populated 1
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:39:29 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
```

### Cut 2
```
## cut 2: before
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:39:29 UTC, round trip 1.3 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
-P OUTPUT ACCEPT
linkmon active
2026-12-03T17:39:00Z minute n=60 min_ms=0.50 p50_ms=0.83 p99_ms=1.97 max_ms=1.97 over_1s=0
2026-12-03T17:40:00Z minute n=60 min_ms=0.50 p50_ms=0.84 p99_ms=1.47 max_ms=1.47 over_1s=0
drop lines in the log: 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:40:54.479
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:42:10.484
-P OUTPUT ACCEPT

```

H every 1 s, shown where a value changes (107 samples in raw/two/3-cut-2.txt):
```
17:40:48.133 exit=0 [link: connected since 2026-12-03 17:39:29 UTC, round trip 0.9 ms] [] freeze=0 frozen 0 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:41:23.107)
17:41:24.135 exit=3 [link: unreachable since 2026-12-03 17:41:23 UTC: the bulk connection answered nothing for 30s] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:41:38.535)
17:41:39.562 exit=3 [link: unreachable since 2026-12-03 17:41:23 UTC: dial tcp <primary>:2222: i/o timeout] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:42:10.428)
17:42:11.455 exit=0 [link: connected since 2026-12-03 17:42:11 UTC, round trip 0.0 ms] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:42:37.159)
```

H: aether-host journal; freeze log, fence record and the freeze service; P: host lines; H after the link came back; 20 s later; thawed by hand:
```
## H: aether-host journal
2026-12-03T17:41:23.815673+00:00 <host> aether-server[553909]: 2026/12/03 17:41:23 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the bulk connection answered nothing for 30s" retry=555.623468ms
2026-12-03T17:41:39.388778+00:00 <host> aether-server[553909]: 2026/12/03 17:41:39 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.640340242s
2026-12-03T17:41:56.047613+00:00 <host> aether-server[553909]: 2026/12/03 17:41:56 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=3.809662711s
2026-12-03T17:42:11.093731+00:00 <host> aether-server[553909]: 2026/12/03 17:42:11 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H: freeze log, fence record, freeze service and timer journal since the cut began
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 216 Dec  3 17:41 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:42 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:41:23 UTC
ExecMainStatus=0
2026-12-03T17:41:23.824126+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:41:23.842607+00:00 <host> aether-server[561319]: 2026/12/03 17:41:23 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:41:23.836809784Z\",\"by\":\"timer\",\"event\":\"frozen\"}"
2026-12-03T17:41:23.842901+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:41:23.843035+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## P: host journal lines
2026-12-03T17:41:26.776082+00:00 <primary> aether-server[380016]: 2026/12/03 17:41:26 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:41:26.776529+00:00 <primary> aether-server[380016]: 2026/12/03 17:41:26 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:40:53.804Z
2026-12-03T17:42:11.074451+00:00 <primary> aether-server[380016]: 2026/12/03 17:42:11 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:37128
2026-12-03T17:42:11.095726+00:00 <primary> aether-server[380016]: 2026/12/03 17:42:11 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true

## H 17:42:51: after the link came back (no thaw by anyone yet)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:42:11 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T17:41:00Z minute n=60 min_ms=0.54 p50_ms=0.89 p99_ms=1.47 max_ms=1.47 over_1s=0
2026-12-03T17:42:00Z minute n=60 min_ms=0.53 p50_ms=0.84 p99_ms=1.54 max_ms=1.54 over_1s=0
drop lines in the log: 0

## H 17:42:57: 20 s later, still nobody thawed; then thawed by hand for the next step
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:42:58.721
freeze=0 frozen 0 populated 1
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:42:11 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
```

### Cut 3
```
## cut 3: before
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:42:11 UTC, round trip 1.3 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
-P OUTPUT ACCEPT
linkmon active
2026-12-03T17:42:00Z minute n=60 min_ms=0.53 p50_ms=0.84 p99_ms=1.54 max_ms=1.54 over_1s=0
2026-12-03T17:43:00Z minute n=60 min_ms=0.57 p50_ms=0.88 p99_ms=1.52 max_ms=1.52 over_1s=0
drop lines in the log: 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:43:24.862
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:44:41.128
-P OUTPUT ACCEPT

```

H every 1 s, shown where a value changes (107 samples in raw/two/3-cut-3.txt):
```
17:43:19.533 exit=0 [link: connected since 2026-12-03 17:42:11 UTC, round trip 1.3 ms] [] freeze=0 frozen 0 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:43:52.436)
17:43:53.464 exit=3 [link: unreachable since 2026-12-03 17:43:53 UTC: the primary answered no heartbeat for 30s] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:44:07.859)
17:44:08.887 exit=3 [link: unreachable since 2026-12-03 17:43:53 UTC: dial tcp <primary>:2222: i/o timeout] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:44:50.024)
17:44:51.052 exit=0 [link: connected since 2026-12-03 17:44:50 UTC, round trip 0.0 ms] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:45:08.529)
```

H: aether-host journal; freeze log, fence record and the freeze service; P: host lines; H after the link came back; 20 s later; thawed by hand:
```
## H: aether-host journal
2026-12-03T17:43:53.108425+00:00 <host> aether-server[553909]: 2026/12/03 17:43:53 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=582.660627ms
2026-12-03T17:44:08.705994+00:00 <host> aether-server[553909]: 2026/12/03 17:44:08 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.573692231s
2026-12-03T17:44:25.295378+00:00 <host> aether-server[553909]: 2026/12/03 17:44:25 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=2.968557213s
2026-12-03T17:44:43.277183+00:00 <host> aether-server[553909]: 2026/12/03 17:44:43 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=7.43362647s
2026-12-03T17:44:50.743793+00:00 <host> aether-server[553909]: 2026/12/03 17:44:50 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H: freeze log, fence record, freeze service and timer journal since the cut began
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 286 Dec  3 17:43 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:45 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:43:53 UTC
ExecMainStatus=0
2026-12-03T17:43:53.159155+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:43:53.180593+00:00 <host> aether-server[565923]: 2026/12/03 17:43:53 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:43:53.172514537Z\",\"by\":\"timer\",\"event\":\"frozen\"}"
2026-12-03T17:43:53.181602+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:43:53.181740+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## P: host journal lines
2026-12-03T17:43:56.073908+00:00 <primary> aether-server[380016]: 2026/12/03 17:43:56 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:43:56.074521+00:00 <primary> aether-server[380016]: 2026/12/03 17:43:56 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:43:23.096Z
2026-12-03T17:44:50.724913+00:00 <primary> aether-server[380016]: 2026/12/03 17:44:50 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:56056
2026-12-03T17:44:50.745921+00:00 <primary> aether-server[380016]: 2026/12/03 17:44:50 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true

## H 17:45:22: after the link came back (no thaw by anyone yet)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:44:50 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T17:44:00Z minute n=60 min_ms=0.57 p50_ms=0.82 p99_ms=1.64 max_ms=1.64 over_1s=0
2026-12-03T17:45:00Z minute n=60 min_ms=0.38 p50_ms=0.80 p99_ms=1.31 max_ms=1.31 over_1s=0
drop lines in the log: 0

## H 17:45:27: 20 s later, still nobody thawed; then thawed by hand for the next step
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:45:28.677
freeze=0 frozen 0 populated 1
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:44:50 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
```

Timings (analyze.sh on each file):
```
== 3-cut-1.txt
rule in 17:38:05.715, out 17:39:21.665 (held 75.950 s)
last data packet from P on H before the rule: 17:38:04.649
timer freeze (freeze.jsonl at) 2026-12-03T17:38:34.725101802Z = last packet + 30.076 s
H unreachable (journal) 17:38:34.660 = last packet + 30.012 s; P close 17:38:35.622, last_heard 2026-12-03T17:38:04.649Z
H linked again 17:39:29.801 = rule out + 8.137 s
last timer push (Started line) 17:38:04.652870; freeze service starting 17:38:34.712135 = push + 30.059 s
timer freeze at 2026-12-03T17:38:34.725101802Z = push + 30.072 s
1-s samples: last frozen 0 17:38:34.290, first frozen 1 17:38:35.318
samples with fence=present: 0; lines naming aether_host_fence: 0; fence.json shown: 0
== 3-cut-2.txt
rule in 17:40:54.479, out 17:42:10.484 (held 76.005 s)
last data packet from P on H before the rule: 17:40:53.804
timer freeze (freeze.jsonl at) 2026-12-03T17:41:23.836809784Z = last packet + 30.033 s
H unreachable (journal)  = last packet + -63653.804 s; P close 17:41:26.776, last_heard 2026-12-03T17:40:53.804Z
H linked again 17:42:11.093 = rule out + 0.610 s
last timer push (Started line) 17:40:53.807997; freeze service starting 17:41:23.824126 = push + 30.016 s
timer freeze at 2026-12-03T17:41:23.836809784Z = push + 30.029 s
1-s samples: last frozen 0 17:41:23.107, first frozen 1 17:41:24.135
samples with fence=present: 0; lines naming aether_host_fence: 0; fence.json shown: 0
== 3-cut-3.txt
rule in 17:43:24.862, out 17:44:41.128 (held 76.266 s)
last data packet from P on H before the rule: 17:43:23.095
timer freeze (freeze.jsonl at) 2026-12-03T17:43:53.172514537Z = last packet + 30.077 s
H unreachable (journal) 17:43:53.108 = last packet + 30.013 s; P close 17:43:56.073, last_heard 2026-12-03T17:43:23.096Z
H linked again 17:44:50.743 = rule out + 9.616 s
last timer push (Started line) 17:43:23.099730; freeze service starting 17:43:53.159155 = push + 30.059 s
timer freeze at 2026-12-03T17:43:53.172514537Z = push + 30.073 s
1-s samples: last frozen 0 17:43:52.436, first frozen 1 17:43:53.464
samples with fence=present: 0; lines naming aether_host_fence: 0; fence.json shown: 0
== 4-agent-stop.txt
last timer push (Started line) 17:45:46.748869; freeze service starting 17:46:16.808138 = push + 30.059 s
timer freeze at 2026-12-03T17:46:16.823024752Z = push + 30.074 s
1-s samples: last frozen 0 17:46:16.541, first frozen 1 17:46:17.568
samples with fence=present: 0; lines naming aether_host_fence: 0; fence.json shown: 0
```

## 4. aether-host stopped with the link fine, then started again
```
## before
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=0 frozen 0 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:44:50 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0

## H: stop the agent
17:45:47.637
exit 0
17:45:47.657
inactive
active

```

H every 1 s, where a value changes:
```
17:45:43.634 exit=0 [link: connected since 2026-12-03 17:44:50 UTC, round trip 1.0 ms] [] freeze=0 frozen 0 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:46:01.106)
17:46:02.134 exit=3 [link: host serve is not running; it last wrote at 2026-12-03 17:45:46 UTC that the link was connected] [] freeze=0 frozen 0 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:46:16.541)
17:46:17.568 exit=3 [link: host serve is not running; it last wrote at 2026-12-03 17:45:46 UTC that the link was connected] [] freeze=1 frozen 1 populated 1 fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:46:33.007)
```

```
## H: aether-host journal
2026-12-03T17:45:47.653130+00:00 <host> systemd[1]: Stopping aether-host.service - Cloudfield host: this machine's link to its Cloudfield server...
2026-12-03T17:45:47.655448+00:00 <host> systemd[1]: aether-host.service: Deactivated successfully.
2026-12-03T17:45:47.655606+00:00 <host> systemd[1]: Stopped aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.

$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:16.823024752Z","by":"timer","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 356 Dec  3 17:46 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 313 Dec  3 17:45 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:46:16 UTC
ExecMainStatus=0
2026-12-03T17:46:16.808138+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:46:16.830558+00:00 <host> aether-server[570479]: 2026/12/03 17:46:16 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:46:16.823024752Z\",\"by\":\"timer\",\"event\":\"frozen\"}"
2026-12-03T17:46:16.831735+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:46:16.831873+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## H 17:46:40: start the agent again
exit 0

## H 17:46:56: state after the start
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 1.1 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
active
active
2026-12-03T17:45:47.653130+00:00 <host> systemd[1]: Stopping aether-host.service - Cloudfield host: this machine's link to its Cloudfield server...
2026-12-03T17:45:47.655448+00:00 <host> systemd[1]: aether-host.service: Deactivated successfully.
2026-12-03T17:45:47.655606+00:00 <host> systemd[1]: Stopped aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T17:46:40.733208+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T17:46:40.753219+00:00 <host> aether-server[571233]: 2026/12/03 17:46:40 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:46:40.746716486Z\",\"by\":\"agent-start\",\"event\":\"frozen\"}"
2026-12-03T17:46:40.793999+00:00 <host> aether-server[571233]: 2026/12/03 17:46:40 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:16.823024752Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:40.746716486Z","by":"agent-start","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 432 Dec  3 17:46 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:47 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:46:16 UTC
ExecMainStatus=0
```

## 5. The sleep hook, run by hand as systemd-sleep would (`systemctl suspend` was not run)
```
## H 17:47:05: thaw by hand first
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:47:05.431
freeze=0 frozen 0 populated 1
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0

## the hook
-rwxr-xr-x root:root 207 /usr/lib/systemd/system-sleep/aether-host
#!/bin/sh
# Cloudfield host: freeze the session VMs before this machine sleeps.
[ "$1" = pre ] || exit 0
exec /usr/local/bin/aether-server host freeze-group --data-dir '/var/lib/cf-host-1580' --reason sleep

## H 17:47:09: as systemd-sleep runs it before a suspend
$ sudo /usr/lib/systemd/system-sleep/aether-host pre suspend
exit 0
17:47:09.499
2026/12/03 17:47:09 INFO hostfreeze: frozen detail="{\"at\":\"2026-12-03T17:47:09.490353638Z\",\"by\":\"sleep\",\"event\":\"frozen\"}"
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0

## H 17:47:11: and after the resume
$ sudo /usr/lib/systemd/system-sleep/aether-host post suspend
exit 0
17:47:13.256
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0

## H 17:47:31: 15 s later
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
freeze=1 frozen 1 populated 1
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
● aether.slice - Slice /aether
     Loaded: loaded
     Active: active since Thu 2026-12-03 03:07:51 UTC; 14h ago
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
-- No entries --
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:16.823024752Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:40.746716486Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:47:09.490353638Z","by":"sleep","event":"frozen"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 502 Dec  3 17:47 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 314 Dec  3 17:47 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:46:16 UTC
ExecMainStatus=0
```

## 6. No aether.slice: a cut
```
## H 17:47:36: thaw by hand, stop the scratch unit and the slice
$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze   (by hand; nothing on this build thaws)
exit 0 at 17:47:36.907
freeze=0 frozen 0 populated 1
$ systemctl stop v1580-scratch
exit 0
freeze=0 frozen 0 populated 0
$ sudo systemctl stop aether.slice
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
no /sys/fs/cgroup/aether.slice
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
○ aether.slice - Slice /aether
     Loaded: loaded
     Active: inactive (dead)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:46:40 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:47:47.279
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 17:49:00.367
-P OUTPUT ACCEPT

## H: the freeze command's exit and log
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:16.823024752Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:40.746716486Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:47:09.490353638Z","by":"sleep","event":"frozen"}
{"at":"2026-12-03T17:48:16.854793519Z","by":"timer","event":"no-group"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 574 Dec  3 17:48 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 313 Dec  3 17:49 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:48:16 UTC
ExecMainStatus=0
2026-12-03T17:48:16.842170+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:48:16.861173+00:00 <host> aether-server[573867]: 2026/12/03 17:48:16 INFO hostfreeze: no-group detail="{\"at\":\"2026-12-03T17:48:16.854793519Z\",\"by\":\"timer\",\"event\":\"no-group\"}"
2026-12-03T17:48:16.862008+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:48:16.862139+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## H: aether-host journal
2026-12-03T17:48:16.808306+00:00 <host> aether-server[571233]: 2026/12/03 17:48:16 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=883.431064ms
2026-12-03T17:48:32.705939+00:00 <host> aether-server[571233]: 2026/12/03 17:48:32 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.109077373s
2026-12-03T17:48:48.831184+00:00 <host> aether-server[571233]: 2026/12/03 17:48:48 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=3.661764502s
2026-12-03T17:49:03.700931+00:00 <host> aether-server[571233]: 2026/12/03 17:49:03 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H 17:49:18: after
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:49:03 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
no /sys/fs/cgroup/aether.slice
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
○ aether.slice - Slice /aether
     Loaded: loaded
     Active: inactive (dead)
```

H every 1 s, where a value changes:
```
17:47:43.621 exit=0 [link: connected since 2026-12-03 17:46:40 UTC, round trip 0.9 ms] [] no /sys/fs/cgroup/aether.slice fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:48:16.439)
17:48:17.466 exit=3 [link: unreachable since 2026-12-03 17:48:16 UTC: the primary answered no heartbeat for 30s] [] no /sys/fs/cgroup/aether.slice fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:48:31.834)
17:48:32.861 exit=3 [link: unreachable since 2026-12-03 17:48:16 UTC: dial tcp <primary>:2222: i/o timeout] [] no /sys/fs/cgroup/aether.slice fence=absent timer=active nft=[table ip security table ip filter table inet aether_vm ]
   (same as above until 17:49:02.638)
```

```
## H: the freeze command's exit and log
$ cat /var/lib/cf-host-1580/host/freeze.jsonl
{"at":"2026-12-03T17:35:56.594233674Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:38:34.725101802Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:41:23.836809784Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:43:53.172514537Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:16.823024752Z","by":"timer","event":"frozen"}
{"at":"2026-12-03T17:46:40.746716486Z","by":"agent-start","event":"frozen"}
{"at":"2026-12-03T17:47:09.490353638Z","by":"sleep","event":"frozen"}
{"at":"2026-12-03T17:48:16.854793519Z","by":"timer","event":"no-group"}
$ cat /var/lib/cf-host-1580/host/fence.json
cat: /var/lib/cf-host-1580/host/fence.json: No such file or directory
$ ls -l /var/lib/cf-host-1580/host
total 12
-rw------- 1 root root 574 Dec  3 17:48 freeze.jsonl
-rw------- 1 root root   0 Dec  3 17:35 freeze.lock
-rw------- 1 root root 111 Dec  3 17:35 link.json
-rw------- 1 root root 313 Dec  3 17:49 status.json
$ systemctl show aether-host-freeze.service -p Result -p ExecMainStatus -p ExecMainExitTimestamp
Result=success
ExecMainExitTimestamp=Thu 2026-12-03 17:48:16 UTC
ExecMainStatus=0
2026-12-03T17:48:16.842170+00:00 <host> systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
2026-12-03T17:48:16.861173+00:00 <host> aether-server[573867]: 2026/12/03 17:48:16 INFO hostfreeze: no-group detail="{\"at\":\"2026-12-03T17:48:16.854793519Z\",\"by\":\"timer\",\"event\":\"no-group\"}"
2026-12-03T17:48:16.862008+00:00 <host> systemd[1]: aether-host-freeze.service: Deactivated successfully.
2026-12-03T17:48:16.862139+00:00 <host> systemd[1]: Finished aether-host-freeze.service - Cloudfield host: freeze the session VMs.

## H: aether-host journal
2026-12-03T17:48:16.808306+00:00 <host> aether-server[571233]: 2026/12/03 17:48:16 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=883.431064ms
2026-12-03T17:48:32.705939+00:00 <host> aether-server[571233]: 2026/12/03 17:48:32 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.109077373s
2026-12-03T17:48:48.831184+00:00 <host> aether-server[571233]: 2026/12/03 17:48:48 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=3.661764502s
2026-12-03T17:49:03.700931+00:00 <host> aether-server[571233]: 2026/12/03 17:49:03 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-cnhffgaqm0 mode=joined release="dev (unknown)"

## H 17:49:18: after
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1580
link: connected since 2026-12-03 17:49:03 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-cnhffgaqm0, mode joined
exit 0
$ cat /sys/fs/cgroup/aether.slice/cgroup.freeze /sys/fs/cgroup/aether.slice/cgroup.events
no /sys/fs/cgroup/aether.slice
$ nft list tables
table ip security
table ip filter
table inet aether_vm
fence=absent
$ systemctl status aether.slice | head -3
○ aether.slice - Slice /aether
     Loaded: loaded
     Active: inactive (dead)
```

## 7. P's side through all of it
```
## P: host list
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-cnhffgaqm0  <host>  joined  0            SHA256:5Ox/VAV0...  dev (unknown)  2026-12-03T17:35:56Z  2026-12-03T17:49:03Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-cnhffgaqm0|<host>|joined|2026-12-03 17:35:56|<host>:60140|dev (unknown)|1|2026-12-03 17:49:03.680|<host>:52780| | SHA256:5Ox/VAV0...

## P: every aether-server journal line about hosts since the join code
2026-12-03T17:35:56.236285+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: a host joined host=host-cnhffgaqm0 name="" key=SHA256:5Ox/VAV0... addr=<host>:60140
2026-12-03T17:35:56.250545+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:60140
2026-12-03T17:35:56.623550+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:53732
2026-12-03T17:35:56.647696+00:00 <primary> aether-server[380016]: 2026/12/03 17:35:56 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T17:38:35.622726+00:00 <primary> aether-server[380016]: 2026/12/03 17:38:35 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:38:35.623303+00:00 <primary> aether-server[380016]: 2026/12/03 17:38:35 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:38:04.649Z
2026-12-03T17:39:29.776394+00:00 <primary> aether-server[380016]: 2026/12/03 17:39:29 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:60084
2026-12-03T17:39:29.803601+00:00 <primary> aether-server[380016]: 2026/12/03 17:39:29 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T17:41:26.776082+00:00 <primary> aether-server[380016]: 2026/12/03 17:41:26 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:41:26.776529+00:00 <primary> aether-server[380016]: 2026/12/03 17:41:26 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:40:53.804Z
2026-12-03T17:42:11.074451+00:00 <primary> aether-server[380016]: 2026/12/03 17:42:11 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:37128
2026-12-03T17:42:11.095726+00:00 <primary> aether-server[380016]: 2026/12/03 17:42:11 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T17:43:56.073908+00:00 <primary> aether-server[380016]: 2026/12/03 17:43:56 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:43:56.074521+00:00 <primary> aether-server[380016]: 2026/12/03 17:43:56 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:43:23.096Z
2026-12-03T17:44:50.724913+00:00 <primary> aether-server[380016]: 2026/12/03 17:44:50 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:56056
2026-12-03T17:44:50.745921+00:00 <primary> aether-server[380016]: 2026/12/03 17:44:50 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T17:45:47.656094+00:00 <primary> aether-server[380016]: 2026/12/03 17:45:47 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:45:46.747Z
2026-12-03T17:46:40.771398+00:00 <primary> aether-server[380016]: 2026/12/03 17:46:40 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:44498
2026-12-03T17:46:40.796721+00:00 <primary> aether-server[380016]: 2026/12/03 17:46:40 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T17:48:19.771004+00:00 <primary> aether-server[380016]: 2026/12/03 17:48:19 INFO sshd: closing a host's control connection that answered no heartbeat host=host-cnhffgaqm0 grace=30s
2026-12-03T17:48:19.771534+00:00 <primary> aether-server[380016]: 2026/12/03 17:48:19 INFO sshd: host disconnected; its link is unreachable host=host-cnhffgaqm0 last_heard=2026-12-03T17:47:46.796Z
2026-12-03T17:49:03.679979+00:00 <primary> aether-server[380016]: 2026/12/03 17:49:03 INFO sshd: host connected host=host-cnhffgaqm0 release="dev (unknown)" protocol=1 addr=<host>:52780
2026-12-03T17:49:03.703127+00:00 <primary> aether-server[380016]: 2026/12/03 17:49:03 INFO sshd: host reported host=host-cnhffgaqm0 memory_bytes=33644113920 cpus=8 kvm=true
```

P's journal since the join code: 23 lines, 0 WARN/ERROR, 0 naming freeze, thaw, fence or group (raw/two/journal-p.log). H's aether-host journal: 27 lines (raw/two/journal-h.log). H's freeze timer and service journal: 901 lines in 14 min, 221 of them `Started aether-host-freeze.timer` (raw/two/journal-h-freeze.log).

## 8. Root tests on H, three times, from the branch
In a transient unit as root (roottests.sh): a detached worktree of origin/feat/host-freeze in H's clone, scratch GOCACHE, then removed.

```
worktree at 04a6d2047664a75037a4b2dbffab79739bf2186d
```

```
run 1 exit 0 in 85.020982253 s
run 2 exit 0 in 53.419355060 s
run 3 exit 0 in 53.434787731 s
ROOT-DONE
```

Run 1:
```
$ sudo env "PATH=$PATH" go test -count=1 -v -tags integration -run '^TestRoot' ./internal/hostfreeze ./internal/serversetup
    root_freeze_test.go:73: frozen in 6.761707ms
--- PASS: TestRootGroupFreezeHoldsThroughAUnitKill (1.37s)
--- PASS: TestRootFenceLoadsAndLifts (0.08s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/hostfreeze	1.457s
    root_hostunit_test.go:63: fired 30.065723825s after the last push
--- PASS: TestRootFreezeTimerFiresThirtySecondsAfterTheLastPush (52.46s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/serversetup	52.472s
```

Run 2:
```
$ sudo env "PATH=$PATH" go test -count=1 -v -tags integration -run '^TestRoot' ./internal/hostfreeze ./internal/serversetup
    root_freeze_test.go:73: frozen in 55.513669ms
--- PASS: TestRootGroupFreezeHoldsThroughAUnitKill (1.40s)
--- PASS: TestRootFenceLoadsAndLifts (0.09s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/hostfreeze	1.501s
    root_hostunit_test.go:63: fired 30.062132419s after the last push
--- PASS: TestRootFreezeTimerFiresThirtySecondsAfterTheLastPush (52.44s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/serversetup	52.451s
```

Run 3:
```
$ sudo env "PATH=$PATH" go test -count=1 -v -tags integration -run '^TestRoot' ./internal/hostfreeze ./internal/serversetup
    root_freeze_test.go:73: frozen in 44.513235ms
--- PASS: TestRootGroupFreezeHoldsThroughAUnitKill (1.40s)
--- PASS: TestRootFenceLoadsAndLifts (0.07s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/hostfreeze	1.480s
    root_hostunit_test.go:63: fired 30.060933203s after the last push
--- PASS: TestRootFreezeTimerFiresThirtySecondsAfterTheLastPush (52.47s)
PASS
ok  	github.com/3xDevOps/cloudfield/internal/serversetup	52.479s
```

State before (after each run and after the cleanup it was the same: `diff` empty):
```
aether.slice: 0 populated 0 frozen 0 
nft tables: table ip security table ip filter table inet aether_vm 
units: 
run files: 
/run/systemd/system: 
cgroup dirs: 
linkmon active; drop lines 0
```

## 9. Cleanup
H leaves, P removes the host row (stop.sh):
```
## H 17:50:41: leave
$ systemctl disable --now aether-host aether-host-freeze.timer
Removed "/etc/systemd/system/multi-user.target.wants/aether-host.service".
exit 0
removed /etc/systemd/system/aether-host.service
removed /etc/systemd/system/aether-host-freeze.timer
removed /etc/systemd/system/aether-host-freeze.service
removed /usr/lib/systemd/system-sleep/aether-host
removed /usr/local/bin/aether-server
removed /usr/local/bin/cloudfield-server
removing /var/lib/cf-host-1580:
/var/lib/cf-host-1580
/var/lib/cf-host-1580/host
/var/lib/cf-host-1580/host/freeze.jsonl
/var/lib/cf-host-1580/host/freeze.lock
/var/lib/cf-host-1580/host/link.json
/var/lib/cf-host-1580/host/status.json
/var/lib/cf-host-1580/ssh
/var/lib/cf-host-1580/ssh/host_ed25519_key
removed /var/lib/cf-host-1580
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ systemctl list-unit-files 'aether-host*'
UNIT FILE STATE PRESET

0 unit files listed.
$ systemctl list-timers --all 'aether-host*'
NEXT LEFT LAST PASSED UNIT ACTIVATES

0 timers listed.
$ ls /usr/lib/systemd/system-sleep/ /usr/local/bin
/usr/lib/systemd/system-sleep/:
hdparm
sysstat.sleep
unattended-upgrades

/usr/local/bin:
cloud-hypervisor
linkmon.py
$ systemctl list-units --all 'v1580*' 'aether-host*'
● v1580-tcp-h.service loaded failed failed /usr/bin/sh /tmp/v1580-hstep.sh tcpdump 112 /root/v1580-tcp.txt
no /sys/fs/cgroup/aether.slice
$ nft list tables
table ip security
table ip filter
table inet aether_vm
no /var/lib/cf-host*
linkmon active
2026-12-03T17:49:00Z minute n=60 min_ms=0.56 p50_ms=0.98 p99_ms=1.56 max_ms=1.56 over_1s=0
2026-12-03T17:50:00Z minute n=60 min_ms=0.47 p50_ms=0.85 p99_ms=1.50 max_ms=1.50 over_1s=0
drop lines: 0
$ sudo systemctl start aether.slice   (it was active and empty before the proof)
exit 0
active
0
populated 0
frozen 0
no /tmp/v1580-*
no /root/v1580*

## P 17:50:47: remove the host row
$ sudo cloudfield-server host remove host-cnhffgaqm0
Removed host host-cnhffgaqm0 (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.
exit 0 at 17:50:48.705
$ sudo cloudfield-server host list
No host has joined this server.
exit 0
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-cnhffgaqm0|<host>|joined|2026-12-03 17:35:56|<host>:60140|dev (unknown)|1|2026-12-03 17:50:41.703|<host>:52780|2026-12-03 17:50:48 | SHA256:5Ox/VAV0...
```

P: the proof's open sessions closed, then main 27ccd4be6 and db-1590-main put back (`unit.sh raw/restore restore`):
```
W run-za6z4jvv8y: session run-za6z4jvv8y abandoned 
S run-p99z72a8j8: session run-p99z72a8j8 abandoned 
ID              STATUS           AGENT   MODE        MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE                                                         TASK
run-za6z4jvv8y Closed (asleep) fake standard admin admin ticks 14400 ticks 14400
run-p99z72a8j8 Closed (asleep) claude enhanced admin admin Reply with exactly th
run-ta0pj3ng2s Closed (asleep) claude enhanced admin admin demo demo
run-sc1ngy20p4 Closed (asleep) claude enhanced admin admin Reply with exactly th
run-h90e2tkkep Closed (asleep) claude enhanced admin admin Reply with exactly th
2
```

```
2026-12-03T17:51:30+00:00 database copy and main binaries restored; source at 27ccd4be60120a1ad58bd3de75f70e238f25d3b3
2026-12-03T17:53:52+00:00 snapshot after-restore
2026-12-03T17:53:52+00:00 active: active
2026-12-03T17:53:52+00:00 RESTORE-DONE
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

Both machines after (diff against before: only times and NTP offsets differ):
H:
```
machine <host> at 17:51:02.546764060
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T17:50:00Z minute n=60 min_ms=0.47 p50_ms=0.85 p99_ms=1.50 max_ms=1.50 over_1s=0
2026-12-03T17:51:00Z minute n=60 min_ms=0.48 p50_ms=0.80 p99_ms=1.36 max_ms=1.36 over_1s=0
drop lines: 0
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ ls /usr/local/bin
cloud-hypervisor
linkmon.py
$ ls /var/lib | grep -E 'aether|cf-'
aether
$ ls /etc/systemd/system | grep -E 'aether|cf'
$ timedatectl show -p NTPSynchronized
NTPSynchronized=yes
System time     : 0.000000054 seconds fast of NTP time
Last offset     : -0.000000146 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1580*' 'cfverify*' 'aether-host*' 'aether.slice' --all --no-legend
  aether.slice loaded active active Slice /aether
$ nft list tables
table ip security
table ip filter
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

P:
```
machine <primary> at 17:54:11.595385540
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
System time     : 0.000005169 seconds slow of NTP time
Last offset     : +0.000001406 seconds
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

