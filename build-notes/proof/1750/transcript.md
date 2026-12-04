# Two-machine proof of #1750: transcript

P is `<primary>` (the Cloudfield test server), H is `<host>` (host1). Every
time is UTC from the machine named. Scripts: `raw/scripts/` (run from the
lead's sandbox through `hh.sh` for H and `scripts2/h.sh` for P). Full
outputs are under `raw/`; this file quotes them.

## Build (P, raw/p-build.txt)

```
main d9ee08081831f8986f550dbdce8c0ff203e48840; branch 5805f69fbc1b964c3ddf1e8f7ef1565ffe9b39c4; merge base 6216167d05316b298a0e0bc777c924bb7d4f27bc
merged: verify-1750 at e76be4f0662f08298a43678157cf4b87d22b7a83
 15 files changed, 667 insertions(+), 229 deletions(-)
c878c559...  v1750/main/aether-server
2276ddef...  v1750/branch/aether-server
8092b3a2...  main-bin/aether-server        (main 27ccd4be6, what P ran before)
server stopped; database copied: ... aether.db  -> /var/lib/aether/verify/db-1750-before
main d9ee08081 started; client answers +0.26 s; active active; schema 128; hosts 0
```

P ran main d9ee08081 for the whole proof (the branch changes only the host
side and the `host` usage text). H got main's server first, then the merge
build e76be4f06 (raw/copy-bin.txt has both checksums on H).

Before: raw/survey-before-h.txt, raw/survey-before-p.txt. H: systemd 255
(255.4-1ubuntu8.19), `service-watchdogs: yes`, no Cloudfield, aether.slice
active and empty, iptables OUTPUT policy ACCEPT only, linkmon active with 0
`drop` lines.

## A. Upgrade path (raw/a/)

### A1-A2. H joins P on main's build (raw/a/2-join.txt)

```
H$ sudo cloudfield-server host join <primary>:2222 --data-dir /var/lib/cf-host-1750
join code from `cloudfield-server host join-code` on the server, input hidden:
this machine joins the Cloudfield server at <primary>:2222, server id 7alouzseon7lupftqn7civ4eoh, as a host: ...
join? [y/N] y
joined as host host-tarbc8b3pm, mode joined; the server runs dev (unknown)
started aether-host.service, which keeps the link (/etc/systemd/system/aether-host.service)
exit 0

H$ systemctl list-unit-files 'aether-host*'
aether-host-freeze.service static  -
aether-host.service        enabled enabled
aether-host-freeze.timer   static  -

H$ systemctl cat aether-host-freeze.timer
[Unit] ... StartLimitIntervalSec=0
[Timer]
OnActiveSec=30s
AccuracySec=50ms

H$ systemctl show aether-host -p WatchdogUSec -p TimeoutStopUSec -p Restart
Restart=always
TimeoutStopUSec=1min 30s
WatchdogUSec=0

H$ systemctl list-timers --all | grep aether
Fri 2026-12-04 04:52:55 UTC   28s -   - aether-host-freeze.timer  aether-host-freeze.service
```

The timer was pushed back every 2 s (`NextElapseUSecMonotonic` +2 s per
2-s sample, LEFT 29 s every time), with four systemd lines per push
(`Deactivated`, `Stopped`, `Stopping`, `Started aether-host-freeze.timer`).

### A3. Branch build with /etc/systemd/system read-only (raw/a/3-ro-upgrade.txt)

```
H$ echo 0 > /sys/fs/cgroup/aether.slice/cgroup.freeze      (so a freeze by the old timer shows)
H$ sudo mount -o bind,ro /etc/systemd/system /etc/systemd/system
H$ touch /etc/systemd/system/v1750-probe
touch: cannot touch '/etc/systemd/system/v1750-probe': Read-only file system
H$ (branch binary installed) sudo systemctl restart aether-host     at 04:52:47.681
04:52:47.713274 aether-server[580757]: aether-server: serversetup: write /etc/systemd/system/aether-host.service: open /etc/systemd/system/aether-host.service: read-only file system
04:52:47.713502 systemd[1]: aether-host.service: Main process exited, code=exited, status=1/FAILURE
04:52:47.713573 systemd[1]: aether-host.service: Failed with result 'exit-code'.
04:52:52.831991 systemd[1]: aether-host.service: Scheduled restart job, restart counter is at 1.
... the same three lines every 5.25 s, 8 restarts in 45 s ...
04:53:17.656290 systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
04:53:17.677007 aether-server[580838]: INFO hostfreeze: frozen detail="{\"at\":\"2026-12-04T04:53:17.669411182Z\",\"by\":\"stopped\",\"event\":\"frozen\"}"
```

The old timer's last push was 04:52:47.597 (its last `Started` line); it
fired 30.06 s later. State 4 s and 45 s after the restart:

```
4 s:  aether-host-freeze.timer LoadState=loaded ActiveState=active SubState=waiting
45 s: aether-host-freeze.timer LoadState=loaded ActiveState=active SubState=elapsed LastTriggerUSec=Fri 2026-12-04 04:53:17 UTC
      aether.slice freeze=1 frozen 1
      /etc/systemd/system: aether-host-freeze.service, aether-host-freeze.timer, aether-host.service (main's, unchanged, 04:51)
```

Then `systemctl stop aether-host` (so no restart ran before the mount was
gone) and `sudo umount /etc/systemd/system`.

### A4. Branch build, mount gone (raw/a/4-upgrade.txt)

```
H$ sudo systemctl restart aether-host     at 04:53:34.796
04:53:34.805140 systemd[1]: Started aether-host.service ...
04:53:34.822387 systemd[1]: Stopped aether-host-freeze.timer ...
04:53:34.986247 aether-server[581035]: INFO hostfreeze: frozen ... "by":"agent-start"
04:53:34.986517 aether-server[581035]: aether-server: aether-host.service runs host serve without its watchdog; exiting so systemd starts it again under /etc/systemd/system/aether-host.service
04:53:34.997826 systemd[1]: aether-host.service: Failed with result 'exit-code'.
04:53:34.998005 systemd[1]: aether-host.service: Triggering OnFailure= dependencies.
04:53:35.018741 aether-server[581102]: INFO hostfreeze: frozen ... "by":"stopped"
04:53:40.082076 systemd[1]: aether-host.service: Scheduled restart job, restart counter is at 9.
04:53:40.165444 aether-server[581117]: INFO hostlink: linked to the primary ...
Scheduled restart lines since the restart: 1

H$ ls -l /etc/systemd/system | grep aether-host
-rw-r--r-- 1 root root  278 Dec  4 04:51 aether-host-freeze.service
-rw-r--r-- 1 root root  560 Dec  4 04:53 aether-host.service
H$ systemctl cat aether-host.service
[Unit] ... OnFailure=aether-host-freeze.service
[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/cf-host-1750
Restart=always
RestartSec=5s
TimeoutStopSec=5s
WatchdogSec=30s
WatchdogSignal=SIGKILL
ExecStopPost=/usr/bin/systemctl start --no-block aether-host-freeze.service
H$ systemctl show aether-host -p WatchdogUSec -p TimeoutStopUSec -p Restart -p NRestarts
Restart=always
TimeoutStopUSec=5s
WatchdogUSec=30s
NRestarts=9          (8 from A3's failed starts, 1 from this upgrade)
H$ systemctl cat aether-host-freeze.timer
No files found for aether-host-freeze.timer.
H$ systemctl show aether-host-freeze.timer -p LoadState -p ActiveState
LoadState=not-found
ActiveState=inactive
H$ systemctl list-timers --all | grep -c aether
0
H$ cloudfield-server host status --data-dir /var/lib/cf-host-1750
link: connected since 2026-12-04 04:53:40 UTC, round trip 1.1 ms     exit 0
```

## B. Freezes (raw/b/B/<case>-<run>/, table raw/b-table.md)

Each run (hstep.sh `bcase`): wait until `host status` exits 0, thaw
aether.slice by hand (`echo 0 > cgroup.freeze`; the scratch unit
`v1750-scratch`, `sleep infinity`, runs in it), then sample
`cgroup.freeze` and `cgroup.events` every 0.2 s (freeze.txt), `host status`
every 1 s (status.txt), and tcpdump the packets carrying data from
`<primary>:2222` (tcp.txt). "Last answered heartbeat" is the last such
packet before the action. Cases:

1. `iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP`, removed after 70 s;
2. the same, `systemctl daemon-reload` 10 s after the cut;
3. the same, `systemctl daemon-reexec` 10 s after the cut;
4. `systemctl kill -s STOP --kill-whom=main aether-host`, link fine;
5. the same, `daemon-reload` 10 s after;
6a. `systemctl kill -s KILL --kill-whom=main aether-host`;
6b. `systemctl stop aether-host`, `systemctl start aether-host` 20 s later;
7. `systemctl restart aether-host`, link fine, 72 s of samples;
8. SIGSTOP as in 4, then `systemctl restart aether-host` 3 s later.

Case 2, run 1 (raw/b/B/2-1/journal.txt):

```
action (cut) 05:00:13.581; daemon-reload began 05:00:23.585, returned 05:00:23.733, exit 0
05:00:41.780684 aether-server[596276]: WARN hostlink: the primary is not reachable ... error="the primary answered no heartbeat for 30s"
05:00:41.831423 systemd[1]: aether-host.service: Watchdog timeout (limit 30s)!
05:00:41.831488 systemd[1]: aether-host.service: Killing process 596276 (aether-server) with signal SIGKILL.
05:00:41.833884 systemd[1]: aether-host.service: Main process exited, code=killed, status=9/KILL
05:00:41.842632 systemd[1]: Starting aether-host-freeze.service - Cloudfield host: freeze the session VMs...
05:00:41.843400 systemd[1]: aether-host.service: Failed with result 'watchdog'.
05:00:41.843559 systemd[1]: aether-host.service: Triggering OnFailure= dependencies.
05:00:41.864005 aether-server[602049]: INFO hostfreeze: frozen ... "at":"2026-12-04T05:00:41.858043608Z","by":"stopped"
05:00:47.082001 systemd[1]: aether-host.service: Scheduled restart job, restart counter is at 13.
05:00:47.118191 aether-server[602367]: INFO hostfreeze: frozen ... "by":"agent-start"
05:01:02.157165 aether-server[602367]: WARN hostlink: the primary is not reachable ... error="dial tcp <primary>:2222: i/o timeout"
05:01:24.450062 aether-server[602367]: INFO hostlink: linked to the primary ...
```

Last P packet 05:00:11.76; first `freeze=1` sample 05:00:41.98 (30.21 s).
Case 3 (reexec) and case 5 (SIGSTOP + reload) have the same lines; case 5
begins with `Sent signal SIGSTOP to main process ... on client request`.

Case 6a, run 1: `Sent signal SIGKILL ...` 05:21:56.483, `Failed with result
'signal'`, `Triggering OnFailure=`, freeze `by stopped` at 05:21:56.511,
restart 5 s later. Case 6b, run 1: `Stopping aether-host.service` 05:24:37.201,
`Starting aether-host-freeze.service` 05:24:37.213, freeze at 05:24:37.230;
no restart until the `systemctl start` 20 s later.

Case 7, run 1 (raw/b/B/7-1/journal.txt):

```
05:27:17.923857 systemd[1]: Stopping aether-host.service ...
05:27:17.937467 systemd[1]: Starting aether-host-freeze.service ...
05:27:17.939828 systemd[1]: Started aether-host.service ...
05:27:17.965488 aether-server[690026]: INFO hostfreeze: frozen ... "by":"stopped"
05:27:17.969161 aether-server[690028]: INFO hostfreeze: frozen ... "by":"agent-start"
05:27:18.009756 aether-server[690028]: INFO hostlink: linked to the primary ...
```

freeze.txt: `freeze=1` from 0.08 s after the restart to the last sample 71 s
later, in each of the three runs; no sample read 0 after the first 1.

Case 8, run 1: `Sent signal SIGSTOP` 05:31:43.647; restart began
05:31:46.649; `Stopping aether-host.service` 05:31:46.654; `Deactivated
successfully` 05:31:46.679 (25 ms: the stopped process ended on the stop
signal at once, no `TimeoutStopSec` wait); freeze `by stopped` at
05:31:46.694.

Table (raw/b-table.md, made by analyze.sh; samples every 0.2 s, so a
sample time is up to about 0.2 s after the write):

| run | last P packet | first freeze=1 sample | freeze - last packet (s) | freeze - action (s) | `Watchdog timeout` - last packet (s) | kills | freeze service runs | restarts |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1-1 | 04:54:46.16 | 04:55:16.48 | 30.32 | 28.62 | 30.16 | 1 | 1 | 1 |
| 1-2 | 04:56:34.67 | 04:57:05.05 | 30.38 | 28.62 | 30.15 | 1 | 1 | 1 |
| 1-3 | 04:58:23.15 | 04:58:53.40 | 30.25 | 28.39 | 30.18 | 1 | 1 | 1 |
| 2-1 | 05:00:11.76 | 05:00:41.98 | 30.21 | 28.40 | 30.06 | 1 | 1 | 1 |
| 2-2 | 05:02:00.45 | 05:02:30.77 | 30.32 | 28.62 | 30.13 | 1 | 1 | 1 |
| 2-3 | 05:03:49.10 | 05:04:19.55 | 30.45 | 28.83 | 30.23 | 1 | 1 | 1 |
| 3-1 | 05:05:37.84 | 05:06:08.10 | 30.26 | 28.80 | 30.07 | 1 | 1 | 1 |
| 3-2 | 05:07:27.68 | 05:07:57.92 | 30.23 | 30.05 | 30.14 | 1 | 1 | 1 |
| 3-3 | 05:09:14.74 | 05:09:44.86 | 30.12 | 28.41 | 30.09 | 1 | 1 | 1 |
| 4-1 | 05:11:03.09 | 05:11:33.43 | 30.34 | 28.40 | 30.24 | 1 | 1 | 1 |
| 4-2 | 05:12:52.66 | 05:13:23.03 | 30.37 | 29.43 | 30.17 | 1 | 1 | 1 |
| 4-3 | 05:14:42.17 | 05:15:12.43 | 30.26 | 30.26 | 30.15 | 1 | 1 | 1 |
| 5-1 | 05:16:29.66 | 05:16:59.97 | 30.32 | 29.22 | 30.17 | 1 | 1 | 1 |
| 5-2 | 05:18:19.16 | 05:18:49.38 | 30.23 | 30.06 | 30.17 | 1 | 1 | 1 |
| 5-3 | 05:20:06.65 | 05:20:36.92 | 30.27 | 29.02 | 30.17 | 1 | 1 | 1 |
| 6a-1 | 05:21:56.16 | 05:21:56.55 | 0.39 | 0.08 | - | 0 | 1 | 1 |
| 6a-2 | 05:22:49.66 | 05:22:50.12 | 0.46 | 0.07 | - | 0 | 1 | 1 |
| 6a-3 | 05:23:43.16 | 05:23:43.70 | 0.54 | 0.08 | - | 0 | 1 | 1 |
| 6b-1 | 05:24:36.87 | 05:24:37.27 | 0.40 | 0.08 | - | 0 | 1 | 0 |
| 6b-2 | 05:25:29.29 | 05:25:30.85 | 1.56 | 0.08 | - | 0 | 1 | 0 |
| 6b-3 | 05:26:22.87 | 05:26:24.42 | 1.54 | 0.08 | - | 0 | 1 | 0 |
| 7-1 | 05:27:16.44 | 05:27:17.99 | 1.55 | 0.08 | - | 0 | 1 | 0 |
| 7-2 | 05:28:46.01 | 05:28:46.57 | 0.56 | 0.08 | - | 0 | 1 | 0 |
| 7-3 | 05:30:14.58 | 05:30:15.14 | 0.56 | 0.08 | - | 0 | 1 | 0 |
| 8-1 | 05:31:43.16 | 05:31:46.79 | 3.64 | 3.16 (0.15 after the restart) | - | 0 | 1 | 0 |
| 8-2 | 05:32:36.75 | 05:32:40.36 | 3.61 | 3.15 (0.15) | - | 0 | 1 | 0 |
| 8-3 | 05:33:30.32 | 05:33:33.93 | 3.62 | 3.15 (0.15) | - | 0 | 1 | 0 |

In every cut (1-3) the agent was killed once: after the restart it froze
the slice at its start (`agent-start`) and fed the watchdog itself while
the link stayed down; no second `Watchdog timeout` in the remaining 35 s of
the cut.

## C. Service watchdogs off (raw/c.txt)

```
H$ sudo systemctl service-watchdogs no
exit 0; now: no
H$ sudo systemctl restart aether-host      at 05:34:43.526
05:34:43.571315 aether-server[712393]: INFO hostfreeze: frozen ... "by":"agent-start"
05:34:43.574250 aether-server[712393]: aether-server: systemd's service watchdogs are off (systemctl service-watchdogs: no), so nothing would freeze the session VMs when this host loses its primary; turn them on with: sudo systemctl service-watchdogs yes
05:34:43.575973 systemd[1]: aether-host.service: Main process exited, code=exited, status=1/FAILURE
05:34:43.583823 systemd[1]: aether-host.service: Triggering OnFailure= dependencies.
05:34:48.832051 systemd[1]: aether-host.service: Scheduled restart job, restart counter is at 1.
... the same refusal at 05:34:48, 05:34:54, 05:34:59 ...
20 s later: ActiveState=activating SubState=auto-restart NRestarts=3; aether.slice freeze=1 frozen 1
host status: link: host serve is not running; it last wrote at 2026-12-04 05:34:38 UTC that the link was connected   exit 3

H$ sudo systemctl service-watchdogs yes    at 05:35:03.575
05:35:04.582067 systemd[1]: aether-host.service: Scheduled restart job, restart counter is at 4.
05:35:04.660261 aether-server[712577]: INFO hostlink: linked to the primary ...
host status: link: connected since 2026-12-04 05:35:04 UTC   exit 0; ActiveState=active WatchdogUSec=30s
```

## D. Journal while linked and idle (raw/d.txt)

Slice thawed by hand first (the scratch unit running), then 300 s:

```
## lines per minute from -u aether-host -u aether-host-freeze.service -u aether-host-freeze.timer
05:35:17 +60 s: 0
05:36:17 +60 s: 0
05:37:17 +60 s: 0
05:38:17 +60 s: 0
05:39:17 +60 s: 0
## whole system journal, lines in the window: 11; naming aether-host: 0
```

On main's build the same units wrote 4 lines every 2 s (A2).

## E. `host status` and P's `host list`

H, `host status` each second (raw/b/B/*/status.txt), case 1 run 1:

```
31 x exit=0 [link: connected since <t>, round trip <x>]
 6 x exit=3 [link: unreachable since <t>: the primary answered no heartbeat for 30s]   (from the kill)
14 x exit=3 [link: connecting since <t>]                                              (restarted agent)
22 x exit=3 [link: unreachable since <t>: dial tcp <primary>:2222: i/o timeout]
20 x exit=0 [link: connected since <t>, round trip <x>]                                (after the rule came out)
```

SIGSTOP (4-1): `connected`, exit 0, for about 10 s after the stop, then
`host serve is not running; it last wrote at <t> that the link was
connected`, exit 3, until the restart, then `connected`. `systemctl stop`
(6b-1): `connected`, exit 0, for 12 s with the unit inactive, then `host
serve is not running`, exit 3. Restart (7): one `connecting` sample.

P, every 5 s (raw/p-hostlist-samples.txt, 545 samples): `host list` always
had the one row, `host-tarbc8b3pm <host> joined 0 SHA256:objdY1Hu... dev
(unknown)`, LAST SEEN moving to each relink; connections from H on :2222:
2 in 450 samples, 1 in 69, 0 in 26. P's journal (raw/p-journal-hosts.txt,
100 lines, all INFO): `closing a host's control connection that answered
no heartbeat ... grace=30s` 9 times (the 9 cuts), `host disconnected; its
link is unreachable` 29 times, `host connected` 31 times.

After the link returned, the slice stayed frozen in every case (end
column of raw/b-table.md: `freeze=1 frozen=1` in all 27 runs); nothing
thawed it. The proof thawed it by hand before the next case.

## F. Tests on H as root (raw/f/F/)

Worktrees in H's clone: branch 5805f69fb, main 80599b301 (origin/main when
F ran; it had moved from d9ee08081), Go 1.26.11.

```
root-1 exit 0 in 66.4 s; 3 PASS, 0 FAIL, 1 SKIP
root-2 exit 0 in 34.9 s; 3 PASS, 0 FAIL, 1 SKIP
root-3 exit 0 in 34.8 s; 3 PASS, 0 FAIL, 1 SKIP
pkg-branch exit 0 in 7.3 s; 20 PASS, 0 FAIL, 0 SKIP
pkg-main exit 0 in 15.6 s; 19 PASS, 0 FAIL, 0 SKIP
```

Root runs: `TestRootWatchdogFreezesThirtySecondsAfterTheLastFeed` cut
30.052 / 30.052 / 30.054 s, sigstop 30.048 / 30.048 / 30.044 s, stop
1.119 / 1.119 / 1.121 s after the last feed; `TestRootGroupFreezeHoldsThroughAUnitKill`
frozen in 82 / 101 / 75 ms; `TestRootFenceLoadsAndLifts` PASS; the SKIP is
`TestRootWatchdogHelperAgent` (the test's own agent). `./internal/serversetup`:
`ok ... [no tests to run]` (the branch removes its root test). No package
test failed, so no rerun. Machine state before, after each run and at the
end identical (raw/f/F/before.txt, after-root-*.txt, final.txt).

## Cleanup (raw/leave.txt, raw/p-restore.txt, raw/survey-after-*.txt)

H: the cleanup's `systemctl disable --now aether-host aether-host-freeze.timer`
failed as a whole (`Unit file aether-host-freeze.timer does not exist`), so
the agent kept running from its deleted unit file; after P's `host remove`
it logged `the primary refused this machine ... this machine is not a host
of this server` and wrote /var/lib/cf-host-1750/host/status.json again.
Then: `systemctl stop aether-host`, reset, daemon-reload, the dangling
`multi-user.target.wants/aether-host.service` link removed, the recreated
/var/lib/cf-host-1750 removed. Removed in all: aether-host.service,
aether-host-freeze.service, the sleep hook, /usr/local/bin/aether-server
and cloudfield-server, the staged binaries, /var/lib/cf-host-1750, scratch
unit, /root/v1750, worktrees and Go cache. `survey-after-h.txt` matches
`survey-before-h.txt` except times and linkmon's latest lines:
service-watchdogs yes, no mount on /etc/systemd/system, aether.slice
active, empty, `cgroup.freeze 0`, nft tables as before, iptables OUTPUT
policy ACCEPT only, no aether-host unit, timer or hook; linkmon active,
0 `drop` lines. Port 22 not touched; no reboot.

P: `host remove host-tarbc8b3pm` exit 0, `host list`: `No host has joined
this server.`; then the database copy db-1750-before and main 27ccd4be6's
binaries put back, source detached at 27ccd4be6: active, client answers in
0.26 s, schema 128, hosts 0, host_ops 0, only WARN the `browser's disk
image` line; spike-proxy and spike-serve active; 0 cloud-hypervisor
processes. `survey-after-p.txt` matches before except times.
