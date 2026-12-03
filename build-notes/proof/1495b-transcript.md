# #1495 second proof: transcript

P is the machine primary (the Cloudfield test server), H is host1. Scripts are in /tmp/mm/verify/1495b-scripts; full outputs are in raw/. Addresses are written <primary> and <host>, a join code's secret <secret>, fingerprints shortened.

## Before: both machines (P, H)
Read-only survey of units, iptables, linkmon and clocks.
```
machine <primary> at 12:14:46.722098906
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
System time     : 0.000014534 seconds slow of NTP time
Last offset     : -0.000012986 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1495*' 'cfverify*' --all --no-legend
machine <host> at 12:14:44.822235278
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T12:13:00Z minute n=60 min_ms=0.63 p50_ms=1.13 p99_ms=1.42 max_ms=1.42 over_1s=0
2026-12-03T12:14:00Z minute n=60 min_ms=0.62 p50_ms=1.12 p99_ms=1.60 max_ms=1.60 over_1s=0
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
System time     : 0.000000528 seconds slow of NTP time
Last offset     : -0.000000807 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1495*' 'cfverify*' --all --no-legend
```

## Build and install (P, then H)
On P: origin/feat/host-link merged with origin/main in a local branch, built, the database copied with the server stopped, binaries installed, server started (raw/out/update/).
```
2026-12-03T12:15:14+00:00 branch feat/host-link at e1c463cc4fc7d74d73b6ec5cb4056f63b38ac762 merged with origin/main 56e10bed096dd78c02537fc52b982f91c8df4ea0 in local branch verify-1495b (never pushed): ba83f0d67ba2e44ddb817ba8bf41be7e50a8dc08
2026-12-03T12:15:25+00:00 main-commit file: 10e017a94b0c12d593e17892f5a240383aaa4346; schema before: 127
2026-12-03T12:15:25+00:00 server stopped; database copied: total 1416 -rw------- 1 root root 1445888 Dec  3 12:15 aether.db 
2026-12-03T12:15:25+00:00 NO ANSWER after start
2026-12-03T12:15:25+00:00 schema after: 128; active: active
2026-12-03T12:15:25+00:00 UPDATE-DONE
708b0ee22ef786f0a46bf00cdaa0536dcc17e88b58391c031e8763b72a0d0e06  /var/lib/aether/build/cloudfield/dist/aether-server
0ac234c6144a4bba8db7676f3608e2027cbf1f83e1f0b09bc0b44b512c301fb1  /var/lib/aether/build/cloudfield/dist/aether
f63e5d3f61e17e370fdab287534ff5a0d71f61aae9b7554376cc81cd15924612  /var/lib/aether/verify/main-bin/aether-server
4e1d3def45bf641a82aced1bec89857fd8a99a679bebcfc6b13dbdd99c7ff5bf  /var/lib/aether/verify/main-bin/aether
f63e5d3f61e17e370fdab287534ff5a0d71f61aae9b7554376cc81cd15924612  /usr/local/bin/aether-server
4e1d3def45bf641a82aced1bec89857fd8a99a679bebcfc6b13dbdd99c7ff5bf  /usr/local/bin/aether
```
The same server binary copied to H.
```
708b0ee22ef786f0a46bf00cdaa0536dcc17e88b58391c031e8763b72a0d0e06  /usr/local/bin/aether-server
708b0ee22ef786f0a46bf00cdaa0536dcc17e88b58391c031e8763b72a0d0e06  /usr/local/bin/aether-server
total 86248
-rwxr-xr-x 1 root root 80599217 Dec  3 12:16 aether-server
-rwxr-xr-x 1 root root  7709448 Dec  3 03:06 cloud-hypervisor
lrwxrwxrwx 1 root root       13 Dec  3 12:16 cloudfield-server -> aether-server
-rwxr-xr-x 1 root root     2606 Dec  3 02:48 linkmon.py
aether-server dev (unknown)
```

## Part 1.3: never joined (H)
```
## H 12:17:13: never joined
$ sudo cloudfield-server host status
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/aether/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1495b/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
```

## Part 1.4: a join with a code made for another server (P, H)
```
## P 12:17:16: a join code from a second data directory (another host key, so another server id), naming <primary>:2222
$ sudo cloudfield-server host join-code --config /var/lib/cf-foreign-1495b.conf --address <primary>:2222
join code: dhimcl4piczpxlwveqptjoc5xv-<secret>
(valid for 30 min, until 2026-12-03 12:47 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id dhimcl4piczpxlwveqptjoc5xv
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H: D before
$ sudo find /var/lib/cf-host-1495b -printf '%M %u:%g %s %p
'
absent: /var/lib/cf-host-1495b

## H 12:17:16: host join at a terminal with the foreign code; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495b
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id dhimcl4piczpxlwveqptjoc5xv, as a host: a machine that runs session VMs for it
join? [y/N] y
cloudfield-server: join <primary>:2222: the machine at <primary>:2222 is not the Cloudfield server the join code named (server id dhimcl4piczpxlwveqptjoc5xv)
exit 1

## H 12:17:42: D after
$ sudo find /var/lib/cf-host-1495b -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1495b
drwx------ root:root 4096 /var/lib/cf-host-1495b/ssh

## H: status after
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1495b/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3

## H: is aether-host there?
inactive
0

## P: host journal lines since the step began

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key

## P: remove the second data directory
removing /var/lib/cf-foreign-1495b and /var/lib/cf-foreign-1495b.conf:
/var/lib/cf-foreign-1495b
/var/lib/cf-foreign-1495b.conf
/var/lib/cf-foreign-1495b/aether.db
/var/lib/cf-foreign-1495b/ssh
/var/lib/cf-foreign-1495b/ssh/host_ed25519_key
ls: cannot access '/var/lib/cf-foreign-1495b': No such file or directory
ls: cannot access '/var/lib/cf-foreign-1495b.conf': No such file or directory
```

## Part 1.2: the join (P, H)
The real join into D with the unit; then P's journal is counted for 'its link is unreachable'.
```
## P 12:18:00: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 12:48 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 12:18:00: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495b 
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-ax6afvpzac, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:BNSXLv1M...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 12:18:31)

## H 12:18:41: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:18:11 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0
$ sudo find /var/lib/cf-host-1495b -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1495b
drwx------ root:root 4096 /var/lib/cf-host-1495b/host
-rw------- root:root 111 /var/lib/cf-host-1495b/host/link.json
-rw------- root:root 313 /var/lib/cf-host-1495b/host/status.json
drwx------ root:root 4096 /var/lib/cf-host-1495b/ssh
-rw------- root:root 387 /var/lib/cf-host-1495b/ssh/host_ed25519_key
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 12:18:10 UTC; 32s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 447091 (aether-server)
      Tasks: 13 (limit: 35464)
$ journalctl -u aether-host --since @1796300279
2026-12-03T12:18:10.969117+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T12:18:11.029478+00:00 <host> aether-server[447091]: 2026/12/03 12:18:11 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-ax6afvpzac mode=joined release="dev (unknown)"

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:18:10.625|<host>:57094| | SHA256:BNSXLv1M...

## P: journal lines about hosts since the code was made
2026-12-03T12:18:10.609414+00:00 <primary> aether-server[253122]: 2026/12/03 12:18:10 INFO sshd: a host joined host=host-ax6afvpzac name="" key=SHA256:BNSXLv1M... addr=<host>:57080
2026-12-03T12:18:10.624767+00:00 <primary> aether-server[253122]: 2026/12/03 12:18:10 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:57080
2026-12-03T12:18:11.011752+00:00 <primary> aether-server[253122]: 2026/12/03 12:18:11 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:57094
2026-12-03T12:18:11.032728+00:00 <primary> aether-server[253122]: 2026/12/03 12:18:11 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true
## P: count of 'host disconnected; its link is unreachable' since the code was made: 0

## P: established connections from <host> to :2222
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57100
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57094

linkmon active
2026-12-03T12:17:00Z minute n=60 min_ms=0.43 p50_ms=0.99 p99_ms=1.46 max_ms=1.46 over_1s=0
2026-12-03T12:18:00Z minute n=60 min_ms=0.43 p50_ms=0.98 p99_ms=1.42 max_ms=1.42 over_1s=0
drop lines in the log: 0
```

## Part 1.3: joined before host serve ran (P, H)
```
## P 12:18:55: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 12:48 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 12:18:55: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495b-noserve --no-service
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-6xzebrq6y8, mode joined; the server runs dev (unknown)
keep the link with:
  cloudfield-server host serve --data-dir /var/lib/cf-host-1495b-noserve
this machine's key: SHA256:9Ypsmo4a...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 12:19:25)

## H 12:19:35: status
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b-noserve
link: host serve has not run yet (start it with: sudo systemctl start aether-host)
cloudfield-server: the link to the primary is not connected
exit 3
$ sudo find /var/lib/cf-host-1495b-noserve -printf '%M %u:%g %s %p
'
drwx------ root:root 4096 /var/lib/cf-host-1495b-noserve
drwx------ root:root 4096 /var/lib/cf-host-1495b-noserve/host
-rw------- root:root 111 /var/lib/cf-host-1495b-noserve/host/link.json
drwx------ root:root 4096 /var/lib/cf-host-1495b-noserve/ssh
-rw------- root:root 387 /var/lib/cf-host-1495b-noserve/ssh/host_ed25519_key
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 12:18:10 UTC; 1min 27s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 447091 (aether-server)
      Tasks: 13 (limit: 35464)
$ journalctl -u aether-host --since @1796300333
-- No entries --

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:19:11.033|<host>:57094| | SHA256:BNSXLv1M...
host-6xzebrq6y8|<host>|joined|2026-12-03 12:19:05|<host>:60848|dev (unknown)|1|2026-12-03 12:19:05.343|<host>:60848| | SHA256:9Ypsmo4a...

## P: journal lines about hosts since the code was made
2026-12-03T12:19:05.329658+00:00 <primary> aether-server[253122]: 2026/12/03 12:19:05 INFO sshd: a host joined host=host-6xzebrq6y8 name="" key=SHA256:9Ypsmo4a... addr=<host>:60848
2026-12-03T12:19:05.343118+00:00 <primary> aether-server[253122]: 2026/12/03 12:19:05 INFO sshd: host connected host=host-6xzebrq6y8 release="dev (unknown)" protocol=1 addr=<host>:60848
## P: count of 'host disconnected; its link is unreachable' since the code was made: 0

## P: established connections from <host> to :2222
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57100
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:57094

linkmon active
2026-12-03T12:18:00Z minute n=60 min_ms=0.43 p50_ms=0.98 p99_ms=1.42 max_ms=1.42 over_1s=0
2026-12-03T12:19:00Z minute n=60 min_ms=0.54 p50_ms=1.12 p99_ms=1.63 max_ms=1.63 over_1s=0
drop lines in the log: 0
```

## Part 1.1: cut 1 (H, P)
The rule goes in, 60 s later it comes out. Samples every 1 s; only the lines where the reading changes (and the line before each change) are shown here; all are in raw/cut-1.txt.
```
## cut 1
## linkmon before
linkmon active
2026-12-03T12:18:00Z minute n=60 min_ms=0.43 p50_ms=0.98 p99_ms=1.42 max_ms=1.42 over_1s=0
2026-12-03T12:19:00Z minute n=60 min_ms=0.54 p50_ms=1.12 p99_ms=1.63 max_ms=1.63 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT
## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:18:11 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:20:07.456
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:21:07.586
-P OUTPUT ACCEPT

```
H, host status every 1 s:
```
12:19:59.334 exit=0 link: connected since 2026-12-03 12:18:11 UTC, round trip 1.0 ms
12:20:36.920 exit=0 link: connected since 2026-12-03 12:18:11 UTC, round trip 0.9 ms
12:20:37.936 exit=3 link: unreachable since 2026-12-03 12:20:37 UTC: the primary answered no heartbeat for 30s
12:20:52.165 exit=3 link: unreachable since 2026-12-03 12:20:37 UTC: the primary answered no heartbeat for 30s
12:20:53.180 exit=3 link: unreachable since 2026-12-03 12:20:37 UTC: dial tcp <primary>:2222: i/o timeout
12:21:13.500 exit=3 link: unreachable since 2026-12-03 12:20:37 UTC: dial tcp <primary>:2222: i/o timeout
12:21:14.516 exit=0 link: connected since 2026-12-03 12:21:13 UTC, round trip 0.0 ms
12:21:48.054 exit=0 link: connected since 2026-12-03 12:21:13 UTC, round trip 0.9 ms
```
P, every 1 s (connections from H, last_seen_at, newest host journal line):
```
12:20:01.416 conns_from_host=2 last_seen_at=12:19:11.033 12:19:05.343  newest=[]
12:20:37.146 conns_from_host=2 last_seen_at=12:19:11.033 12:19:05.343  newest=[]
12:20:38.167 conns_from_host=1 last_seen_at=12:20:07.033 12:19:05.343  newest=[12:20:38.011er-server[253122]: 2026/12/03 12:20:38 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:21:12.880 conns_from_host=1 last_seen_at=12:20:07.033 12:19:05.343  newest=[12:20:38.011er-server[253122]: 2026/12/03 12:20:38 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:21:13.901 conns_from_host=1 last_seen_at=12:21:13.895 12:19:05.343  newest=[12:21:13.895er-server[253122]: 2026/12/03 12:21:13 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:47340]
12:21:14.922 conns_from_host=2 last_seen_at=12:21:13.895 12:19:05.343  newest=[12:21:13.919er-server[253122]: 2026/12/03 12:21:13 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
12:21:50.650 conns_from_host=2 last_seen_at=12:21:13.895 12:19:05.343  newest=[12:21:13.919er-server[253122]: 2026/12/03 12:21:13 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
```
H, the last packets carrying data from <primary>:2222 before the cut (ens1 only; the same packets also show on eth0):
```
1796300407.030668 ens1  In  IP <primary>.2222 > <host>.57094: Flags [P.], seq 760:828, ack 757, win 74, options [nop,nop
1796300407.030809 ens1  In  IP <primary>.2222 > <host>.57094: Flags [P.], seq 828:912, ack 757, win 74, options [nop,nop
1796300407.031094 ens1  In  IP <primary>.2222 > <host>.57094: Flags [P.], seq 912:964, ack 877, win 74, options [nop,nop
```
Journals, hosts rows, status after, iptables, linkmon:
```
## H: aether-host journal
2026-12-03T12:20:37.042552+00:00 <host> aether-server[447091]: 2026/12/03 12:20:37 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=930.063581ms
2026-12-03T12:20:52.986250+00:00 <host> aether-server[447091]: 2026/12/03 12:20:52 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.896951535s
2026-12-03T12:21:09.899565+00:00 <host> aether-server[447091]: 2026/12/03 12:21:09 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=3.97477565s
2026-12-03T12:21:13.916393+00:00 <host> aether-server[447091]: 2026/12/03 12:21:13 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-ax6afvpzac mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T12:20:38.011197+00:00 <primary> aether-server[253122]: 2026/12/03 12:20:38 INFO sshd: closing a host's control connection that answered no heartbeat host=host-ax6afvpzac grace=30s
2026-12-03T12:20:38.011197+00:00 <primary> aether-server[253122]: 2026/12/03 12:20:38 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:20:07.033Z
2026-12-03T12:21:13.895103+00:00 <primary> aether-server[253122]: 2026/12/03 12:21:13 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:47340
2026-12-03T12:21:13.919725+00:00 <primary> aether-server[253122]: 2026/12/03 12:21:13 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:21:13.895|<host>:47340| | SHA256:BNSXLv1M...
host-6xzebrq6y8|<host>|joined|2026-12-03 12:19:05|<host>:60848|dev (unknown)|1|2026-12-03 12:19:05.343|<host>:60848| | SHA256:9Ypsmo4a...

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:21:13 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T12:21:00Z minute n=60 min_ms=0.87 p50_ms=1.15 p99_ms=1.61 max_ms=1.61 over_1s=0
2026-12-03T12:22:00Z minute n=60 min_ms=0.52 p50_ms=1.06 p99_ms=1.43 max_ms=1.43 over_1s=0
drop lines in the log: 0
```

## Part 1.1: cut 2 (H, P)
The rule goes in, 60 s later it comes out. Samples every 1 s; only the lines where the reading changes (and the line before each change) are shown here; all are in raw/cut-2.txt.
```
## cut 2
## linkmon before
linkmon active
2026-12-03T12:21:00Z minute n=60 min_ms=0.87 p50_ms=1.15 p99_ms=1.61 max_ms=1.61 over_1s=0
2026-12-03T12:22:00Z minute n=60 min_ms=0.52 p50_ms=1.06 p99_ms=1.43 max_ms=1.43 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT
## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:21:13 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:22:37.376
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:23:37.170
-P OUTPUT ACCEPT

```
H, host status every 1 s:
```
12:22:31.252 exit=0 link: connected since 2026-12-03 12:21:13 UTC, round trip 0.9 ms
12:23:05.795 exit=0 link: connected since 2026-12-03 12:21:13 UTC, round trip 1.0 ms
12:23:06.812 exit=3 link: unreachable since 2026-12-03 12:23:05 UTC: the primary answered no heartbeat for 30s
12:23:21.033 exit=3 link: unreachable since 2026-12-03 12:23:05 UTC: the primary answered no heartbeat for 30s
12:23:22.050 exit=3 link: unreachable since 2026-12-03 12:23:05 UTC: dial tcp <primary>:2222: i/o timeout
12:23:39.319 exit=3 link: unreachable since 2026-12-03 12:23:05 UTC: dial tcp <primary>:2222: i/o timeout
12:23:40.334 exit=0 link: connected since 2026-12-03 12:23:40 UTC, round trip 0.0 ms
12:24:20.992 exit=0 link: connected since 2026-12-03 12:23:40 UTC, round trip 0.8 ms
```
P, every 1 s (connections from H, last_seen_at, newest host journal line):
```
12:22:31.664 conns_from_host=2 last_seen_at=12:22:13.921 12:19:05.343  newest=[]
12:23:07.398 conns_from_host=2 last_seen_at=12:22:13.921 12:19:05.343  newest=[]
12:23:08.418 conns_from_host=1 last_seen_at=12:22:35.922 12:19:05.343  newest=[12:23:07.894er-server[253122]: 2026/12/03 12:23:07 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:23:40.069 conns_from_host=1 last_seen_at=12:22:35.922 12:19:05.343  newest=[12:23:07.894er-server[253122]: 2026/12/03 12:23:07 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:23:41.091 conns_from_host=2 last_seen_at=12:23:40.206 12:19:05.343  newest=[12:23:40.223er-server[253122]: 2026/12/03 12:23:40 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
12:24:20.907 conns_from_host=2 last_seen_at=12:23:40.206 12:19:05.343  newest=[12:23:40.223er-server[253122]: 2026/12/03 12:23:40 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
```
H, the last packets carrying data from <primary>:2222 before the cut (ens1 only; the same packets also show on eth0):
```
1796300555.919007 ens1  In  IP <primary>.2222 > <host>.47340: Flags [P.], seq 404:472, ack 469, win 74, options [nop,nop
1796300555.919007 ens1  In  IP <primary>.2222 > <host>.47340: Flags [P.], seq 472:556, ack 469, win 74, options [nop,nop
1796300555.919926 ens1  In  IP <primary>.2222 > <host>.47340: Flags [P.], seq 556:608, ack 553, win 74, options [nop,nop
```
Journals, hosts rows, status after, iptables, linkmon:
```
## H: aether-host journal
2026-12-03T12:23:05.931687+00:00 <host> aether-server[447091]: 2026/12/03 12:23:05 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=758.816185ms
2026-12-03T12:23:21.702040+00:00 <host> aether-server[447091]: 2026/12/03 12:23:21 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.428659518s
2026-12-03T12:23:38.144341+00:00 <host> aether-server[447091]: 2026/12/03 12:23:38 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=2.047654205s
2026-12-03T12:23:40.220124+00:00 <host> aether-server[447091]: 2026/12/03 12:23:40 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-ax6afvpzac mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T12:23:07.894356+00:00 <primary> aether-server[253122]: 2026/12/03 12:23:07 INFO sshd: closing a host's control connection that answered no heartbeat host=host-ax6afvpzac grace=30s
2026-12-03T12:23:07.894865+00:00 <primary> aether-server[253122]: 2026/12/03 12:23:07 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:22:35.921Z
2026-12-03T12:23:40.206327+00:00 <primary> aether-server[253122]: 2026/12/03 12:23:40 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:36250
2026-12-03T12:23:40.223536+00:00 <primary> aether-server[253122]: 2026/12/03 12:23:40 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:23:40.206|<host>:36250| | SHA256:BNSXLv1M...
host-6xzebrq6y8|<host>|joined|2026-12-03 12:19:05|<host>:60848|dev (unknown)|1|2026-12-03 12:19:05.343|<host>:60848| | SHA256:9Ypsmo4a...

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:23:40 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T12:23:00Z minute n=60 min_ms=0.48 p50_ms=0.99 p99_ms=1.36 max_ms=1.36 over_1s=0
2026-12-03T12:24:00Z minute n=60 min_ms=0.52 p50_ms=0.86 p99_ms=1.16 max_ms=1.16 over_1s=0
drop lines in the log: 0
```

## Part 1.1: cut 3 (H, P)
The rule goes in, 60 s later it comes out. Samples every 1 s; only the lines where the reading changes (and the line before each change) are shown here; all are in raw/cut-3.txt.
```
## cut 3
## linkmon before
linkmon active
2026-12-03T12:23:00Z minute n=60 min_ms=0.48 p50_ms=0.99 p99_ms=1.36 max_ms=1.36 over_1s=0
2026-12-03T12:24:00Z minute n=60 min_ms=0.52 p50_ms=0.86 p99_ms=1.16 max_ms=1.16 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT
## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:23:40 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## H: the cut
cut: iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:24:58.934
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H: the cut ends
uncut: iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP exit 0 at 12:25:59.613
-P OUTPUT ACCEPT

```
H, host status every 1 s:
```
12:24:53.115 exit=0 link: connected since 2026-12-03 12:23:40 UTC, round trip 1.0 ms
12:25:27.659 exit=0 link: connected since 2026-12-03 12:23:40 UTC, round trip 0.9 ms
12:25:28.676 exit=3 link: unreachable since 2026-12-03 12:25:28 UTC: the primary answered no heartbeat for 30s
12:25:43.923 exit=3 link: unreachable since 2026-12-03 12:25:28 UTC: the primary answered no heartbeat for 30s
12:25:44.939 exit=3 link: unreachable since 2026-12-03 12:25:28 UTC: dial tcp <primary>:2222: i/o timeout
12:26:02.218 exit=3 link: unreachable since 2026-12-03 12:25:28 UTC: dial tcp <primary>:2222: i/o timeout
12:26:03.235 exit=0 link: connected since 2026-12-03 12:26:02 UTC, round trip 0.0 ms
12:26:42.865 exit=0 link: connected since 2026-12-03 12:26:02 UTC, round trip 1.1 ms
```
P, every 1 s (connections from H, last_seen_at, newest host journal line):
```
12:24:53.513 conns_from_host=2 last_seen_at=12:24:40.226 12:19:05.343  newest=[]
12:25:30.261 conns_from_host=2 last_seen_at=12:24:40.226 12:19:05.343  newest=[]
12:25:31.281 conns_from_host=1 last_seen_at=12:24:58.225 12:19:05.343  newest=[12:25:31.205er-server[253122]: 2026/12/03 12:25:31 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:26:01.905 conns_from_host=1 last_seen_at=12:24:58.225 12:19:05.343  newest=[12:25:31.205er-server[253122]: 2026/12/03 12:25:31 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:
12:26:02.925 conns_from_host=2 last_seen_at=12:26:02.833 12:19:05.343  newest=[12:26:02.852er-server[253122]: 2026/12/03 12:26:02 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
12:26:42.737 conns_from_host=2 last_seen_at=12:26:02.833 12:19:05.343  newest=[12:26:02.852er-server[253122]: 2026/12/03 12:26:02 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true]
```
H, the last packets carrying data from <primary>:2222 before the cut (ens1 only; the same packets also show on eth0):
```
1796300698.221935 ens1  In  IP <primary>.2222 > <host>.36250: Flags [P.], seq 560:628, ack 625, win 74, options [nop,nop
1796300698.222090 ens1  In  IP <primary>.2222 > <host>.36250: Flags [P.], seq 628:712, ack 625, win 74, options [nop,nop
1796300698.222918 ens1  In  IP <primary>.2222 > <host>.36250: Flags [P.], seq 712:764, ack 745, win 74, options [nop,nop
```
Journals, hosts rows, status after, iptables, linkmon:
```
## H: aether-host journal
2026-12-03T12:25:28.233279+00:00 <host> aether-server[447091]: 2026/12/03 12:25:28 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 30s" retry=995.607409ms
2026-12-03T12:25:44.243652+00:00 <host> aether-server[447091]: 2026/12/03 12:25:44 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.218935024s
2026-12-03T12:26:00.482586+00:00 <host> aether-server[447091]: 2026/12/03 12:26:00 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=2.34042441s
2026-12-03T12:26:02.849144+00:00 <host> aether-server[447091]: 2026/12/03 12:26:02 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-ax6afvpzac mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T12:25:31.205499+00:00 <primary> aether-server[253122]: 2026/12/03 12:25:31 INFO sshd: closing a host's control connection that answered no heartbeat host=host-ax6afvpzac grace=30s
2026-12-03T12:25:31.205976+00:00 <primary> aether-server[253122]: 2026/12/03 12:25:31 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:24:58.224Z
2026-12-03T12:26:02.833193+00:00 <primary> aether-server[253122]: 2026/12/03 12:26:02 INFO sshd: host connected host=host-ax6afvpzac release="dev (unknown)" protocol=1 addr=<host>:47938
2026-12-03T12:26:02.852507+00:00 <primary> aether-server[253122]: 2026/12/03 12:26:02 INFO sshd: host reported host=host-ax6afvpzac memory_bytes=33644113920 cpus=8 kvm=true

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:26:02.833|<host>:47938| | SHA256:BNSXLv1M...
host-6xzebrq6y8|<host>|joined|2026-12-03 12:19:05|<host>:60848|dev (unknown)|1|2026-12-03 12:19:05.343|<host>:60848| | SHA256:9Ypsmo4a...

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:26:02 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T12:25:00Z minute n=60 min_ms=0.41 p50_ms=0.89 p99_ms=1.22 max_ms=1.22 over_1s=0
2026-12-03T12:26:00Z minute n=60 min_ms=0.62 p50_ms=1.12 p99_ms=1.58 max_ms=1.58 over_1s=0
drop lines in the log: 0
```

## Part 1.1: times
```
cut 1: rule in 12:20:07.456; last data packet from P on H 12:20:07.031; P last_heard 12:20:07.033
  H unreachable (journal) 12:20:37.042 = last packet + 30.01 s; first unreachable sample: 12:20:37.936 exit=3 link: unreachable since 2026-12-03 12:20:37 UTC: the primary answered no heartbeat for 30s
  P close line 12:20:38.011 = last_heard + 30.98 s
  rule out 12:21:07.586; H linked 12:21:13.916 (+6.33 s); P host connected 12:21:13.895 (+6.31 s)
cut 2: rule in 12:22:37.376; last data packet from P on H 12:22:35.920; P last_heard 12:22:35.921
  H unreachable (journal) 12:23:05.931 = last packet + 30.01 s; first unreachable sample: 12:23:06.812 exit=3 link: unreachable since 2026-12-03 12:23:05 UTC: the primary answered no heartbeat for 30s
  P close line 12:23:07.894 = last_heard + 31.97 s
  rule out 12:23:37.170; H linked 12:23:40.220 (+3.05 s); P host connected 12:23:40.206 (+3.04 s)
cut 3: rule in 12:24:58.934; last data packet from P on H 12:24:58.223; P last_heard 12:24:58.224
  H unreachable (journal) 12:25:28.233 = last packet + 30.01 s; first unreachable sample: 12:25:28.676 exit=3 link: unreachable since 2026-12-03 12:25:28 UTC: the primary answered no heartbeat for 30s
  P close line 12:25:31.205 = last_heard + 32.98 s
  rule out 12:25:59.613; H linked 12:26:02.849 (+3.24 s); P host connected 12:26:02.833 (+3.22 s)
```

## Part 1.6: one session on P with the host linked (P)
```
2026-12-03T12:27:21+00:00 launched N run-zzppnjsxe9 (claude, enhanced, task demo)
2026-12-03T12:27:21+00:00 N: run-zzppnjsxe9 Working claude enhanced admin admin demo demo
2026-12-03T12:27:26+00:00 N turn ended after 5s: run-zzppnjsxe9 Waiting claude enhanced admin admin demo demo
2026-12-03T12:27:26+00:00 N logs, last 5 lines: user: demo  You are Cloudfield session run-zzppnjsxe9 (role: interactive). Before acting, run the shell command `aether-internal skill` (not a harness skill) for your live identity, capabilities, assignment and rules; `aether-internal status` or aether
2026-12-03T12:27:27+00:00 close: session run-zzppnjsxe9 abandoned 
2026-12-03T12:27:27+00:00 N after close: run-zzppnjsxe9 Closed (asleep) claude enhanced admin admin demo demo
2026-12-03T12:27:27+00:00 WARN/ERROR lines during the drive: 1
2026-12-03T12:27:27+00:00 DRIVE-DONE
```
WARN/ERROR lines during the drive:
```
2026-12-03T12:27:20+00:00 <server> aether-server[253122]: 2026/12/03 12:27:20 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
```

## Part 1.5: host list and host remove (P, H)
```
## P 12:27:53: host list
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-ax6afvpzac  <host>  joined  0            SHA256:BNSXLv1M...  dev (unknown)  2026-12-03T12:18:10Z  2026-12-03T12:27:02Z
host-6xzebrq6y8  <host>  joined  0            SHA256:9Ypsmo4a...  dev (unknown)  2026-12-03T12:19:05Z  2026-12-03T12:19:05Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0

## H: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: connected since 2026-12-03 12:26:02 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
exit 0

## P: host remove of the joined host
$ sudo cloudfield-server host remove host-ax6afvpzac
Removed host host-ax6afvpzac (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.
exit 0 at 12:27:58.670

```
H, host status every 1 s after the remove:
```
12:27:52.889 exit=0 link: connected since 2026-12-03 12:26:02 UTC, round trip 0.8 ms
12:27:57.970 exit=0 link: connected since 2026-12-03 12:26:02 UTC, round trip 0.8 ms
12:27:58.985 exit=3 link: refused since 2026-12-03 12:27:58 UTC: this machine is not a host of this server
12:28:36.597 exit=3 link: refused since 2026-12-03 12:27:58 UTC: this machine is not a host of this server
```
```
## H 12:28:44: status (refused)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b
link: refused since 2026-12-03 12:27:58 UTC: this machine is not a host of this server
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-ax6afvpzac, mode joined
cloudfield-server: the link to the primary is not connected
exit 3

## H: aether-host journal
2026-12-03T12:27:58.866044+00:00 <host> aether-server[447091]: 2026/12/03 12:27:58 WARN hostlink: the primary refused this machine; trying again in a while primary=<primary>:2222 reason="this machine is not a host of this server" retry=5m0s

## P: host journal lines
2026-12-03T12:27:58.853405+00:00 <primary> aether-server[253122]: 2026/12/03 12:27:58 INFO sshd: host disconnected; its link is unreachable host=host-ax6afvpzac last_heard=2026-12-03T12:27:56.852Z

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-ax6afvpzac|<host>|joined|2026-12-03 12:18:10|<host>:57080|dev (unknown)|1|2026-12-03 12:27:56.852|<host>:47938|2026-12-03 12:27:58 | SHA256:BNSXLv1M...
host-6xzebrq6y8|<host>|joined|2026-12-03 12:19:05|<host>:60848|dev (unknown)|1|2026-12-03 12:19:05.343|<host>:60848| | SHA256:9Ypsmo4a...

## P: established connections from <host> to :2222

## P: host list after
$ sudo cloudfield-server host list
ID               NAME                 MODE    SESSION CAP  FINGERPRINT                                         RELEASE        JOINED                LAST SEEN
host-6xzebrq6y8  <host>  joined  0            SHA256:9Ypsmo4a...  dev (unknown)  2026-12-03T12:19:05Z  2026-12-03T12:19:05Z

Whether each host is connected now is unknown from the console: the running server holds it in memory.
exit 0

## P: host remove of the same id again
$ sudo cloudfield-server host remove host-ax6afvpzac
cloudfield-server: host host-ax6afvpzac (<host>) was removed at 2026-12-03T12:27:58Z
exit 1 at 12:28:50.020

## P: host remove of an id that does not exist
$ sudo cloudfield-server host remove host-doesnotexist
cloudfield-server: no host host-doesnotexist: store: not found
exit 1 at 12:28:50.409

## P: host remove of the --no-service host (cleanup)
$ sudo cloudfield-server host remove host-6xzebrq6y8
Removed host host-6xzebrq6y8 (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.
exit 0 at 12:28:50.797

## P: host list at the end
$ sudo cloudfield-server host list
No host has joined this server.
exit 0

## H: status of the --no-service directory
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495b-noserve
link: host serve has not run yet (start it with: sudo systemctl start aether-host)
cloudfield-server: the link to the primary is not connected
exit 3

linkmon active
2026-12-03T12:27:00Z minute n=60 min_ms=0.56 p50_ms=0.90 p99_ms=1.35 max_ms=1.35 over_1s=0
2026-12-03T12:28:00Z minute n=60 min_ms=0.45 p50_ms=0.81 p99_ms=1.80 max_ms=1.80 over_1s=0
drop lines in the log: 0
```

## Cleanup on H
```
$ systemctl disable --now aether-host
Removed "/etc/systemd/system/multi-user.target.wants/aether-host.service".
exit 0
removed /etc/systemd/system/aether-host.service
removed /usr/local/bin/aether-server
removed /usr/local/bin/cloudfield-server
removing /var/lib/cf-host-1495b:
/var/lib/cf-host-1495b
/var/lib/cf-host-1495b/host
/var/lib/cf-host-1495b/host/link.json
/var/lib/cf-host-1495b/host/status.json
/var/lib/cf-host-1495b/ssh
/var/lib/cf-host-1495b/ssh/host_ed25519_key
removed /var/lib/cf-host-1495b
removing /var/lib/cf-host-1495b-noserve:
/var/lib/cf-host-1495b-noserve
/var/lib/cf-host-1495b-noserve/host
/var/lib/cf-host-1495b-noserve/host/link.json
/var/lib/cf-host-1495b-noserve/ssh
/var/lib/cf-host-1495b-noserve/ssh/host_ed25519_key
removed /var/lib/cf-host-1495b-noserve
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ systemctl status aether-host
Unit aether-host.service could not be found.
$ ls /usr/local/bin /var/lib
cloud-hypervisor
linkmon.py
aether
linkmon active
2026-12-03T12:28:00Z minute n=60 min_ms=0.45 p50_ms=0.81 p99_ms=1.80 max_ms=1.80 over_1s=0
2026-12-03T12:29:00Z minute n=60 min_ms=0.53 p50_ms=0.89 p99_ms=1.22 max_ms=1.22 over_1s=0
drop lines: 0
```

## Restore P to main with its database copy
```
2026-12-03T12:29:07+00:00 database copy and main binaries restored; source at 10e017a94b0c12d593e17892f5a240383aaa4346
2026-12-03T12:29:07+00:00 NO ANSWER after start
2026-12-03T12:29:07+00:00 active: active; schema 127; hosts rows 0
2026-12-03T12:29:07+00:00 RESTORE-DONE
f63e5d3f61e17e370fdab287534ff5a0d71f61aae9b7554376cc81cd15924612  /usr/local/bin/aether-server
4e1d3def45bf641a82aced1bec89857fd8a99a679bebcfc6b13dbdd99c7ff5bf  /usr/local/bin/aether
f63e5d3f61e17e370fdab287534ff5a0d71f61aae9b7554376cc81cd15924612  /var/lib/aether/verify/main-bin/aether-server
4e1d3def45bf641a82aced1bec89857fd8a99a679bebcfc6b13dbdd99c7ff5bf  /var/lib/aether/verify/main-bin/aether
```
Note: 'NO ANSWER after start' is my script's fault (an until loop returns its body's last status); the same script's 'cloudfield sessions' answered (raw/out/restore/sessions.txt), and the survey below shows the server active.

## After: both machines
```
machine <primary> at 12:29:26.638735196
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
System time     : 0.000007691 seconds slow of NTP time
Last offset     : -0.000002466 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1495*' 'cfverify*' --all --no-legend
machine <host> at 12:32:08.697580615
$ systemctl is-active linkmon aether-server aether-host spike-host spike-proxy spike-serve
active inactive inactive inactive inactive inactive 
2026-12-03T12:31:00Z minute n=60 min_ms=0.72 p50_ms=0.91 p99_ms=12.29 max_ms=12.29 over_1s=0
2026-12-03T12:32:00Z minute n=60 min_ms=0.71 p50_ms=0.89 p99_ms=6.15 max_ms=6.15 over_1s=0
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
System time     : 0.000000172 seconds slow of NTP time
Last offset     : -0.000004076 seconds
tcpdump: /usr/bin/tcpdump
$ systemctl list-units 'aether-home-*' 'v1495*' 'cfverify*' --all --no-legend
● v1495b-tcp-h.service loaded failed failed /usr/bin/sh /tmp/v1495b-hstep.sh tcpdump 112 /root/v1495b-tcp.txt
```
