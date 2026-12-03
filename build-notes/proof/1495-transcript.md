# #1495 on two test machines: transcript

P = the primary (Cloudfield test server), H = host1 (no Cloudfield before). Addresses are <primary> and <host>, the join code's secret part <secret>, fingerprints shortened to 8 characters. Build: feat/host-link 1cc66e601 merged with origin/main 10e017a94 on P (branch verify-1495, merge 48bc7ed10, clean, never pushed); the same aether-server binary on both machines. H's data directory: /var/lib/cf-host-1495. Scripts: raw/scripts/. Full step logs: raw/out/.

## P: baseline on main and the update (raw/out/baseline, main-drive, update)

```
09:52:08+00:00 rebuilt and installed main at 10e017a94b0c12d593e17892f5a240383aaa4346
09:52:08+00:00 main build: commit 10e017a94b0c12d593e17892f5a240383aaa4346, binaries saved to /var/lib/aether/verify/main-bin
09:52:11+00:00 launched W run-6ma4d8dbtq agent=fake mode=standard task=ticks 5400
09:52:12+00:00 launched S run-8h8hdb2mjb agent=claude mode=enhanced task=demo
09:52:15+00:00 launched C1 run-mt1mg23r2e agent=claude mode=enhanced task=demo
09:52:17+00:00 launched C2 run-zk65pc7718 agent=claude mode=enhanced task=demo
09:52:17+00:00 W matches [Working] after 0s: run-6ma4d8dbtq Working fake standard admin admin ticks 5400 ticks 5400
09:52:19+00:00 closed C1: session run-mt1mg23r2e abandoned
09:52:19+00:00 closed C2: session run-zk65pc7718 abandoned
09:52:19+00:00 C1 matches [Closed] after 0s: run-mt1mg23r2e Closed (asleep) claude enhanced admin admin demo demo
09:52:19+00:00 C2 matches [Closed] after 0s: run-zk65pc7718 Closed (asleep) claude enhanced admin admin demo demo
09:52:22+00:00 reopen C2 on main: session run-zk65pc7718 running 
09:52:32+00:00 C2 after reopen: run-zk65pc7718 Working claude enhanced admin admin demo demo
09:52:32+00:00 C2 matches [Closed] after 0s: run-zk65pc7718 Closed (asleep) claude enhanced admin admin demo demo
09:58:28+00:00 S matches [(asleep)] after 0s: run-8h8hdb2mjb Waiting (asleep) claude enhanced admin admin Reply with exactly t
09:58:29+00:00 snapshot before-restarts
09:59:29+00:00 W matches [Working] after 0s: run-6ma4d8dbtq Working fake standard admin admin ticks 5400 ticks 5400
09:59:29+00:00 S matches [(asleep)] after 0s: run-8h8hdb2mjb Waiting (asleep) claude enhanced admin admin Reply with exactly t
09:59:30+00:00 snapshot after-restarts
09:59:30+00:00 BASELINE-DONE
09:52:34+00:00 launched N run-47cavzqtba agent=claude mode=enhanced task=demo
09:52:39+00:00 N turn ended: run-47cavzqtba Waiting claude enhanced admin admin demo demo
09:58:26+00:00 N matches [(asleep)] after 345s: run-47cavzqtba Waiting (asleep) claude enhanced admin admin Reply with exactly t
09:58:26+00:00 wake N: session run-47cavzqtba needs-attention 
09:58:27+00:00 N after wake (0s): run-47cavzqtba Waiting claude enhanced admin admin Reply wit; ssh: awake
09:58:28+00:00 N matches [Closed] after 0s: run-47cavzqtba Closed (asleep) claude enhanced admin admin Reply with exactly th
09:58:28+00:00 snapshot after-drive
09:58:28+00:00 DRIVE-DONE
09:59:54+00:00 branch feat/host-link at 1cc66e6014067621e71f43395daaa92fed8d4a23 merged with main 10e017a94b0c12d593e17892f5a240383aaa4346 in local branch verify-1495 (never pushed): 48bc7ed10c1429042dafa64c6a59289695866ca2
09:59:59+00:00 snapshot before-update
09:59:59+00:00 server stopped; database copied: total 1404 -rw------- 1 root root 1433600 Dec  3 09:59 aether.db 
10:00:00+00:00 client binary differs from main's; replaced
10:01:21+00:00 snapshot after-update
10:01:21+00:00 UPDATE-DONE
main-restart-1 restart client_answers=0.20s recovery_done=0.14s recovery_took=23ms
main-restart-2 restart client_answers=0.19s recovery_done=0.13s recovery_took=21ms
main-restart-3 restart client_answers=0.18s recovery_done=0.12s recovery_took=20ms
branch-first-start start client_answers=0.16s recovery_done=0.11s recovery_took=23ms
branch-restart-1 restart client_answers=0.19s recovery_done=0.14s recovery_took=29ms
branch-restart-2 restart client_answers=0.19s recovery_done=0.13s recovery_took=20ms
branch-restart-3 restart client_answers=0.17s recovery_done=0.12s recovery_took=22ms
linked-1 restart client_answers=0.18s recovery_done=0.12s recovery_took=29ms
linked-2 restart client_answers=0.17s recovery_done=0.12s recovery_took=28ms
linked-3 restart client_answers=0.18s recovery_done=0.12s recovery_took=22ms
restore-start start client_answers=0.17s recovery_done=0.12s recovery_took=27ms
```

## P to H: the same binary on H

```
6205f5427a6689d89b97db509df15488c1c305895c13b4e8875dc778c85f5912  /usr/local/bin/aether-server
6205f5427a6689d89b97db509df15488c1c305895c13b4e8875dc778c85f5912  /usr/local/bin/aether-server
total 85972
-rwxr-xr-x 1 root root 80315765 Dec  3 10:01 aether-server
-rwxr-xr-x 1 root root  7709448 Dec  3 03:06 cloud-hypervisor
lrwxrwxrwx 1 root root       13 Dec  3 10:01 cloudfield-server -> aether-server
-rwxr-xr-x 1 root root     2606 Dec  3 02:48 linkmon.py
aether-server dev (unknown)
```

## H: host status before any join (never joined)

```
## H: linkmon at the start
linkmon active
2026-12-03T10:00:00Z minute n=60 min_ms=0.51 p50_ms=0.83 p99_ms=1.58 max_ms=1.58 over_1s=0
2026-12-03T10:01:00Z minute n=60 min_ms=0.55 p50_ms=0.64 p99_ms=1.38 max_ms=1.38 over_1s=0
drop lines in the log: 0

## H: never joined
$ sudo cloudfield-server host status
aether-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/aether/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
aether-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no /var/lib/cf-host-1495/host/link.json; run `sudo cloudfield-server host join <address>` first
exit 3
$ ls -la /var/lib/cf-host-1495
ls: cannot access '/var/lib/cf-host-1495': No such file or directory
```

## Steps 1 and 2: join code on P, join on H at a terminal, status, files, both journals, the secret counted

```
## P 10:01:50: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 10:31 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 10:01:52: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-8qpgk3j72y, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:WWjqie+Q...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 10:02:27)

## H: status, unit, journal
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:02:02 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 10:02:02 UTC; 35s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 422094 (aether-server)
      Tasks: 11 (limit: 35464)
     Memory: 8.6M (peak: 9.8M)
        CPU: 40ms
     CGroup: /system.slice/aether-host.service
             └─422094 /usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1495

Dec 03 10:02:02 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
$ journalctl -u aether-host --since @1796292109
2026-12-03T10:02:02+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T10:02:02+00:00 <host> aether-server[422094]: 2026/12/03 10:02:02 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"

## H: what the join wrote
drwx------ 700 root:root 4096 /var/lib/cf-host-1495
drwx------ 700 root:root 4096 /var/lib/cf-host-1495/ssh
-rw------- 600 root:root 387 /var/lib/cf-host-1495/ssh/host_ed25519_key
absent /var/lib/cf-host-1495/ssh/host_ed25519_key.pub
drwx------ 700 root:root 4096 /var/lib/cf-host-1495/host
-rw------- 600 root:root 111 /var/lib/cf-host-1495/host/link.json
-rw------- 600 root:root 312 /var/lib/cf-host-1495/host/status.json
-rw-r--r-- 644 root:root 390 /etc/systemd/system/aether-host.service
$ find /var/lib/cf-host-1495
/var/lib/cf-host-1495
/var/lib/cf-host-1495/host
/var/lib/cf-host-1495/host/link.json
/var/lib/cf-host-1495/host/status.json
/var/lib/cf-host-1495/ssh
/var/lib/cf-host-1495/ssh/host_ed25519_key
$ cat /var/lib/cf-host-1495/host/link.json
{
  "primary": "<primary>:2222",
  "server_id": "7alouzseon7lupftqn7civ4eoh",
  "host_id": "host-8qpgk3j72y"
}
$ cat /var/lib/cf-host-1495/host/status.json
{
  "state": "connected",
  "since": "2026-12-03T10:02:02.664330319Z",
  "round_trip_ms": 0.9,
  "mode": "joined",
  "primary_release": "dev (unknown)",
  "primary": "<primary>:2222",
  "server_id": "7alouzseon7lupftqn7civ4eoh",
  "host_id": "host-8qpgk3j72y",
  "updated_at": "2026-12-03T10:02:37.654966675Z"
}
$ cat /etc/systemd/system/aether-host.service
[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1495
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
$ systemctl is-enabled aether-host
enabled
$ ssh-keygen -lf /var/lib/cf-host-1495/ssh/host_ed25519_key
256 SHA256:WWjqie+Q...  (ED25519)

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:02:02|<host>:42752| | SHA256:WWjqie+Q...

## P: journal lines about hosts since the code was made
2026-12-03T10:02:02+00:00 <primary> aether-server[206563]: 2026/12/03 10:02:02 INFO sshd: a host joined host=host-8qpgk3j72y name="" key=SHA256:WWjqie+Q... addr=<host>:42738
2026-12-03T10:02:02+00:00 <primary> aether-server[206563]: 2026/12/03 10:02:02 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:42738
2026-12-03T10:02:02+00:00 <primary> aether-server[206563]: 2026/12/03 10:02:02 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:02:02.309Z
2026-12-03T10:02:02+00:00 <primary> aether-server[206563]: 2026/12/03 10:02:02 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:42752
2026-12-03T10:02:02+00:00 <primary> aether-server[206563]: 2026/12/03 10:02:02 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true

## P: established connections from <host> to :2222
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:42752
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:42760

## the code's secret part, counted on both machines (after the ps sampler ended)
secret in files under /var/lib/cf-host-1495 (grep -r): 0 files
secret in the unit file: 0
secret in H's journal (this boot, all units, 48664 lines): 0
secret in ps samples during the join: 0 of 364 samples; samples showing a host join: 368
/root/.bash_history: absent
/root/.sh_history: absent
/home/cf/.bash_history: absent
secret in P's aether-server journal since the proof began (5 lines): 0
secret in the database files: 0

linkmon active
2026-12-03T10:02:00Z minute n=60 min_ms=0.51 p50_ms=0.74 p99_ms=1.37 max_ms=1.37 over_1s=0
2026-12-03T10:03:00Z minute n=60 min_ms=0.52 p50_ms=0.79 p99_ms=1.51 max_ms=1.51 over_1s=0
drop lines in the log: 0
```

## P: one machine with the host linked (drive: W, S, C1, N)

```
10:03:20+00:00 snapshot before-drive
10:03:25+00:00 W working: run-6ma4d8dbtq Working fake standard adm; ticks.log last line then [tick 657 1796292199.176809038] 5 s later [tick 663 1796292205.289076704]
10:03:25+00:00 S matches [(asleep)] after 0s: run-8h8hdb2mjb Waiting (asleep) claude enhanced admin admin Reply with exactly t
10:03:26+00:00 wake S: session run-8h8hdb2mjb needs-attention 
10:03:27+00:00 S after wake: run-8h8hdb2mjb Waiting claude enhanced admin admin Reply wit; ssh: awake
10:03:27+00:00 C1 matches [Closed] after 0s: run-mt1mg23r2e Closed (asleep) claude enhanced admin admin demo demo
10:03:29+00:00 reopen C1: session run-mt1mg23r2e running 
10:03:39+00:00 C1 after reopen: run-mt1mg23r2e Working claude enhanced admin admin demo demo
10:03:40+00:00 C1 matches [Closed] after 0s: run-mt1mg23r2e Closed (asleep) claude enhanced admin admin demo demo
10:03:42+00:00 launched N run-ae8j4bcxvt agent=claude mode=enhanced task=demo
10:03:47+00:00 N turn ended: run-ae8j4bcxvt Waiting claude enhanced admin admin demo demo
10:09:18+00:00 N matches [(asleep)] after 330s: run-ae8j4bcxvt Waiting (asleep) claude enhanced admin admin Reply with exactly t
10:09:19+00:00 wake N: session run-ae8j4bcxvt needs-attention 
10:09:20+00:00 N after wake (0s): run-ae8j4bcxvt Waiting claude enhanced admin admin Reply wit; ssh: awake
10:09:20+00:00 N matches [Closed] after 0s: run-ae8j4bcxvt Closed (asleep) claude enhanced admin admin Reply with exactly th
10:09:21+00:00 snapshot after-drive
10:09:21+00:00 DRIVE-DONE
WARN/ERROR lines, main:
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
WARN/ERROR lines, branch with host linked:
WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
member collab, cloudfield sessions:
ID  STATUS  AGENT  MODE  MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE  TASK
exit 0
```

## Step 4: three timed P restarts with the host linked, then a restart of aether-host on H

```
## P: three timed restarts with the host linked (raw/out/timings.txt, raw/out/linked/steps.log)
linked-1 restart client_answers=0.18s recovery_done=0.12s recovery_took=29ms
linked-2 restart client_answers=0.17s recovery_done=0.12s recovery_took=28ms
linked-3 restart client_answers=0.18s recovery_done=0.12s recovery_took=22ms

## H 10:11:02: restart aether-host
$ sudo systemctl restart aether-host
exit 0 at 10:11:03

## H: host status every 5 s through all four restarts
10:09:42 exit=0 link: connected since 2026-12-03 10:02:02 UTC, round trip 0.8 ms
10:09:47 exit=0 link: connected since 2026-12-03 10:09:43 UTC, round trip 0.0 ms
10:09:52 exit=0 link: connected since 2026-12-03 10:09:43 UTC, round trip 0.7 ms
10:09:57 exit=0 link: connected since 2026-12-03 10:09:43 UTC, round trip 0.7 ms
10:10:02 exit=0 link: connected since 2026-12-03 10:09:43 UTC, round trip 0.6 ms
10:10:07 exit=0 link: connected since 2026-12-03 10:10:04 UTC, round trip 0.0 ms
10:10:12 exit=0 link: connected since 2026-12-03 10:10:04 UTC, round trip 0.8 ms
10:10:17 exit=0 link: connected since 2026-12-03 10:10:04 UTC, round trip 0.8 ms
10:10:22 exit=0 link: connected since 2026-12-03 10:10:04 UTC, round trip 1.1 ms
10:10:27 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.0 ms
10:10:32 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.9 ms
10:10:37 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.8 ms
10:10:42 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.8 ms
10:10:47 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 1.0 ms
10:10:52 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.8 ms
10:10:57 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 0.7 ms
10:11:02 exit=0 link: connected since 2026-12-03 10:10:27 UTC, round trip 1.2 ms
10:11:07 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.0 ms
10:11:12 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.8 ms
10:11:17 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.8 ms
10:11:22 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:11:27 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.9 ms
10:11:32 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.8 ms

## H: aether-host journal
2026-12-03T10:09:43+00:00 <host> aether-server[422094]: 2026/12/03 10:09:43 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the bulk connection closed: EOF" retry=537.431771ms
2026-12-03T10:09:43+00:00 <host> aether-server[422094]: 2026/12/03 10:09:43 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"
2026-12-03T10:10:03+00:00 <host> aether-server[422094]: 2026/12/03 10:10:03 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the control connection closed: EOF" retry=1.188090803s
2026-12-03T10:10:04+00:00 <host> aether-server[422094]: 2026/12/03 10:10:04 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"
2026-12-03T10:10:23+00:00 <host> aether-server[422094]: 2026/12/03 10:10:23 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the bulk connection closed: EOF" retry=3.509206719s
2026-12-03T10:10:27+00:00 <host> aether-server[422094]: 2026/12/03 10:10:27 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"
2026-12-03T10:11:03+00:00 <host> systemd[1]: Stopping aether-host.service - Cloudfield host: this machine's link to its Cloudfield server...
2026-12-03T10:11:03+00:00 <host> systemd[1]: aether-host.service: Deactivated successfully.
2026-12-03T10:11:03+00:00 <host> systemd[1]: Stopped aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T10:11:03+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T10:11:03+00:00 <host> aether-server[424135]: 2026/12/03 10:11:03 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T10:09:43+00:00 <primary> aether-server[206563]: 2026/12/03 10:09:43 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:09:42.678Z
2026-12-03T10:09:43+00:00 <primary> aether-server[213526]: 2026/12/03 10:09:43 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:45872
2026-12-03T10:09:43+00:00 <primary> aether-server[213526]: 2026/12/03 10:09:43 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T10:10:03+00:00 <primary> aether-server[213526]: 2026/12/03 10:10:03 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:10:01.938Z
2026-12-03T10:10:04+00:00 <primary> aether-server[213782]: 2026/12/03 10:10:04 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:40708
2026-12-03T10:10:04+00:00 <primary> aether-server[213782]: 2026/12/03 10:10:04 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T10:10:23+00:00 <primary> aether-server[213782]: 2026/12/03 10:10:23 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:10:22.798Z
2026-12-03T10:10:27+00:00 <primary> aether-server[213967]: 2026/12/03 10:10:27 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:60038
2026-12-03T10:10:27+00:00 <primary> aether-server[213967]: 2026/12/03 10:10:27 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true
2026-12-03T10:11:03+00:00 <primary> aether-server[213967]: 2026/12/03 10:11:03 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:11:01.333Z
2026-12-03T10:11:03+00:00 <primary> aether-server[213967]: 2026/12/03 10:11:03 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:53798
2026-12-03T10:11:03+00:00 <primary> aether-server[213967]: 2026/12/03 10:11:03 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true

## P: hosts row
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:11:29|<host>:53798| | SHA256:WWjqie+Q...

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:11:03 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0

## H: at boot (a reboot was not run)
$ systemctl is-enabled aether-host
enabled
$ systemctl cat aether-host
# /etc/systemd/system/aether-host.service
[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1495
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
a reboot was not run

linkmon active
2026-12-03T10:10:00Z minute n=60 min_ms=0.42 p50_ms=0.73 p99_ms=4.38 max_ms=4.38 over_1s=0
2026-12-03T10:11:00Z minute n=60 min_ms=0.48 p50_ms=0.60 p99_ms=1.12 max_ms=1.12 over_1s=0
drop lines in the log: 0
```

## Step 3: a 90 s cut of port 2222 only, sampled every 5 s on both machines

```
## linkmon before
linkmon active
2026-12-03T10:10:00Z minute n=60 min_ms=0.42 p50_ms=0.73 p99_ms=4.38 max_ms=4.38 over_1s=0
2026-12-03T10:11:00Z minute n=60 min_ms=0.48 p50_ms=0.60 p99_ms=1.12 max_ms=1.12 over_1s=0
drop lines in the log: 0
## iptables before
-P OUTPUT ACCEPT

## H 10:11:58: the cut
$ sudo iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP
exit 0 at 10:11:59
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP

## H 10:13:29: the cut ends
$ sudo iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP
exit 0 at 10:13:30
-P OUTPUT ACCEPT

## H: host status every 5 s (UTC, exit code, first line)
10:11:43 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:11:48 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.8 ms
10:11:53 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:11:58 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:03 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:08 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:13 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:18 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:23 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:28 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:33 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:38 exit=0 link: connected since 2026-12-03 10:11:03 UTC, round trip 0.7 ms
10:12:43 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: the primary answered no heartbeat for 42s
10:12:48 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: the primary answered no heartbeat for 42s
10:12:53 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: the primary answered no heartbeat for 42s
10:12:58 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:03 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:08 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:13 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:18 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:23 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:28 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:33 exit=3 link: unreachable since 2026-12-03 10:12:41 UTC: dial tcp <primary>:2222: i/o timeout
10:13:38 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:13:43 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:13:48 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:13:53 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 1.0 ms
10:13:58 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 1.0 ms
10:14:03 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 1.3 ms
10:14:08 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:14:13 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:14:18 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:14:23 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:14:28 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:14:33 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:14:38 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:14:43 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:14:48 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:14:53 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:14:58 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 1.0 ms
10:15:03 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:15:08 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:15:13 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.6 ms
10:15:18 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.6 ms
10:15:23 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
10:15:28 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:15:33 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:15:38 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
10:15:43 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:15:48 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:15:53 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:15:59 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms

## P: every 5 s (UTC, connections from <host> to :2222, last_seen_at, newest host journal line)
10:11:43 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:11:48 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:11:53 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:11:58 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:03 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:08 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:13 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:18 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:23 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:28 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:33 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:38 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:43 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:48 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:54 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:12:59 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:04 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:09 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:14 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:19 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:24 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:29 conns_from_host=2 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:34 conns_from_host=1 last_seen_at=2026-12-03 10:11:29  newest=[]
10:13:39 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:13:44 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:13:49 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:13:54 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:13:59 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:04 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:09 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:14 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:19 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:24 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:29 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:34 conns_from_host=2 last_seen_at=2026-12-03 10:13:35  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:39 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:44 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:49 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:54 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:14:59 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:04 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:09 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:14 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:19 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:24 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:29 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:34 conns_from_host=2 last_seen_at=2026-12-03 10:14:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:39 conns_from_host=2 last_seen_at=2026-12-03 10:15:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:44 conns_from_host=2 last_seen_at=2026-12-03 10:15:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:49 conns_from_host=2 last_seen_at=2026-12-03 10:15:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:54 conns_from_host=2 last_seen_at=2026-12-03 10:15:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]
10:15:59 conns_from_host=2 last_seen_at=2026-12-03 10:15:36  newest=[2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true]

## H: aether-host journal
2026-12-03T10:12:41+00:00 <host> aether-server[424135]: 2026/12/03 10:12:41 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the primary answered no heartbeat for 42s" retry=807.588469ms
2026-12-03T10:12:56+00:00 <host> aether-server[424135]: 2026/12/03 10:12:56 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=1.497106164s
2026-12-03T10:13:13+00:00 <host> aether-server[424135]: 2026/12/03 10:13:13 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=2.663538582s
2026-12-03T10:13:31+00:00 <host> aether-server[424135]: 2026/12/03 10:13:31 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="dial tcp <primary>:2222: i/o timeout" retry=4.84720543s
2026-12-03T10:13:36+00:00 <host> aether-server[424135]: 2026/12/03 10:13:36 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-8qpgk3j72y mode=joined release="dev (unknown)"

## P: host journal lines
2026-12-03T10:13:35+00:00 <primary> aether-server[213967]: 2026/12/03 10:13:35 INFO sshd: host connected host=host-8qpgk3j72y release="dev (unknown)" protocol=1 addr=<host>:59456
2026-12-03T10:13:36+00:00 <primary> aether-server[213967]: 2026/12/03 10:13:36 INFO sshd: host reported host=host-8qpgk3j72y memory_bytes=33644113920 cpus=8 kvm=true

## P: hosts row
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:15:36|<host>:59456| | SHA256:WWjqie+Q...

## H: status now
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0

## iptables after
-P OUTPUT ACCEPT
## linkmon after
linkmon active
2026-12-03T10:15:00Z minute n=60 min_ms=0.53 p50_ms=0.76 p99_ms=1.52 max_ms=1.52 over_1s=0
2026-12-03T10:16:00Z minute n=60 min_ms=0.54 p50_ms=0.77 p99_ms=1.30 max_ms=1.30 over_1s=0
drop lines in the log: 0
```

## The unreachable state in full (a second, 50 s cut)

```
$ sudo iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP
exit 0 at 10:21:56
-P OUTPUT ACCEPT
-A OUTPUT -d <primary>/32 -p tcp -m tcp --dport 2222 -j DROP
## H 10:22:46: 50 s into the cut
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: unreachable since 2026-12-03 10:22:37 UTC: the primary answered no heartbeat for 42s
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-tye50z406n, mode joined
aether-server: the link to the primary is not connected
exit 3
$ sudo iptables -D OUTPUT -d <primary> -p tcp --dport 2222 -j DROP
exit 0 at 10:22:47
-P OUTPUT ACCEPT
## H 10:23:07: 20 s after
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:22:49 UTC, round trip 1.0 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-tye50z406n, mode joined
exit 0
linkmon active
2026-12-03T10:22:00Z minute n=60 min_ms=0.43 p50_ms=0.84 p99_ms=2.03 max_ms=2.03 over_1s=0
2026-12-03T10:23:00Z minute n=60 min_ms=0.51 p50_ms=0.80 p99_ms=1.21 max_ms=1.21 over_1s=0
drop lines in the log: 0
```

## A second host serve with the same data directory while the unit runs

```
## H 10:16:46: status before
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0

## H: a second host serve, same data directory, 60 s
$ sudo timeout 60 cloudfield-server host serve --data-dir /var/lib/cf-host-1495   (while aether-host.service runs)
2026/12/03 10:16:46 WARN hostlink: the primary refused this machine; trying again in a while primary=<primary>:2222 reason="another machine is connected with this host's key" retry=5m0s
exit 124
$ journalctl -u aether-host --since @1796293006
-- No entries --

## H 10:17:47: status right after
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0

## H 10:18:02: status 15 s later
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:13:36 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0

## P: host journal lines
2026-12-03T10:16:46+00:00 <primary> aether-server[213967]: 2026/12/03 10:16:46 WARN sshd: a second machine connected with a host's key host=host-8qpgk3j72y addr=<host>:39320

## P: hosts row
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:17:40|<host>:59456| | SHA256:WWjqie+Q...

linkmon active
2026-12-03T10:17:00Z minute n=60 min_ms=0.45 p50_ms=0.73 p99_ms=2.07 max_ms=2.07 over_1s=0
2026-12-03T10:18:00Z minute n=60 min_ms=0.48 p50_ms=0.68 p99_ms=1.33 max_ms=1.33 over_1s=0
drop lines in the log: 0
```

## Step 5: refusals

```
## P 10:18:09: a fresh join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 10:48 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H: the code pasted where the address goes
$ sudo cloudfield-server host join <secret-bearing code>
aether-server: that is the join code, not the server's address: give the host:port `cloudfield-server host join-code` printed, and paste the code when asked
exit 1
CHECK the output holds the code's secret: 0 lines

## H: a code naming another server id (qalouzseon7lupftqn7civ4eoh..., the first character of P's id changed; random secret) at a terminal, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495-pin
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id qalouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
aether-server: join <primary>:2222: the machine at <primary>:2222 is not the Cloudfield server the join code named (server id qalouzseon7lupftqn7civ4eoh)
exit 1
ls: cannot access '/var/lib/cf-host-1495-pin/host': No such file or directory
/var/lib/cf-host-1495-pin:
total 12
drwx------  3 root root 4096 Dec  3 10:18 .
drwxr-xr-x 49 root root 4096 Dec  3 10:18 ..
drwx------  2 root root 4096 Dec  3 10:18 ssh

/var/lib/cf-host-1495-pin/ssh:
total 12
drwx------ 2 root root 4096 Dec  3 10:18 .
drwx------ 3 root root 4096 Dec  3 10:18 ..
-rw------- 1 root root  387 Dec  3 10:18 host_ed25519_key

## P: host journal lines

## H: status (still linked)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:13:36 UTC, round trip 0.9 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
exit 0
```

## Step 6: removal, the refused state, the key deleted

```
## P 10:18:44: hosts row before
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:18:40|<host>:59456| | SHA256:WWjqie+Q...

## P: removal with the server stopped (no host.remove handler)
$ sudo systemctl stop aether-server
exit 0 at 10:18:45
$ sudo sqlite3 /var/lib/aether/aether.db "UPDATE hosts SET removed_at = <now ns> WHERE id = 'host-8qpgk3j72y'"
exit 0
$ sudo systemctl start aether-server
exit 0 at 10:18:45
a client call answers at 10:18:46

## H: host status every 5 s
10:18:39 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:18:44 exit=0 link: connected since 2026-12-03 10:13:36 UTC, round trip 0.7 ms
10:18:49 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:18:54 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:18:59 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:04 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:09 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:14 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:19 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:24 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:29 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:34 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:39 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:44 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:49 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:54 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:19:59 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
10:20:04 exit=3 link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server

## H 10:20:17: status (refused)
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: refused since 2026-12-03 10:18:46 UTC: this machine is not a host of this server
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-8qpgk3j72y, mode joined
aether-server: the link to the primary is not connected
exit 3

## H: aether-host journal
2026-12-03T10:18:45+00:00 <host> aether-server[424135]: 2026/12/03 10:18:45 WARN hostlink: the primary is not reachable primary=<primary>:2222 error="the bulk connection closed: EOF" retry=811.866666ms
2026-12-03T10:18:46+00:00 <host> aether-server[424135]: 2026/12/03 10:18:46 WARN hostlink: the primary refused this machine; trying again in a while primary=<primary>:2222 reason="this machine is not a host of this server" retry=5m0s

## P: host journal lines
2026-12-03T10:18:45+00:00 <primary> aether-server[213967]: 2026/12/03 10:18:45 INFO sshd: host disconnected; its link is unreachable host=host-8qpgk3j72y last_heard=2026-12-03T10:18:44.028Z

## P: hosts row after
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:18:44|<host>:59456|2026-12-03 10:18:45 | SHA256:WWjqie+Q...

## H: delete the key, as docs/machines.md says
$ sudo rm /var/lib/cf-host-1495/ssh/host_ed25519_key
exit 0
total 8
drwx------ 2 root root 4096 Dec  3 10:20 .
drwx------ 4 root root 4096 Dec  3 10:02 ..
```

## Step 6: re-join with a new key

```
## P 10:20:23: a join code
$ sudo cloudfield-server host join-code --address <primary>:2222
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 10:50 UTC, 5 attempts; it replaces any earlier code)
this server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh
on the new machine, as root, run this and paste the code when it asks:
  sudo cloudfield-server host join <primary>:2222
exit 0

## H 10:20:25: host join at a terminal; the code typed at the hidden prompt, then y
$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1495
join code from `cloudfield-server host join-code` on the server, input hidden: 
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: a machine that runs session VMs for it
join? [y/N] y
joined as host host-tye50z406n, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
this machine's key: SHA256:a/svwCb0...
keep it: a super admin compares it with the key the server holds for this host before turning this machine on
exit 0
## (done 10:21:00)

## H: status, unit, journal
$ sudo cloudfield-server host status --data-dir /var/lib/cf-host-1495
link: connected since 2026-12-03 10:20:35 UTC, round trip 0.8 ms
server: <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, release dev (unknown)
this machine: host host-tye50z406n, mode joined
exit 0
$ systemctl status aether-host
● aether-host.service - Cloudfield host: this machine's link to its Cloudfield server
     Loaded: loaded (/etc/systemd/system/aether-host.service; enabled; preset: enabled)
     Active: active (running) since Thu 2026-12-03 10:20:35 UTC; 35s ago
       Docs: https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
   Main PID: 428340 (aether-server)
      Tasks: 13 (limit: 35464)
     Memory: 8.5M (peak: 9.7M)
        CPU: 39ms
     CGroup: /system.slice/aether-host.service
             └─428340 /usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1495

Dec 03 10:20:35 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
$ journalctl -u aether-host --since @1796293223
2026-12-03T10:20:35+00:00 <host> systemd[1]: Stopping aether-host.service - Cloudfield host: this machine's link to its Cloudfield server...
2026-12-03T10:20:35+00:00 <host> systemd[1]: aether-host.service: Deactivated successfully.
2026-12-03T10:20:35+00:00 <host> systemd[1]: Stopped aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T10:20:35+00:00 <host> systemd[1]: Started aether-host.service - Cloudfield host: this machine's link to its Cloudfield server.
2026-12-03T10:20:35+00:00 <host> aether-server[428340]: 2026/12/03 10:20:35 INFO hostlink: linked to the primary primary=<primary>:2222 host=host-tye50z406n mode=joined release="dev (unknown)"

## H: what the join wrote
drwx------ 700 root:root 4096 /var/lib/cf-host-1495
drwx------ 700 root:root 4096 /var/lib/cf-host-1495/ssh
-rw------- 600 root:root 387 /var/lib/cf-host-1495/ssh/host_ed25519_key
absent /var/lib/cf-host-1495/ssh/host_ed25519_key.pub
drwx------ 700 root:root 4096 /var/lib/cf-host-1495/host
-rw------- 600 root:root 111 /var/lib/cf-host-1495/host/link.json
-rw------- 600 root:root 314 /var/lib/cf-host-1495/host/status.json
-rw-r--r-- 644 root:root 390 /etc/systemd/system/aether-host.service
$ find /var/lib/cf-host-1495
/var/lib/cf-host-1495
/var/lib/cf-host-1495/host
/var/lib/cf-host-1495/host/link.json
/var/lib/cf-host-1495/host/status.json
/var/lib/cf-host-1495/ssh
/var/lib/cf-host-1495/ssh/host_ed25519_key
$ cat /var/lib/cf-host-1495/host/link.json
{
  "primary": "<primary>:2222",
  "server_id": "7alouzseon7lupftqn7civ4eoh",
  "host_id": "host-tye50z406n"
}
$ cat /var/lib/cf-host-1495/host/status.json
{
  "state": "connected",
  "since": "2026-12-03T10:20:35.692447874Z",
  "round_trip_ms": 0.769,
  "mode": "joined",
  "primary_release": "dev (unknown)",
  "primary": "<primary>:2222",
  "server_id": "7alouzseon7lupftqn7civ4eoh",
  "host_id": "host-tye50z406n",
  "updated_at": "2026-12-03T10:21:10.681827535Z"
}
$ cat /etc/systemd/system/aether-host.service
[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1495
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
$ systemctl is-enabled aether-host
enabled
$ ssh-keygen -lf /var/lib/cf-host-1495/ssh/host_ed25519_key
256 SHA256:a/svwCb0...  (ED25519)

## P: hosts rows
id | name | mode | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-8qpgk3j72y|<host>|joined|2026-12-03 10:02:02|<host>:42738|dev (unknown)|1|2026-12-03 10:18:44|<host>:59456|2026-12-03 10:18:45 | SHA256:WWjqie+Q...
host-tye50z406n|<host>|joined|2026-12-03 10:20:35|<host>:38706|dev (unknown)|1|2026-12-03 10:20:35|<host>:38714| | SHA256:a/svwCb0...

## P: journal lines about hosts since the code was made
2026-12-03T10:20:35+00:00 <primary> aether-server[217445]: 2026/12/03 10:20:35 INFO sshd: a host joined host=host-tye50z406n name="" key=SHA256:a/svwCb0... addr=<host>:38706
2026-12-03T10:20:35+00:00 <primary> aether-server[217445]: 2026/12/03 10:20:35 INFO sshd: host connected host=host-tye50z406n release="dev (unknown)" protocol=1 addr=<host>:38706
2026-12-03T10:20:35+00:00 <primary> aether-server[217445]: 2026/12/03 10:20:35 INFO sshd: host disconnected; its link is unreachable host=host-tye50z406n last_heard=2026-12-03T10:20:35.335Z
2026-12-03T10:20:35+00:00 <primary> aether-server[217445]: 2026/12/03 10:20:35 INFO sshd: host connected host=host-tye50z406n release="dev (unknown)" protocol=1 addr=<host>:38714
2026-12-03T10:20:35+00:00 <primary> aether-server[217445]: 2026/12/03 10:20:35 INFO sshd: host reported host=host-tye50z406n memory_bytes=33644113920 cpus=8 kvm=true

## P: established connections from <host> to :2222
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:38720
0      0      [::ffff:<primary>]:2222 [::ffff:<host>]:38714

## the code's secret part, counted on both machines (after the ps sampler ended)
secret in files under /var/lib/cf-host-1495 (grep -r): 0 files
secret in the unit file: 0
secret in H's journal (this boot, all units, 50024 lines): 0
secret in ps samples during the join: 0 of 367 samples; samples showing a host join: 367
/root/.bash_history: absent
/root/.sh_history: absent
/home/cf/.bash_history: absent
secret in P's aether-server journal since the proof began (5 lines): 0
secret in the database files: 0

linkmon active
2026-12-03T10:20:00Z minute n=60 min_ms=0.47 p50_ms=0.73 p99_ms=1.09 max_ms=1.09 over_1s=0
2026-12-03T10:21:00Z minute n=60 min_ms=0.45 p50_ms=0.79 p99_ms=1.11 max_ms=1.11 over_1s=0
drop lines in the log: 0
```

## Step 7: on P, the server's data directory is refused

```
$ sudo cloudfield-server host join <primary>:2222 --no-service
aether-server: /var/lib/aether holds aether.db: it is a Cloudfield server's data directory, and a host cannot use it; join from a machine that is not a server, or name another directory with --data-dir
exit 1
$ ls -la /var/lib/aether/ssh /var/lib/aether/host
total 8
drwx------  2 root root   30 Dec  3 05:47 .
drwx------ 27 root root 4096 Dec  3 10:18 ..
-rw-------  1 root root  387 Dec  3 05:47 host_ed25519_key
ls: cannot access '/var/lib/aether/host': No such file or directory
```

## H: clean-up

```
$ systemctl disable --now aether-host
Removed "/etc/systemd/system/multi-user.target.wants/aether-host.service".
exit 0
removed /etc/systemd/system/aether-host.service
removed /usr/local/bin/aether-server
removed /usr/local/bin/cloudfield-server
removing /var/lib/cf-host-1495:
/var/lib/cf-host-1495
/var/lib/cf-host-1495/host
/var/lib/cf-host-1495/host/link.json
/var/lib/cf-host-1495/host/status.json
/var/lib/cf-host-1495/ssh
/var/lib/cf-host-1495/ssh/host_ed25519_key
removed /var/lib/cf-host-1495
removing /var/lib/cf-host-1495-pin:
/var/lib/cf-host-1495-pin
/var/lib/cf-host-1495-pin/ssh
/var/lib/cf-host-1495-pin/ssh/host_ed25519_key
removed /var/lib/cf-host-1495-pin
$ iptables -S OUTPUT
-P OUTPUT ACCEPT
$ systemctl status aether-host
Unit aether-host.service could not be found.
$ ls /usr/local/bin /var/lib
cloud-hypervisor
linkmon.py
aether
linkmon active
2026-12-03T10:22:00Z minute n=60 min_ms=0.43 p50_ms=0.84 p99_ms=2.03 max_ms=2.03 over_1s=0
2026-12-03T10:23:00Z minute n=60 min_ms=0.51 p50_ms=0.80 p99_ms=1.21 max_ms=1.21 over_1s=0
drop lines: 0
```

## P: restore to main

```
10:23:17+00:00 database copy and main binaries restored; source at 10e017a94b0c12d593e17892f5a240383aaa4346
10:23:28+00:00 snapshot after-restore
10:23:28+00:00 active: active
10:23:28+00:00 RESTORE-DONE
restore-start start client_answers=0.17s recovery_done=0.12s recovery_took=27ms
W ticks.log: tick 1858 1796293420.619880566
N (run-ae8j4bcxvt) in restored database: 0
N leftovers: 
warnings since restore:
2026/12/03 10:23:17 WARN vm runtime: build the browser's disk image=aether/browser:test error="runtime: save image aether/browser:test: Error response from daemon: No such image: aether/browser:test"
session run-6ma4d8dbtq abandoned
session run-8h8hdb2mjb abandoned
ID              STATUS           AGENT   MODE        MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE                                                         TASK
run-kyhwcza9zz  Closed (asleep)  claude  enhanced    admin   admin                           Reply with exactly the word pong and nothing else; do not...  demo
run-pz8eyab4x0  Closed (asleep)  fake    standard    admin   admin                           ticks 5400                                                    ticks 5400
run-h130dvmge0  Closed (asleep)  claude  enhanced    admin   admin                           demo                                                          demo
active
ID  STATUS  AGENT  MODE  MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE  TASK
exit 0
active
active
10e017a94b0c12d593e17892f5a240383aaa4346
  verify-1472
  verify-1477
  verify-1495
  verify-1516
  verify-1517
```
