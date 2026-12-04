PASS (every claim checked matched: on two machines, systemd 255, a cut, a cut with daemon-reload or daemon-reexec at 10 s, SIGSTOP, and SIGSTOP with a reload froze aether.slice 30.12-30.45 s after the last answered heartbeat; SIGKILL, stop and restart froze it within 0.08 s; the upgrade from main's release removed the timer and restarted once; a read-only /etc/systemd/system kept the old timer, which still froze; `service-watchdogs no` was refused with the real text; 0 journal lines per minute while linked; tests all passed)

## Build

- #1750 head `origin/fix/host-freeze-backstop` 5805f69fbc1b (the head the brief names).
- `origin/main` d9ee08081831 (#1739). Merged on `<primary>` in the local branch `verify-1750` (never pushed): e76be4f0662f, clean, 15 files (the PR's diff).
- Server sha256: main c878c559..., merge build 2276ddef.... `<primary>` ran main d9ee08081 throughout. `<host>` ran main's server for the join, then the merge build, as `/usr/local/bin/aether-server` with the link `cloudfield-server`, data directory `/var/lib/cf-host-1750`.
- Tests (F) ran on the branch head 5805f69fb and on `origin/main` as fetched then, 80599b301.
- `<host>`: Ubuntu 24.04, systemd 255.4-1ubuntu8.19, kernel 7.0.0-1020-azure; clocks NTP-synchronised.

## A. Upgrade path

- Main's join wrote `aether-host.service` (no watchdog: `WatchdogUSec=0`, `TimeoutStopUSec=1min 30s`), `aether-host-freeze.timer` (`OnActiveSec=30s`) and `aether-host-freeze.service`; `list-timers` showed the timer at 28-29 s, pushed back every 2 s.
- Read-only `/etc/systemd/system` (`mount -o bind,ro`), branch binary, `systemctl restart aether-host`: every start failed at once with `aether-server: serversetup: write /etc/systemd/system/aether-host.service: open /etc/systemd/system/aether-host.service: read-only file system` (exit 1, a restart every 5.25 s). The old timer stayed `loaded active`, fired 30.06 s after its last push and froze the slice (`by stopped`); main's three unit files were unchanged.
- Mount gone, `systemctl restart aether-host`: `host serve` stopped the timer, wrote the new unit, froze, exited with `aether-host.service runs host serve without its watchdog; exiting so systemd starts it again under /etc/systemd/system/aether-host.service`, OnFailure froze, and systemd restarted it once (1 `Scheduled restart job` line), linked 5.4 s after the restart. After: no timer file, timer `LoadState=not-found`, `list-timers` 0 aether lines; `WatchdogUSec=30s`, `TimeoutStopUSec=5s`, `Restart=always`; the unit has `OnFailure=`, `WatchdogSec=30s`, `WatchdogSignal=SIGKILL`, `ExecStopPost=`.

## B. Times (three runs each; full table in transcript.md and raw/b-table.md)

Last answered heartbeat = the last packet carrying data from `<primary>:2222` before the action (tcpdump on `<host>`). Freeze = first 0.2-s sample with `cgroup.freeze` 1.

| Case | Freeze - last heartbeat (s) | Freeze - action (s) | Journal of the kill | Claim | Result |
| --- | --- | --- | --- | --- | --- |
| 1 link cut | 30.32, 30.38, 30.25 | 28.4-28.6 | `Watchdog timeout (limit 30s)!`, `Killing process ... with signal SIGKILL`, `Failed with result 'watchdog'`, `Triggering OnFailure=`, freeze `by stopped`, restart 5.2 s later | 30-34 | in |
| 2 cut + daemon-reload at 10 s | 30.21, 30.32, 30.45 | 28.4-28.8 | same | 30-34 | in |
| 3 cut + daemon-reexec at 10 s | 30.26, 30.23, 30.12 | 28.4-30.1 | same | 30-34 | in |
| 4 SIGSTOP | 30.34, 30.37, 30.26 | 28.4-30.3 | same, after `Sent signal SIGSTOP ... on client request` | 30-34 | in |
| 5 SIGSTOP + reload at 10 s | 30.32, 30.23, 30.27 | 29.0-30.1 | same | 30-34 | in |
| 6a SIGKILL | 0.39, 0.46, 0.54 | 0.07-0.08 | `Failed with result 'signal'`, `Triggering OnFailure=`, freeze, restart 5 s later | at once | in |
| 6b `systemctl stop` | 0.40, 1.56, 1.54 | 0.08 | `Stopping`, freeze service started by ExecStopPost; stays stopped until started | at once | in |
| 7 `systemctl restart`, link fine | 1.55, 0.56, 0.56 | 0.08 | ExecStopPost freeze `by stopped`, then `agent-start` | (frozen until the primary thaws) | frozen to the end of 71 s of samples, all 3 runs |
| 8 SIGSTOP, restart 3 s later | 3.64, 3.61, 3.62 | 3.15 (0.15 after the restart) | the stopped process ended 25 ms after `Stopping` | - | froze at the restart |

The `Watchdog timeout` line came 30.06-30.24 s after the last heartbeat; freeze.jsonl's `stopped` entry 30.09-30.26 s. One kill per cut: the restarted agent froze the slice at its start and fed the watchdog itself while the link stayed down.

- **Case 7, who thaws.** The description says a restart freezes through `ExecStopPost=`, `host serve` freezes at its start, and only the primary's thaw lifts it, which this release's primary does not send. What happened: frozen 0.08 s after the restart, still frozen 71 s later in all three runs; nothing thawed it; the proof thawed it by hand.
- **Case 8.** `systemctl restart` on a SIGSTOPped agent did not leave a process that ignores SIGTERM: it ended 25 ms after `Stopping` (systemd sends SIGCONT with the stop signal), so the freeze came 0.15 s after the restart and the `TimeoutStopSec=5s` bound was not exercised.

## C. Service watchdogs off

`systemctl service-watchdogs no`, restart: each start froze (`agent-start`), then exited 1 with `aether-server: systemd's service watchdogs are off (systemctl service-watchdogs: no), so nothing would freeze the session VMs when this host loses its primary; turn them on with: sudo systemctl service-watchdogs yes`, OnFailure froze, restart every 5.25 s (3 in 20 s), slice frozen, `host status` exit 3. `service-watchdogs yes`: the next restart linked 1.1 s later, `host status` exit 0.

## D. Journal

300 s linked and idle, slice thawed: 0, 0, 0, 0, 0 lines per minute from `aether-host`, `aether-host-freeze.service` and `aether-host-freeze.timer` (11 lines in the whole system journal, none naming aether-host). Main's build: 4 lines every 2 s.

## E. Status and host list

- `host status` on `<host>`: `connected` exit 0; at a watchdog kill `unreachable ... the primary answered no heartbeat for 30s` exit 3; after the restart `connecting`, then `unreachable ... dial tcp <primary>:2222: i/o timeout`; `linked to the primary` 0.4-1.1 s after the rule came out (cuts 1-3, about 70 s after the cut), then `connected` exit 0.
- `<primary>`: `host list` held the one row (joined, LAST SEEN moving to each relink) in all 545 five-second samples; journal all INFO: 9 `closing a host's control connection that answered no heartbeat`, 29 `host disconnected; its link is unreachable`, 31 `host connected`.
- After every return of the link the slice stayed `freeze=1 frozen 1` (27 of 27 runs); nobody thawed it.

## F. Tests on `<host>` as root

- `go test -count=1 -v -tags integration -run '^TestRoot' ./internal/hostfreeze ./internal/serversetup` at 5805f69fb, three times: all PASS. `TestRootWatchdogFreezesThirtySecondsAfterTheLastFeed`: cut 30.052 / 30.052 / 30.054 s, sigstop 30.048 / 30.048 / 30.044 s, stop 1.119 / 1.119 / 1.121 s. serversetup has no root test left (`[no tests to run]`).
- `go test -count=1 -v ./internal/hostfreeze/`: branch 20 PASS, main 80599b301 19 PASS, no failure, so no reruns.

## Observations (not claims of the PR)

- `host status` printed `connected`, exit 0, for 10-12 s after the agent was SIGSTOPped or stopped with `systemctl stop`, before it said `host serve is not running`.
- Most starts of `host serve` log one or two `aether-host.service: Got notification message from PID <n>, but reception only permitted for main PID <m>` lines from systemd, PIDs other than the agent's. Which process sends them was not found.
- `NRestarts` counts every watchdog kill and failed start (28 by the end of B).

## Not shown

- A real VM frozen (H has no KVM setup; a scratch `sleep` unit in aether.slice stood in), and an engine operation in flight at the freeze.
- A real suspend (the sleep hook was installed, not run), and a clock step.
- systemd 257 (H runs 255).
- An agent that ignores SIGTERM on a restart (the `TimeoutStopSec=5s` path): case 8's method did not produce one.
- The primary's thaw: nothing sends it on this build.
- A reboot of H.

## Cleanup

- `<host>`: no aether-host unit, timer, freeze service, sleep hook, binary, data directory, scratch unit, staged file, worktree or Go cache; aether.slice active, empty, `cgroup.freeze 0`; service watchdogs `yes`; no mount on /etc/systemd/system; iptables OUTPUT policy ACCEPT only; nft tables as before; linkmon active, 0 `drop` lines; port 22 not touched; no reboot. My cleanup's `systemctl disable --now aether-host aether-host-freeze.timer` failed as a whole because the timer file no longer existed, so the agent ran on for 13 s from its deleted unit and recreated `/var/lib/cf-host-1750/host/status.json`; both were then stopped and removed, with the dangling `multi-user.target.wants` link.
- `<primary>`: host row removed with `host remove`, then the database copy `db-1750-before` and main 27ccd4be6's binaries put back: active, schema 128, hosts 0, client answers in 0.26 s.
