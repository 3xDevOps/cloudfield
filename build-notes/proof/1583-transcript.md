# #1583 proof: transcript

P is the machine primary (the Cloudfield test server), H is host1. Scripts are in /tmp/mm/verify/1583-scripts; full outputs are in raw/. Addresses are written <primary> and <host> (<server> in raw/one/), a join code's secret <secret>, fingerprints shortened.

## Before: both machines (P, H)
```
machine <primary> at 14:53:09.828091070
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
System time     : 0.000004926 seconds fast of NTP time
Last offset     : -0.000002782 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1583*' 'cfverify*' --all --no-legend
machine <host> at 14:53:11.107634663
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T14:52:00Z minute n=60 min_ms=0.62 p50_ms=1.02 p99_ms=1.40 max_ms=1.40 over_1s=0
2026-12-03T14:53:00Z minute n=60 min_ms=0.66 p50_ms=1.12 p99_ms=1.51 max_ms=1.51 over_1s=0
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
System time     : 0.000029977 seconds slow of NTP time
Last offset     : -0.000020467 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1583*' 'cfverify*' --all --no-legend
```

## Main rebuilt and installed on P (database copied before and after its migration), and copied to H
```
2026-12-03T14:53:53+00:00 built main a4cce67a340dfefff739529590814d3472157bb4; schema before: 127
2026-12-03T14:53:53+00:00 server stopped; database (old main 10e017a94b0c12d593e17892f5a240383aaa4346) copied to /var/lib/aether/verify/db-1583-oldmain
2026-12-03T14:56:03+00:00 schema after: 128; hosts rows 0
2026-12-03T14:56:03+00:00 server stopped; database (new main) copied to /var/lib/aether/verify/db-1583-main: total 1432 -rw------- 1 root root 1462272 Dec  3 14:56 aether.db 
2026-12-03T14:56:04+00:00 main a4cce67a340dfefff739529590814d3472157bb4 installed, binaries saved to /var/lib/aether/verify/main-bin; active: active
2026-12-03T14:56:04+00:00 MAINBUILD-DONE
7c2120d79258ea988f73e178ee6468639ee0be54d743f4cf60a888b3b4e19063  /usr/local/bin/aether-server
ab7b285837d181cd6f1817c1b06c726062bf13e401064505f974ba88150d4c14  /usr/local/bin/aether
7c2120d79258ea988f73e178ee6468639ee0be54d743f4cf60a888b3b4e19063  /var/lib/aether/verify/main-bin/aether-server
ab7b285837d181cd6f1817c1b06c726062bf13e401064505f974ba88150d4c14  /var/lib/aether/verify/main-bin/aether
mainbuild-first-start start client_answers=0.16s recovery_done=0.00s recovery_took=NOT-FOUND
```
```
7c2120d79258ea988f73e178ee6468639ee0be54d743f4cf60a888b3b4e19063  /usr/local/bin/aether-server
7c2120d79258ea988f73e178ee6468639ee0be54d743f4cf60a888b3b4e19063  /usr/local/bin/aether-server
total 86284
-rwxr-xr-x 1 root root 80634703 Dec  3 14:56 aether-server
-rwxr-xr-x 1 root root  7709448 Dec  3 03:06 cloud-hypervisor
lrwxrwxrwx 1 root root       13 Dec  3 14:56 cloudfield-server -> aether-server
-rwxr-xr-x 1 root root     2606 Dec  3 02:48 linkmon.py
```

## Two machines on main
### Never joined (H)
```
## H 14:56:31: never joined
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1583/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ sudo find /var/lib/cf-host-1583 -printf '%M %u:%g %s %p
'
absent: /var/lib/cf-host-1583
```

### Join, then status, files, unit, hosts row, host list, journals and ss -tnp on both (P, H)
```
## P 14:56:34: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 15:26 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 14:56:34: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1583
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-n33cqm7nrq, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:XnGwtV44...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 14:57:04)

## H 14:57:14: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0
$ sudo find /var/lib/cf-host-1583 -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1583
drwx------ root:root 4096 /var/lib/cf-host-1583/host
-rw------- root:root 111 /var/lib/cf-host-1583/host/link.json
-rw------- root:root 314 /var/lib/cf-host-1583/host/status.json
drwx------ root:root 4096 /var/lib/cf-host-1583/ssh
-rw------- root:root 387 /var/lib/cf-host-1583/ssh/host_ed25519_key
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 14:56:44 UTC; 30s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 474241 (aether-server)
      Tasks: 11 (limit: 35464)
$ journalctl -u aether-host --since @1796309792
2026-12-03T14:56:44.288142+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T14:56:44.332584+00:00 <host> aether-server[474241]: 2026/12/03 14:56:44 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 14:56:43.962|<host>:57928| | SHA256:XnGwtV44...

## P: host list
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-n33cqm7nrq  <host>  joined  0            SHA256:XnGwtV44...  dev (unknown)  2026-12-03T14:56:43Z  2026-12-03T14:56:43Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0

## P: journal lines about hosts since the code was made
2026-12-03T14:56:43.947149+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:43 INFO sshd: a host joined host=host-n33cqm7nrq name="" key=SHA256:XnGwtV44... addr=<host>:57922
2026-12-03T14:56:43.962228+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:43 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:57922
2026-12-03T14:56:44.319122+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:44 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:57928
2026-12-03T14:56:44.335139+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:44 INFO sshd: host reported host=host-n33cqm7nrq memory_bytes=33644113920 cpus=8 kvm=true

## P 14:57:16: connections with <host>
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57942 users:(("aether-server",pid=280852,fd=53))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57928 users:(("aether-server",pid=280852,fd=22))               
count: 2

## H 14:57:17: connections with <primary>
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:57928 <primary>:2222 users:(("aether-server",pid=474241,fd=6))
0      0      <host>:57942 <primary>:2222 users:(("aether-server",pid=474241,fd=7))
count: 2

linkmon active
2026-12-03T14:56:00Z minute n=60 min_ms=0.53 p50_ms=0.64 p99_ms=1.01 max_ms=1.01 over_1s=0
2026-12-03T14:57:00Z minute n=60 min_ms=0.53 p50_ms=0.89 p99_ms=1.54 max_ms=1.54 over_1s=0
drop lines in the log: 0
```

### 35 minutes idle with no session: once a minute on both, then both journals for the window (H, P)
```
## idle from H 1796309838 / P 1796309838 (14:57:19), no session on P or H
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57942 users:(("aether-server",pid=280852,fd=53))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57928 users:(("aether-server",pid=280852,fd=22))               
count: 2
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:57928 <primary>:2222 users:(("aether-server",pid=474241,fd=6))
0      0      <host>:57942 <primary>:2222 users:(("aether-server",pid=474241,fd=7))
count: 2

## H: once a minute (UTC, host status exit, aether-host journal lines since the idle began, status line 1)
14:57:18.954 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
14:58:18.974 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
14:59:18.993 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
15:00:19.012 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:01:19.030 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
15:02:19.051 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:03:19.069 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.4 ms
15:04:19.089 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.1 ms
15:05:19.108 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:06:19.129 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:07:19.149 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
15:08:19.170 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:09:19.190 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:10:19.209 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
15:11:19.228 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.1 ms
15:12:19.248 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.8 ms
15:13:19.267 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:14:19.286 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.3 ms
15:15:19.306 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:16:19.325 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:17:19.345 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:18:19.364 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.3 ms
15:19:19.383 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:20:19.403 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.8 ms
15:21:19.421 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:22:19.440 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.1 ms
15:23:19.458 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.7 ms
15:24:19.478 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.1 ms
15:25:19.497 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.1 ms
15:26:19.516 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.8 ms
15:27:19.540 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.2 ms
15:28:19.564 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.4 ms
15:29:19.582 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:30:19.602 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:31:19.622 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:32:19.641 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.7 ms

## P: once a minute (UTC, connections from <host> to :2222, last_seen_at, host journal lines since the idle began, newest)
14:57:19.343 conns_from_host=2 last_seen_at=14:56:43.962  host_lines_since_start=0 newest=[]
14:58:19.367 conns_from_host=2 last_seen_at=14:57:44.336  host_lines_since_start=0 newest=[]
14:59:19.391 conns_from_host=2 last_seen_at=14:58:46.337  host_lines_since_start=0 newest=[]
15:00:19.414 conns_from_host=2 last_seen_at=14:59:46.337  host_lines_since_start=0 newest=[]
15:01:19.440 conns_from_host=2 last_seen_at=15:00:48.337  host_lines_since_start=0 newest=[]
15:02:19.463 conns_from_host=2 last_seen_at=15:01:50.335  host_lines_since_start=0 newest=[]
15:03:19.486 conns_from_host=2 last_seen_at=15:02:50.335  host_lines_since_start=0 newest=[]
15:04:19.510 conns_from_host=2 last_seen_at=15:03:52.337  host_lines_since_start=0 newest=[]
15:05:19.537 conns_from_host=2 last_seen_at=15:04:54.335  host_lines_since_start=0 newest=[]
15:06:19.561 conns_from_host=2 last_seen_at=15:05:54.336  host_lines_since_start=0 newest=[]
15:07:19.585 conns_from_host=2 last_seen_at=15:06:56.336  host_lines_since_start=0 newest=[]
15:08:19.610 conns_from_host=2 last_seen_at=15:07:58.336  host_lines_since_start=0 newest=[]
15:09:19.636 conns_from_host=2 last_seen_at=15:08:58.337  host_lines_since_start=0 newest=[]
15:10:19.660 conns_from_host=2 last_seen_at=15:10:00.336  host_lines_since_start=0 newest=[]
15:11:19.685 conns_from_host=2 last_seen_at=15:11:02.336  host_lines_since_start=0 newest=[]
15:12:19.710 conns_from_host=2 last_seen_at=15:12:02.337  host_lines_since_start=0 newest=[]
15:13:19.734 conns_from_host=2 last_seen_at=15:13:04.336  host_lines_since_start=0 newest=[]
15:14:19.758 conns_from_host=2 last_seen_at=15:14:06.336  host_lines_since_start=0 newest=[]
15:15:19.782 conns_from_host=2 last_seen_at=15:15:06.337  host_lines_since_start=0 newest=[]
15:16:19.808 conns_from_host=2 last_seen_at=15:16:06.337  host_lines_since_start=0 newest=[]
15:17:19.832 conns_from_host=2 last_seen_at=15:17:06.338  host_lines_since_start=0 newest=[]
15:18:19.857 conns_from_host=2 last_seen_at=15:18:08.336  host_lines_since_start=0 newest=[]
15:19:19.881 conns_from_host=2 last_seen_at=15:19:10.336  host_lines_since_start=0 newest=[]
15:20:19.907 conns_from_host=2 last_seen_at=15:20:12.336  host_lines_since_start=0 newest=[]
15:21:19.933 conns_from_host=2 last_seen_at=15:21:14.335  host_lines_since_start=0 newest=[]
15:22:19.958 conns_from_host=2 last_seen_at=15:22:14.335  host_lines_since_start=0 newest=[]
15:23:19.983 conns_from_host=2 last_seen_at=15:23:14.335  host_lines_since_start=0 newest=[]
15:24:20.008 conns_from_host=2 last_seen_at=15:24:16.336  host_lines_since_start=0 newest=[]
15:25:20.034 conns_from_host=2 last_seen_at=15:25:16.336  host_lines_since_start=0 newest=[]
15:26:20.058 conns_from_host=2 last_seen_at=15:26:16.336  host_lines_since_start=0 newest=[]
15:27:20.084 conns_from_host=2 last_seen_at=15:27:18.337  host_lines_since_start=0 newest=[]
15:28:20.109 conns_from_host=2 last_seen_at=15:27:18.337  host_lines_since_start=0 newest=[]
15:29:20.133 conns_from_host=2 last_seen_at=15:28:20.335  host_lines_since_start=0 newest=[]
15:30:20.158 conns_from_host=2 last_seen_at=15:29:20.335  host_lines_since_start=0 newest=[]
15:31:20.183 conns_from_host=2 last_seen_at=15:30:22.336  host_lines_since_start=0 newest=[]
15:32:20.209 conns_from_host=2 last_seen_at=15:31:24.336  host_lines_since_start=0 newest=[]

## H: aether-host journal during the idle (empty = no line)
-- No entries --

## P: aether-server journal during the idle, lines about hosts (empty = no line)

## P: every aether-server journal line during the idle: count 0

## H 15:33:23: status after the idle
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57942 users:(("aether-server",pid=280852,fd=53))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57928 users:(("aether-server",pid=280852,fd=22))               
count: 2
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:57928 <primary>:2222 users:(("aether-server",pid=474241,fd=6))
0      0      <host>:57942 <primary>:2222 users:(("aether-server",pid=474241,fd=7))
count: 2
```

### One cut of 45 s: iptables on H for P's port 2222 only; 1-s samples trimmed to changes (full in raw/two-main/4-cut.txt)
```
## linkmon before
linkmon active
2026-12-03T15:32:00Z minute n=60 min_ms=0.76 p50_ms=1.05 p99_ms=1.44 max_ms=1.44 over_1s=0
2026-12-03T15:33:00Z minute n=60 min_ms=0.75 p50_ms=1.20 p99_ms=1.42 max_ms=1.42 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT
## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 15:33:33.032
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 15:34:18.513
-P OUTPUT ACCEPT

## H: host status every 1 s (UTC, exit code, journal lines, first line)
15:33:27.322 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 0.9 ms
15:34:01.985 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 14:56:44 UTC, round trip 1.0 ms
15:34:03.005 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 15:34:02 UTC: the primary answered no heartbeat for 30s
15:34:17.286 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 15:34:02 UTC: the primary answered no heartbeat for 30s
15:34:18.305 exit=3 journal_lines_since_start=2 link: unreachable since 2026-12-03 15:34:02 UTC: dial tcp <primary>:2222: i/o timeout
15:34:19.325 exit=3 journal_lines_since_start=2 link: unreachable since 2026-12-03 15:34:02 UTC: dial tcp <primary>:2222: i/o timeout
15:34:20.347 exit=0 journal_lines_since_start=3 link: connected since 2026-12-03 15:34:19 UTC, round trip 0.0 ms
15:35:06.253 exit=0 journal_lines_since_start=3 link: connected since 2026-12-03 15:34:19 UTC, round trip 1.2 ms
## P: every 1 s, trimmed
15:33:27.708 conns_from_host=2 last_seen_at=15:32:26.337  host_lines_since_start=0 newest=[]
15:34:04.610 conns_from_host=2 last_seen_at=15:33:28.336  host_lines_since_start=0 newest=[]
15:34:05.635 conns_from_host=1 last_seen_at=15:33:32.337  host_lines_since_start=2 newest=[15:34:05.318er-server[280852]: 2026/12/03 15:34:05 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:33]
15:34:18.963 conns_from_host=1 last_seen_at=15:33:32.337  host_lines_since_start=2 newest=[15:34:05.318er-server[280852]: 2026/12/03 15:34:05 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:33]
15:34:19.989 conns_from_host=2 last_seen_at=15:33:32.337  host_lines_since_start=4 newest=[15:34:19.419er-server[280852]: 2026/12/03 15:34:19 INFO sshd: host reported host=host-n33cqm7nrq memory_bytes=33644113920 cpus=8 kvm=true]
15:35:06.104 conns_from_host=2 last_seen_at=15:34:29.420  host_lines_since_start=4 newest=[15:34:19.419er-server[280852]: 2026/12/03 15:34:19 INFO sshd: host reported host=host-n33cqm7nrq memory_bytes=33644113920 cpus=8 kvm=true]
## H: aether-host journal
2026-12-03T15:34:02.353023+00:00 <host> aether-server[474241]: 2026/12/03 15:34:02 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=874.600913ms
2026-12-03T15:34:18.242842+00:00 <host> aether-server[474241]: 2026/12/03 15:34:18 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.14102027s
2026-12-03T15:34:19.416893+00:00 <host> aether-server[474241]: 2026/12/03 15:34:19 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T15:34:05.318048+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:05 INFO sshd: closing a host's control connection that answered no heartbeat host=host-n33cqm7nrq grace=30s
2026-12-03T15:34:05.318522+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:05 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:33:32.336Z
2026-12-03T15:34:19.399673+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:19 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:44278
2026-12-03T15:34:19.419157+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:19 INFO sshd: host reported host=host-n33cqm7nrq memory_bytes=33644113920 cpus=8 kvm=true

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:34:19 UTC, round trip 1.3 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T15:34:00Z minute n=60 min_ms=0.47 p50_ms=1.12 p99_ms=1.46 max_ms=1.46 over_1s=0
2026-12-03T15:35:00Z minute n=60 min_ms=0.58 p50_ms=1.04 p99_ms=1.33 max_ms=1.33 over_1s=0
drop lines in the log: 0
```
Times:
```
cut (main): rule in 15:33:33.032, rule out 15:34:18.513 (held 45.481 s)
  last data packet from P on H before the rule: 15:33:32.335 (epoch 1796312012.335497); P last_heard 2026-12-03T15:33:32.336Z
  H unreachable (journal) 2026-12-03T15:34:02.353023+00:00 = last packet + 30.018 s
  first unreachable sample: 15:34:03.005 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 15:34:02 UTC: the primary answered no heartbeat for 30s
  P close line 2026-12-03T15:34:05.318048+00:00 = last_heard + 32.982 s
  H linked again 2026-12-03T15:34:19.416893+00:00 = rule out + 0.904 s; P host connected 2026-12-03T15:34:19.399673+00:00 = rule out + 0.887 s
```

### Restart aether-server on P, then aether-host on H, each timed to connected again (P, H)
```
## P 15:35:15: restart aether-server
restart aether-server at 1796312115.171703453; a client call answers at 1796312115.359313927 (+.187610474 s)
first 'host connected' after: 1796312116.091838 <primary> aether-server[288073]: 2026/12/03 15:35:16 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:52094
P host connected +.920134547 s after the restart command
t0=1796312115.171703453
## H: aether-host journal since the restart (epoch)
1796312115.194203 <host> aether-server[474241]: 2026/12/03 15:35:15 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the control connection closed: EOF" retry=887.827769ms
1796312116.115856 <host> aether-server[474241]: 2026/12/03 15:35:16 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
## H: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:35:16 UTC, round trip 1.1 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0

## H 15:35:47: restart aether-host
restart aether-host at 1796312147.500520073
first 'linked to the primary' after: 1796312147.591522 <host> aether-server[479160]: 2026/12/03 15:35:47 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
H linked +.091001927 s after the restart command
host status exit 0 at +.233207190 s
t0=1796312147.500520073
## P: host lines since the restart (epoch)
1796312147.506359 <primary> aether-server[288073]: 2026/12/03 15:35:47 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:35:46.119Z
1796312147.568848 <primary> aether-server[288073]: 2026/12/03 15:35:47 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:39288
1796312147.593499 <primary> aether-server[288073]: 2026/12/03 15:35:47 INFO sshd: host reported host=host-n33cqm7nrq memory_bytes=33644113920 cpus=8 kvm=true
## H: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:35:47 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-n33cqm7nrq, mode joined
exit 0

## P 15:35:58: connections with <host>
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:39296 users:(("aether-server",pid=288073,fd=53))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:39288 users:(("aether-server",pid=288073,fd=21))               
count: 2
## H: connections with <primary>
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:39288 <primary>:2222 users:(("aether-server",pid=479160,fd=6))
0      0      <host>:39296 <primary>:2222 users:(("aether-server",pid=479160,fd=7))
count: 2

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 15:35:46.120|<host>:39288| | SHA256:XnGwtV44...
```

### Journals since the join: WARN/ERROR kinds, and grep for the new channels (P, H)
```
## H (aether-host) WARN/ERROR kinds, count each
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="dial tcp <primary>:<port>: i/o timeout" retry=<d>
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="the control connection closed: EOF" retry=<d>
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="the primary answered no heartbeat for <d>" retry=<d>
## P (aether-server) WARN/ERROR kinds, count each
      1 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
== journal-h: lines naming the new channels (grep -i -E 'host-down|host-guest|host-stream|down channel|guest stream|tunnel'):
count: 0
== journal-h: disconnect or reconnect lines (H: not reachable|linked to the primary|refused; P: host connected|host disconnected|closing)
2026-12-03T14:56:44.332584+00:00 <host> aether-server[474241]: 2026/12/03 14:56:44 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
2026-12-03T15:34:02.353023+00:00 <host> aether-server[474241]: 2026/12/03 15:34:02 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=874.600913ms
2026-12-03T15:34:18.242842+00:00 <host> aether-server[474241]: 2026/12/03 15:34:18 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.14102027s
2026-12-03T15:34:19.416893+00:00 <host> aether-server[474241]: 2026/12/03 15:34:19 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
2026-12-03T15:35:15.194203+00:00 <host> aether-server[474241]: 2026/12/03 15:35:15 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the control connection closed: EOF" retry=887.827769ms
2026-12-03T15:35:16.115856+00:00 <host> aether-server[474241]: 2026/12/03 15:35:16 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
2026-12-03T15:35:47.591522+00:00 <host> aether-server[479160]: 2026/12/03 15:35:47 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-n33cqm7nrq mode=joined release="dev (unknown)"
== journal-p: lines naming the new channels (grep -i -E 'host-down|host-guest|host-stream|down channel|guest stream|tunnel'):
count: 0
== journal-p: disconnect or reconnect lines (H: not reachable|linked to the primary|refused; P: host connected|host disconnected|closing)
2026-12-03T14:56:43.962228+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:43 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:57922
2026-12-03T14:56:44.319122+00:00 <primary> aether-server[280852]: 2026/12/03 14:56:44 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:57928
2026-12-03T15:34:05.318048+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:05 INFO sshd: closing a host's control connection that answered no heartbeat host=host-n33cqm7nrq grace=30s
2026-12-03T15:34:05.318522+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:05 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:33:32.336Z
2026-12-03T15:34:19.399673+00:00 <primary> aether-server[280852]: 2026/12/03 15:34:19 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:44278
2026-12-03T15:35:15.175660+00:00 <primary> aether-server[280852]: 2026/12/03 15:35:15 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:35:13.420Z
2026-12-03T15:35:16.091838+00:00 <primary> aether-server[288073]: 2026/12/03 15:35:16 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:52094
2026-12-03T15:35:47.506359+00:00 <primary> aether-server[288073]: 2026/12/03 15:35:47 INFO sshd: host disconnected; its link is unreachable host=host-n33cqm7nrq last_heard=2026-12-03T15:35:46.119Z
2026-12-03T15:35:47.568848+00:00 <primary> aether-server[288073]: 2026/12/03 15:35:47 INFO sshd: host connected host=host-n33cqm7nrq release="dev (unknown)" protocol=1 addr=<host>:39288
```

### H leaves; P removes the host row (H, P)
```
## H 15:36:07: leave
$ systemctl disable --now aether-host
Removed "/etc/systemd/system/multi-user.target.wants/aether-host.service".
exit 0
removed /etc/systemd/system/aether-host.service
removed /usr/local/bin/aether-server
removed /usr/local/bin/cloudfield-server
removing /var/lib/cf-host-1583:
/var/lib/cf-host-1583
/var/lib/cf-host-1583/host
/var/lib/cf-host-1583/host/link.json
/var/lib/cf-host-1583/host/status.json
/var/lib/cf-host-1583/ssh
/var/lib/cf-host-1583/ssh/host_ed25519_key
removed /var/lib/cf-host-1583
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ systemctl status aether-host
Unit aether-host.service could not be found.
$ ls /usr/local/bin
cloud-hypervisor
linkmon.py
no /var/lib/cf-host*
linkmon active
2026-12-03T15:35:00Z minute n=60 min_ms=0.58 p50_ms=1.04 p99_ms=1.33 max_ms=1.33 over_1s=0
2026-12-03T15:36:00Z minute n=60 min_ms=0.50 p50_ms=1.15 p99_ms=1.46 max_ms=1.46 over_1s=0
drop lines: 0

## P 15:36:08: remove the host row
$ sudo cloudfield-server host remove host-n33cqm7nrq
Removed host host-n33cqm7nrq (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.
exit 0 at 15:36:08.140
$ sudo cloudfield-server host list
No host has joined this server.
exit 0
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 15:36:05.595|<host>:39288|2026-12-03 15:36:08 | SHA256:XnGwtV44...
```

## One machine on main: baseline (W working, S asleep, C1 and C2 closed, a launch, sleep, wake and close, three restarts)
```
2026-12-03T15:36:12+00:00 main build: commit a4cce67a340dfefff739529590814d3472157bb4, binaries saved to /var/lib/aether/verify/main-bin
2026-12-03T15:36:14+00:00 launched W run-gp8xp0hv6t agent=fake mode=standard task=ticks 5400
2026-12-03T15:36:16+00:00 launched S run-2pdm5212h1 agent=claude mode=enhanced task=demo
2026-12-03T15:36:19+00:00 launched C1 run-dwgkv613gc agent=claude mode=enhanced task=demo
2026-12-03T15:36:21+00:00 launched C2 run-tsbaebspc3 agent=claude mode=enhanced task=demo
2026-12-03T15:36:21+00:00 W matches [Working] after 0s: run-gp8xp0hv6t Working fake standard admin admin ticks 5400 ticks 5400
2026-12-03T15:36:23+00:00 closed C1: session run-dwgkv613gc abandoned
2026-12-03T15:36:23+00:00 closed C2: session run-tsbaebspc3 abandoned
2026-12-03T15:36:23+00:00 C1 matches [Closed] after 0s: run-dwgkv613gc Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T15:36:23+00:00 C2 matches [Closed] after 0s: run-tsbaebspc3 Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T15:36:26+00:00 reopen C2 on main: session run-tsbaebspc3 running 
2026-12-03T15:36:36+00:00 C2 after reopen: run-tsbaebspc3 Working claude enhanced admin admin demo demo
2026-12-03T15:36:37+00:00 C2 matches [Closed] after 0s: run-tsbaebspc3 Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T15:42:03+00:00 S matches [(asleep)] after 0s: run-2pdm5212h1 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T15:42:03+00:00 snapshot before-restarts
2026-12-03T15:43:04+00:00 W matches [Working] after 0s: run-gp8xp0hv6t Working fake standard admin admin ticks 5400 ticks 5400
2026-12-03T15:43:04+00:00 S matches [(asleep)] after 0s: run-2pdm5212h1 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T15:43:04+00:00 snapshot after-restarts
2026-12-03T15:43:04+00:00 BASELINE-DONE
2026-12-03T15:36:38+00:00 launched N run-36zkmf2yyy agent=claude mode=enhanced task=demo
2026-12-03T15:36:43+00:00 N turn ended: run-36zkmf2yyy Waiting claude enhanced admin admin demo demo
2026-12-03T15:42:00+00:00 N matches [(asleep)] after 315s: run-36zkmf2yyy Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T15:42:01+00:00 wake N: session run-36zkmf2yyy needs-attention 
2026-12-03T15:42:01+00:00 N after wake (0s): run-36zkmf2yyy Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T15:42:02+00:00 N matches [Closed] after 0s: run-36zkmf2yyy Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T15:42:03+00:00 snapshot after-drive
2026-12-03T15:42:03+00:00 DRIVE-DONE
```
WARN/ERROR kinds in the main journal:
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

## One machine: update to the branch merged with main, timed start and three restarts
```
2026-12-03T15:43:26+00:00 branch feat/host-channels at 0d192ccd77ac5d73630d38caad4b56a653c2c831 merged with main a4cce67a340dfefff739529590814d3472157bb4 in local branch verify-1583 (never pushed): 9db926c7d19827e34d2d443a17ec97603d61f7e7
2026-12-03T15:43:32+00:00 snapshot before-update
2026-12-03T15:43:32+00:00 server stopped; database copied: total 1472 -rw------- 1 root root 1503232 Dec  3 15:43 aether.db 
2026-12-03T15:43:32+00:00 client binary differs from main's; replaced
2026-12-03T15:44:53+00:00 snapshot after-update
2026-12-03T15:44:53+00:00 UPDATE-DONE
28c1f06df7f464dbe6360a507ef56c85d8fc83d3f930c36a6eec5c67ea74f02c  /var/lib/aether/build/cloudfield/dist/aether-server
ee83aca7922c9ee0701042d475bcd3535e713a87fc037a4c1f48033179a0bd09  /var/lib/aether/build/cloudfield/dist/aether
7c2120d79258ea988f73e178ee6468639ee0be54d743f4cf60a888b3b4e19063  /var/lib/aether/verify/main-bin/aether-server
ab7b285837d181cd6f1817c1b06c726062bf13e401064505f974ba88150d4c14  /var/lib/aether/verify/main-bin/aether
```
## One machine on the branch: W, S, C1 as left; a launch, sleep, wake and close
```
2026-12-03T15:45:04+00:00 snapshot before-drive
2026-12-03T15:45:09+00:00 W working: run-gp8xp0hv6t Working fake standard adm; ticks.log last line then [tick 519 1796312704.070118314] 5 s later [tick 524 1796312709.158638743]
2026-12-03T15:45:09+00:00 S matches [(asleep)] after 0s: run-2pdm5212h1 Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T15:45:10+00:00 wake S: session run-2pdm5212h1 needs-attention 
2026-12-03T15:45:11+00:00 S after wake: run-2pdm5212h1 Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T15:45:11+00:00 C1 matches [Closed] after 0s: run-dwgkv613gc Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T15:45:14+00:00 reopen C1: session run-dwgkv613gc running 
2026-12-03T15:45:24+00:00 C1 after reopen: run-dwgkv613gc Working claude enhanced admin admin demo demo
2026-12-03T15:45:24+00:00 C1 matches [Closed] after 0s: run-dwgkv613gc Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T15:45:26+00:00 launched N run-q0fwx0aeww agent=claude mode=enhanced task=demo
2026-12-03T15:45:31+00:00 N turn ended: run-q0fwx0aeww Waiting claude enhanced admin admin demo demo
2026-12-03T15:50:48+00:00 N matches [(asleep)] after 315s: run-q0fwx0aeww Waiting (asleep) claude enhanced admin admin Reply with exactly t
2026-12-03T15:50:49+00:00 wake N: session run-q0fwx0aeww needs-attention 
2026-12-03T15:50:49+00:00 N after wake (0s): run-q0fwx0aeww Waiting claude enhanced admin admin Reply wit; ssh: awake
2026-12-03T15:50:50+00:00 N matches [Closed] after 0s: run-q0fwx0aeww Closed (asleep) claude enhanced admin admin Reply with exactly th
2026-12-03T15:50:51+00:00 snapshot after-drive
2026-12-03T15:50:51+00:00 DRIVE-DONE
```
WARN/ERROR kinds in the branch journal since the update:
```
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```
Restart timings (main, then branch):
```
main-restart-1 restart client_answers=0.22s recovery_done=0.17s recovery_took=34ms
main-restart-2 restart client_answers=0.19s recovery_done=0.14s recovery_took=30ms
main-restart-3 restart client_answers=0.19s recovery_done=0.14s recovery_took=33ms
branch-first-start start client_answers=0.18s recovery_done=0.11s recovery_took=26ms
branch-restart-1 restart client_answers=0.20s recovery_done=0.13s recovery_took=28ms
branch-restart-2 restart client_answers=0.19s recovery_done=0.13s recovery_took=22ms
branch-restart-3 restart client_answers=0.19s recovery_done=0.13s recovery_took=24ms
```
Schema:
```
schema_version 128
schema_version 128
```

## W and S closed on the branch, so the link idles with no session; branch binary copied to H
```
## P 15:51:10: close the proof's open sessions W and S on the branch, so the link idles with no session
session run-gp8xp0hv6t abandoned
session run-2pdm5212h1 abandoned
ID              STATUS           AGENT   MODE        MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE                                                         TASK
run-kpynm5j4qc  Failed           claude  enhanced    admin   admin                           demo                                                          demo
run-jppyd6e47h  Completed        fake    background  admin   admin                           ticks 3                                                       ticks 3
```
```
28c1f06df7f464dbe6360a507ef56c85d8fc83d3f930c36a6eec5c67ea74f02c  /usr/local/bin/aether-server
28c1f06df7f464dbe6360a507ef56c85d8fc83d3f930c36a6eec5c67ea74f02c  /usr/local/bin/aether-server
total 86340
-rwxr-xr-x 1 root root 80691382 Dec  3 15:51 aether-server
-rwxr-xr-x 1 root root  7709448 Dec  3 03:06 cloud-hypervisor
lrwxrwxrwx 1 root root       13 Dec  3 15:51 cloudfield-server -> aether-server
-rwxr-xr-x 1 root root     2606 Dec  3 02:48 linkmon.py
```

## Two machines on the branch
### Never joined (H)
```
## H 15:51:34: never joined
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1583/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ sudo find /var/lib/cf-host-1583 -printf '%M %u:%g %s %p
'
absent: /var/lib/cf-host-1583
```

### Join, then status, files, unit, hosts row, host list, journals and ss -tnp on both (P, H)
```
## P 15:51:36: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 16:21 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 15:51:36: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1583
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-4z9qtgagkz, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:HzWJ+1/N...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 15:52:06)

## H 15:52:16: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0
$ sudo find /var/lib/cf-host-1583 -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1583
drwx------ root:root 4096 /var/lib/cf-host-1583/host
-rw------- root:root 111 /var/lib/cf-host-1583/host/link.json
-rw------- root:root 314 /var/lib/cf-host-1583/host/status.json
drwx------ root:root 4096 /var/lib/cf-host-1583/ssh
-rw------- root:root 387 /var/lib/cf-host-1583/ssh/host_ed25519_key
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 15:51:46 UTC; 30s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 480122 (aether-server)
      Tasks: 12 (limit: 35464)
$ journalctl -u aether-host --since @1796313095
2026-12-03T15:51:46.795135+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T15:51:46.845179+00:00 <host> aether-server[480122]: 2026/12/03 15:51:46 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 15:36:05.595|<host>:39288|2026-12-03 15:36:08 | SHA256:XnGwtV44...
host-4z9qtgagkz|<host>|joined|2026-12-03 15:51:46|<host>:60758|dev (unknown)|1|2026-12-03 15:51:46.469|<host>:60768| | SHA256:HzWJ+1/N...

## P: host list
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-4z9qtgagkz  <host>  joined  0            SHA256:HzWJ+1/N...  dev (unknown)  2026-12-03T15:51:46Z  2026-12-03T15:51:46Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0

## P: journal lines about hosts since the code was made
2026-12-03T15:51:46.454991+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: a host joined host=host-4z9qtgagkz name="" key=SHA256:HzWJ+1/N... addr=<host>:60758
2026-12-03T15:51:46.468886+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:60758
2026-12-03T15:51:46.828415+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:60768
2026-12-03T15:51:46.848604+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: host reported host=host-4z9qtgagkz memory_bytes=33644113920 cpus=8 kvm=true

## P 15:52:19: connections with <host>
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60768 users:(("aether-server",pid=296614,fd=95))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60780 users:(("aether-server",pid=296614,fd=99))               
count: 2

## H 15:52:19: connections with <primary>
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:60768 <primary>:2222 users:(("aether-server",pid=480122,fd=6))
0      0      <host>:60780 <primary>:2222 users:(("aether-server",pid=480122,fd=7))
count: 2

linkmon active
2026-12-03T15:51:00Z minute n=60 min_ms=0.49 p50_ms=0.59 p99_ms=1.34 max_ms=1.34 over_1s=0
2026-12-03T15:52:00Z minute n=60 min_ms=0.39 p50_ms=0.62 p99_ms=1.32 max_ms=1.32 over_1s=0
drop lines in the log: 0
```

### 35 minutes idle with no session: once a minute on both, then both journals for the window (H, P)
```
## idle from H 1796313140 / P 1796313140 (15:52:21), no session on P or H
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60768 users:(("aether-server",pid=296614,fd=95))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60780 users:(("aether-server",pid=296614,fd=99))               
count: 2
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:60768 <primary>:2222 users:(("aether-server",pid=480122,fd=6))
0      0      <host>:60780 <primary>:2222 users:(("aether-server",pid=480122,fd=7))
count: 2

## H: once a minute (UTC, host status exit, aether-host journal lines since the idle began, status line 1)
15:52:21.104 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
15:53:21.124 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.8 ms
15:54:21.144 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
15:55:21.164 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
15:56:21.183 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
15:57:21.203 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.8 ms
15:58:21.221 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.8 ms
15:59:21.241 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
16:00:21.260 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:01:21.281 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:02:21.301 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:03:21.320 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:04:21.340 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
16:05:21.358 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 0.9 ms
16:06:21.376 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:07:21.397 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:08:21.418 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:09:21.437 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:10:21.457 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:11:21.476 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:12:21.496 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:13:21.521 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
16:14:21.542 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.6 ms
16:15:21.562 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:16:21.584 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
16:17:21.603 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:18:21.624 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:19:21.644 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
16:20:21.665 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:21:21.684 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:22:21.703 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:23:21.724 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
16:24:21.743 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:25:21.765 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.2 ms
16:26:21.784 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms
16:27:21.803 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.3 ms

## P: once a minute (UTC, connections from <host> to :2222, last_seen_at, host journal lines since the idle began, newest)
15:52:21.456 conns_from_host=2 last_seen_at=15:51:46.469  host_lines_since_start=0 newest=[]
15:53:21.480 conns_from_host=2 last_seen_at=15:52:46.849  host_lines_since_start=0 newest=[]
15:54:21.503 conns_from_host=2 last_seen_at=15:53:48.850  host_lines_since_start=0 newest=[]
15:55:21.528 conns_from_host=2 last_seen_at=15:54:50.849  host_lines_since_start=0 newest=[]
15:56:21.552 conns_from_host=2 last_seen_at=15:55:52.848  host_lines_since_start=0 newest=[]
15:57:21.575 conns_from_host=2 last_seen_at=15:56:54.849  host_lines_since_start=0 newest=[]
15:58:21.599 conns_from_host=2 last_seen_at=15:57:54.849  host_lines_since_start=0 newest=[]
15:59:21.622 conns_from_host=2 last_seen_at=15:58:54.849  host_lines_since_start=0 newest=[]
16:00:21.645 conns_from_host=2 last_seen_at=15:59:54.849  host_lines_since_start=0 newest=[]
16:01:21.669 conns_from_host=2 last_seen_at=16:00:56.848  host_lines_since_start=0 newest=[]
16:02:21.694 conns_from_host=2 last_seen_at=16:01:56.848  host_lines_since_start=0 newest=[]
16:03:21.719 conns_from_host=2 last_seen_at=16:02:56.849  host_lines_since_start=0 newest=[]
16:04:21.744 conns_from_host=2 last_seen_at=16:03:58.849  host_lines_since_start=0 newest=[]
16:05:21.768 conns_from_host=2 last_seen_at=16:05:00.850  host_lines_since_start=0 newest=[]
16:06:21.793 conns_from_host=2 last_seen_at=16:06:02.849  host_lines_since_start=0 newest=[]
16:07:21.817 conns_from_host=2 last_seen_at=16:07:04.849  host_lines_since_start=0 newest=[]
16:08:21.842 conns_from_host=2 last_seen_at=16:08:04.850  host_lines_since_start=0 newest=[]
16:09:21.867 conns_from_host=2 last_seen_at=16:09:06.848  host_lines_since_start=0 newest=[]
16:10:21.893 conns_from_host=2 last_seen_at=16:10:06.849  host_lines_since_start=0 newest=[]
16:11:21.918 conns_from_host=2 last_seen_at=16:11:08.850  host_lines_since_start=0 newest=[]
16:12:21.943 conns_from_host=2 last_seen_at=16:12:10.850  host_lines_since_start=0 newest=[]
16:13:21.969 conns_from_host=2 last_seen_at=16:13:10.850  host_lines_since_start=0 newest=[]
16:14:21.996 conns_from_host=2 last_seen_at=16:14:12.849  host_lines_since_start=0 newest=[]
16:15:22.021 conns_from_host=2 last_seen_at=16:15:14.850  host_lines_since_start=0 newest=[]
16:16:22.045 conns_from_host=2 last_seen_at=16:16:14.850  host_lines_since_start=0 newest=[]
16:17:22.069 conns_from_host=2 last_seen_at=16:17:14.851  host_lines_since_start=0 newest=[]
16:18:22.093 conns_from_host=2 last_seen_at=16:18:16.849  host_lines_since_start=0 newest=[]
16:19:22.119 conns_from_host=2 last_seen_at=16:19:16.850  host_lines_since_start=0 newest=[]
16:20:22.142 conns_from_host=2 last_seen_at=16:20:18.850  host_lines_since_start=0 newest=[]
16:21:22.167 conns_from_host=2 last_seen_at=16:21:18.851  host_lines_since_start=0 newest=[]
16:22:22.192 conns_from_host=2 last_seen_at=16:22:20.851  host_lines_since_start=0 newest=[]
16:23:22.217 conns_from_host=2 last_seen_at=16:22:20.851  host_lines_since_start=0 newest=[]
16:24:22.242 conns_from_host=2 last_seen_at=16:23:22.848  host_lines_since_start=0 newest=[]
16:25:22.267 conns_from_host=2 last_seen_at=16:24:24.849  host_lines_since_start=0 newest=[]
16:26:22.291 conns_from_host=2 last_seen_at=16:25:26.848  host_lines_since_start=0 newest=[]
16:27:22.316 conns_from_host=2 last_seen_at=16:26:28.847  host_lines_since_start=0 newest=[]

## H: aether-host journal during the idle (empty = no line)
-- No entries --

## P: aether-server journal during the idle, lines about hosts (empty = no line)

## P: every aether-server journal line during the idle: count 0

## H 16:28:24: status after the idle
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60768 users:(("aether-server",pid=296614,fd=95))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:60780 users:(("aether-server",pid=296614,fd=99))               
count: 2
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:60768 <primary>:2222 users:(("aether-server",pid=480122,fd=6))
0      0      <host>:60780 <primary>:2222 users:(("aether-server",pid=480122,fd=7))
count: 2
```

### One cut of 45 s: iptables on H for P's port 2222 only; 1-s samples trimmed to changes (full in raw/two-branch/4-cut.txt)
```
## linkmon before
linkmon active
2026-12-03T16:27:00Z minute n=60 min_ms=0.71 p50_ms=1.03 p99_ms=1.35 max_ms=1.35 over_1s=0
2026-12-03T16:28:00Z minute n=60 min_ms=0.80 p50_ms=1.20 p99_ms=1.90 max_ms=1.90 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT
## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 16:28:33.855
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 16:29:19.358
-P OUTPUT ACCEPT

## H: host status every 1 s (UTC, exit code, journal lines, first line)
16:28:28.190 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.0 ms
16:29:01.841 exit=0 journal_lines_since_start=0 link: connected since 2026-12-03 15:51:46 UTC, round trip 1.1 ms
16:29:02.863 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 16:29:02 UTC: the primary answered no heartbeat for 30s
16:29:18.163 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 16:29:02 UTC: the primary answered no heartbeat for 30s
16:29:19.181 exit=3 journal_lines_since_start=2 link: unreachable since 2026-12-03 16:29:02 UTC: dial tcp <primary>:2222: i/o timeout
16:29:20.199 exit=0 journal_lines_since_start=3 link: connected since 2026-12-03 16:29:20 UTC, round trip 0.0 ms
16:30:07.102 exit=0 journal_lines_since_start=3 link: connected since 2026-12-03 16:29:20 UTC, round trip 1.0 ms
## P: every 1 s, trimmed
16:28:28.547 conns_from_host=2 last_seen_at=16:27:28.848  host_lines_since_start=0 newest=[]
16:29:04.404 conns_from_host=2 last_seen_at=16:28:30.846  host_lines_since_start=0 newest=[]
16:29:05.429 conns_from_host=1 last_seen_at=16:28:32.846  host_lines_since_start=2 newest=[16:29:04.828er-server[296614]: 2026/12/03 16:29:04 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:28]
16:29:19.778 conns_from_host=1 last_seen_at=16:28:32.846  host_lines_since_start=2 newest=[16:29:04.828er-server[296614]: 2026/12/03 16:29:04 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:28]
16:29:20.803 conns_from_host=2 last_seen_at=16:28:32.846  host_lines_since_start=4 newest=[16:29:20.087er-server[296614]: 2026/12/03 16:29:20 INFO sshd: host reported host=host-4z9qtgagkz memory_bytes=33644113920 cpus=8 kvm=true]
16:30:07.947 conns_from_host=2 last_seen_at=16:29:32.088  host_lines_since_start=4 newest=[16:29:20.087er-server[296614]: 2026/12/03 16:29:20 INFO sshd: host reported host=host-4z9qtgagkz memory_bytes=33644113920 cpus=8 kvm=true]
## H: aether-host journal
2026-12-03T16:29:02.858802+00:00 <host> aether-server[480122]: 2026/12/03 16:29:02 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=921.249096ms
2026-12-03T16:29:18.792557+00:00 <host> aether-server[480122]: 2026/12/03 16:29:18 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.256915129s
2026-12-03T16:29:20.087159+00:00 <host> aether-server[480122]: 2026/12/03 16:29:20 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T16:29:04.828021+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:04 INFO sshd: closing a host's control connection that answered no heartbeat host=host-4z9qtgagkz grace=30s
2026-12-03T16:29:04.828556+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:04 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:28:32.846Z
2026-12-03T16:29:20.063886+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:20 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:42222
2026-12-03T16:29:20.087602+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:20 INFO sshd: host reported host=host-4z9qtgagkz memory_bytes=33644113920 cpus=8 kvm=true

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 16:29:20 UTC, round trip 1.1 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T16:29:00Z minute n=60 min_ms=0.49 p50_ms=0.94 p99_ms=1.69 max_ms=1.69 over_1s=0
2026-12-03T16:30:00Z minute n=60 min_ms=0.59 p50_ms=0.93 p99_ms=1.40 max_ms=1.40 over_1s=0
drop lines in the log: 0
```
Times:
```
cut (branch): rule in 16:28:33.855, rule out 16:29:19.358 (held 45.503 s)
  last data packet from P on H before the rule: 16:28:32.847 (epoch 1796315312.847300); P last_heard 2026-12-03T16:28:32.846Z
  H unreachable (journal) 2026-12-03T16:29:02.858802+00:00 = last packet + 30.012 s
  first unreachable sample: 16:29:02.863 exit=3 journal_lines_since_start=1 link: unreachable since 2026-12-03 16:29:02 UTC: the primary answered no heartbeat for 30s
  P close line 2026-12-03T16:29:04.828021+00:00 = last_heard + 31.982 s
  H linked again 2026-12-03T16:29:20.087159+00:00 = rule out + 0.729 s; P host connected 2026-12-03T16:29:20.063886+00:00 = rule out + 0.706 s
```

### Restart aether-server on P, then aether-host on H, each timed to connected again (P, H)
```
## P 16:30:15: restart aether-server
restart aether-server at 1796315415.617021500; a client call answers at 1796315415.794960892 (+.177939392 s)
first 'host connected' after: 1796315416.198431 <primary> aether-server[310298]: 2026/12/03 16:30:16 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:44082
P host connected +.581409500 s after the restart command
t0=1796315415.617021500
## H: aether-host journal since the restart (epoch)
1796315415.633296 <host> aether-server[480122]: 2026/12/03 16:30:15 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the control connection closed: EOF" retry=556.641598ms
1796315416.227589 <host> aether-server[480122]: 2026/12/03 16:30:16 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
## H: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 16:30:16 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0

## H 16:30:47: restart aether-host
restart aether-host at 1796315447.460010380
first 'linked to the primary' after: 1796315447.522253 <host> aether-server[485004]: 2026/12/03 16:30:47 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
H linked +.062242620 s after the restart command
host status exit 0 at +.232771330 s
t0=1796315447.460010380
## P: host lines since the restart (epoch)
1796315447.464404 <primary> aether-server[310298]: 2026/12/03 16:30:47 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:30:46.229Z
1796315447.503618 <primary> aether-server[310298]: 2026/12/03 16:30:47 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:50352
1796315447.522525 <primary> aether-server[310298]: 2026/12/03 16:30:47 INFO sshd: host reported host=host-4z9qtgagkz memory_bytes=33644113920 cpus=8 kvm=true
## H: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1583
link: connected since 2026-12-03 16:30:47 UTC, round trip 1.3 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-4z9qtgagkz, mode joined
exit 0

## P 16:30:58: connections with <host>
$ sudo ss -tnp state established dst <host> (port 22 left out)
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:50364 users:(("aether-server",pid=310298,fd=22))               
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:50352 users:(("aether-server",pid=310298,fd=14))               
count: 2
## H: connections with <primary>
$ sudo ss -tnp state established dst <primary> (port 22 left out)
0      0      <host>:50352 <primary>:2222 users:(("aether-server",pid=485004,fd=6))
0      0      <host>:50364 <primary>:2222 users:(("aether-server",pid=485004,fd=7))
count: 2

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 15:36:05.595|<host>:39288|2026-12-03 15:36:08 | SHA256:XnGwtV44...
host-4z9qtgagkz|<host>|joined|2026-12-03 15:51:46|<host>:60758|dev (unknown)|1|2026-12-03 16:30:46.230|<host>:50352| | SHA256:HzWJ+1/N...
```

### Journals since the join: WARN/ERROR kinds, and grep for the new channels (P, H)
```
## H (aether-host) WARN/ERROR kinds, count each
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="dial tcp <primary>:<port>: i/o timeout" retry=<d>
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="the control connection closed: EOF" retry=<d>
      1 WARN hostlink: the primary is not reachable primary=<primary>:<port> error="the primary answered no heartbeat for <d>" retry=<d>
## P (aether-server) WARN/ERROR kinds, count each
      1 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
== journal-h: lines naming the new channels (grep -i -E 'host-down|host-guest|host-stream|down channel|guest stream|tunnel'):
count: 0
== journal-h: disconnect or reconnect lines (H: not reachable|linked to the primary|refused; P: host connected|host disconnected|closing)
2026-12-03T15:51:46.845179+00:00 <host> aether-server[480122]: 2026/12/03 15:51:46 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
2026-12-03T16:29:02.858802+00:00 <host> aether-server[480122]: 2026/12/03 16:29:02 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=921.249096ms
2026-12-03T16:29:18.792557+00:00 <host> aether-server[480122]: 2026/12/03 16:29:18 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.256915129s
2026-12-03T16:29:20.087159+00:00 <host> aether-server[480122]: 2026/12/03 16:29:20 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
2026-12-03T16:30:15.633296+00:00 <host> aether-server[480122]: 2026/12/03 16:30:15 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the control connection closed: EOF" retry=556.641598ms
2026-12-03T16:30:16.227589+00:00 <host> aether-server[480122]: 2026/12/03 16:30:16 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
2026-12-03T16:30:47.522253+00:00 <host> aether-server[485004]: 2026/12/03 16:30:47 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-4z9qtgagkz mode=joined release="dev (unknown)"
== journal-p: lines naming the new channels (grep -i -E 'host-down|host-guest|host-stream|down channel|guest stream|tunnel'):
count: 0
== journal-p: disconnect or reconnect lines (H: not reachable|linked to the primary|refused; P: host connected|host disconnected|closing)
2026-12-03T15:51:46.468886+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:60758
2026-12-03T15:51:46.828415+00:00 <primary> aether-server[296614]: 2026/12/03 15:51:46 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:60768
2026-12-03T16:29:04.828021+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:04 INFO sshd: closing a host's control connection that answered no heartbeat host=host-4z9qtgagkz grace=30s
2026-12-03T16:29:04.828556+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:04 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:28:32.846Z
2026-12-03T16:29:20.063886+00:00 <primary> aether-server[296614]: 2026/12/03 16:29:20 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:42222
2026-12-03T16:30:15.620864+00:00 <primary> aether-server[296614]: 2026/12/03 16:30:15 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:30:14.089Z
2026-12-03T16:30:16.198431+00:00 <primary> aether-server[310298]: 2026/12/03 16:30:16 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:44082
2026-12-03T16:30:47.464404+00:00 <primary> aether-server[310298]: 2026/12/03 16:30:47 INFO sshd: host disconnected; its link is unreachable host=host-4z9qtgagkz last_heard=2026-12-03T16:30:46.229Z
2026-12-03T16:30:47.503618+00:00 <primary> aether-server[310298]: 2026/12/03 16:30:47 INFO sshd: host connected host=host-4z9qtgagkz release="dev (unknown)" protocol=1 addr=<host>:50352
```

### H leaves; P removes the host row (H, P)
```
## H 16:31:21: leave
$ systemctl disable --now aether-host
Removed "/etc/systemd/system/multi-user.target.wants/aether-host.service".
exit 0
removed /etc/systemd/system/aether-host.service
removed /usr/local/bin/aether-server
removed /usr/local/bin/cloudfield-server
removing /var/lib/cf-host-1583:
/var/lib/cf-host-1583
/var/lib/cf-host-1583/host
/var/lib/cf-host-1583/host/link.json
/var/lib/cf-host-1583/host/status.json
/var/lib/cf-host-1583/ssh
/var/lib/cf-host-1583/ssh/host_ed25519_key
removed /var/lib/cf-host-1583
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ systemctl status aether-host
Unit aether-host.service could not be found.
$ ls /usr/local/bin
cloud-hypervisor
linkmon.py
no /var/lib/cf-host*
linkmon active
2026-12-03T16:30:00Z minute n=60 min_ms=0.59 p50_ms=0.93 p99_ms=1.40 max_ms=1.40 over_1s=0
2026-12-03T16:31:00Z minute n=60 min_ms=0.46 p50_ms=1.09 p99_ms=1.69 max_ms=1.69 over_1s=0
drop lines: 0

## P 16:31:23: remove the host row
$ sudo cloudfield-server host remove host-4z9qtgagkz
Removed host host-4z9qtgagkz (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.
exit 0 at 16:31:23.541
$ sudo cloudfield-server host list
No host has joined this server.
exit 0
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-n33cqm7nrq|<host>|joined|2026-12-03 14:56:43|<host>:57922|dev (unknown)|1|2026-12-03 15:36:05.595|<host>:39288|2026-12-03 15:36:08 | SHA256:XnGwtV44...
host-4z9qtgagkz|<host>|joined|2026-12-03 15:51:46|<host>:60758|dev (unknown)|1|2026-12-03 16:31:21.524|<host>:50352|2026-12-03 16:31:23 | SHA256:HzWJ+1/N...
```

## Restore P to main and clean up
```
2026-12-03T16:31:32+00:00 database copy and main binaries restored; source at a4cce67a340dfefff739529590814d3472157bb4
2026-12-03T16:33:53+00:00 snapshot after-restore
2026-12-03T16:33:53+00:00 active: active
2026-12-03T16:33:53+00:00 RESTORE-DONE
main-restart-1 restart client_answers=0.22s recovery_done=0.17s recovery_took=34ms
main-restart-2 restart client_answers=0.19s recovery_done=0.14s recovery_took=30ms
main-restart-3 restart client_answers=0.19s recovery_done=0.14s recovery_took=33ms
branch-first-start start client_answers=0.18s recovery_done=0.11s recovery_took=26ms
branch-restart-1 restart client_answers=0.20s recovery_done=0.13s recovery_took=28ms
branch-restart-2 restart client_answers=0.19s recovery_done=0.13s recovery_took=22ms
branch-restart-3 restart client_answers=0.19s recovery_done=0.13s recovery_took=24ms
restore-start start client_answers=0.16s recovery_done=0.00s recovery_took=NOT-FOUND
```
```
machine <primary> at 16:34:12.015359217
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
System time     : 0.000017411 seconds fast of NTP time
Last offset     : +0.000015058 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1583*' 'cfverify*' --all --no-legend
machine <host> at 16:34:13.087330720
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T16:33:00Z minute n=60 min_ms=0.45 p50_ms=0.70 p99_ms=1.36 max_ms=1.36 over_1s=0
2026-12-03T16:34:00Z minute n=60 min_ms=0.49 p50_ms=0.82 p99_ms=1.26 max_ms=1.26 over_1s=0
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
System time     : 0.000000000 seconds slow of NTP time
Last offset     : +0.000002366 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1583*' 'cfverify*' --all --no-legend
```
