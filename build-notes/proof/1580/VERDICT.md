PASS (every claim checked matched: the join installs the timer, its service and the sleep hook; the timer is pushed back while linked; a cut, a stopped agent and the sleep hook each freeze aether.slice, the timer 30.0-30.1 s after the last answered heartbeat, never fenced; with no slice the freeze logs `no-group` and exits 0; P behaves as on main; root tests 3 of 3)

## Build

- PR #1580 head: `origin/feat/host-freeze` 04a6d2047664 (the head named in the brief).
- Main: `origin/main` 27ccd4be6012 (#1585), the same baseline as the #1590 proof (/tmp/mm/verify/1590: main rebuilt, W/S/C1/C2, main's drive and restarts).
- Merged on <primary> into the local branch `verify-1580`: merge commit 33267cfb3fbd, clean, never pushed. The diff against main is the PR's 19 files.
- Server sha256: main 8092b3a2..., branch a19da956.... The same branch binary went to H as `/usr/local/bin/aether-server` with the link `cloudfield-server` (the name the units run). H's data directory: `/var/lib/cf-host-1580` (`--data-dir`; /var/lib/aether on H holds the spike's build cache).
- Clocks: both machines NTP-synchronised, offsets under 40 µs.

## 1. One machine (P on the branch)

W still Working (ticks.log 1078 to 1083 in 5 s); S woke (ssh `awake`); C1 reopened as Working and closed; a new N launched, slept after 315 s, woke in 0 s (ssh `awake`), closed. Schema 128, 0 `migrat` lines; host tables 0; 0 of 59 journal lines match `hostvm|hostfreeze|admit|reservation|freeze|fence`; only WARN the `browser's disk image` line (main has it too); no new data-directory file but N's git refs. Timings below.

## 2. The join on H (raw/two/2-join.txt, 2b-timer.txt)

- `systemctl list-unit-files 'aether-host*'`: `aether-host.service` enabled, `aether-host-freeze.timer` static, `aether-host-freeze.service` static; all three `root:root 0644` in /etc/systemd/system, contents exactly as in internal/serversetup/hostunit.go (timer `StartLimitIntervalSec=0`, `OnActiveSec=30s`, `AccuracySec=50ms`; service `Type=oneshot`, `ExecStart=/usr/local/bin/aether-server host freeze-group --data-dir /var/lib/cf-host-1580`).
- Sleep hook `/usr/lib/systemd/system-sleep/aether-host`, `root:root 0755`, 207 bytes: `[ "$1" = pre ] || exit 0` then `exec /usr/local/bin/aether-server host freeze-group --data-dir '/var/lib/cf-host-1580' --reason sleep`.
- `host serve` froze aether.slice at its start (freeze.jsonl `agent-start` `frozen`; the slice was empty: `cgroup.freeze 1`, `cgroup.events` `frozen 0`, confirmed by the second rule since no `aether-vm-*` unit exists).
- Timer pushed back while linked: 13 samples every 5 s, `NextElapseUSecMonotonic` moved forward 4-6 s each time, `list-timers` LEFT 28-29 s every time, `LastTriggerUSec` empty (never fired). The journal shows a restart every 2.000 s.

## 3-6. Freezes (raw/two/3-cut-*.txt, 4-agent-stop.txt, 5-sleep-hook.txt, 6-no-slice.txt, analysis.txt)

| Event | Last answered heartbeat (last P data packet on H, tcpdump) | Last timer push | Freeze (freeze.jsonl `at`) | Freeze - last packet | Freeze - last push | First 1-s sample `frozen 1` | Fence |
| --- | --- | --- | --- | --- | --- | --- | --- |
| cut 1 (75.95 s) | 17:38:04.649 | 17:38:04.653 | 17:38:34.725 `timer` | 30.076 s | 30.072 s | 17:38:35.318 | absent |
| cut 2 (76.01 s) | 17:40:53.804 | 17:40:53.808 | 17:41:23.837 `timer` | 30.033 s | 30.029 s | 17:41:24.135 | absent |
| cut 3 (76.27 s) | 17:43:23.095 | 17:43:23.100 | 17:43:53.173 `timer` | 30.077 s | 30.073 s | 17:43:53.464 | absent |
| agent stopped 17:45:47.637 | - | 17:45:46.749 | 17:46:16.823 `timer` | - | 30.074 s | 17:46:17.568 | absent |
| hook `pre suspend` 17:47:09 | - | - | 17:47:09.490 `sleep` | - | - | right after (exit 0) | absent |
| no slice, cut (73.09 s) | P's last_heard 17:47:46.796 (no tcpdump) | - | 17:48:16.855 `timer` `no-group` | 30.059 s (from last_heard) | - | no slice | absent |

- Every freeze was confirmed at once: no sample had `fence=present`, `nft list tables` never listed `aether_host_fence`, no `fence.json`, and `host status` never printed a `session VMs:` line. Each timer run: `aether-host-freeze.service` `Result=success`, `ExecMainStatus=0`, about 20 ms.
- Link side, each cut: H `unreachable ... no heartbeat for 30s` (cut 2: `the bulk connection answered nothing for 30s`) at last packet + 30.011-30.013 s, `host status` exit 3; P `closing a host's control connection` at last_heard + 31.0-33.0 s; after the rule came out H linked again in 8.14 s, 0.61 s, 9.62 s (the dial back-off), `host status` exit 0.
- **Who thaws.** The description claims "only the primary's thaw over a live link lets them run again", through `Group(ctx, link, "thaw")`, and names the primary's `Group{thaw}` at link-up as contract 1c, not this pull request. On this build nothing calls `Freezer.Group` (no caller in the tree; P's journal has 0 lines naming freeze, thaw, fence or group). What happened: after each return of the link the slice stayed `freeze=1 frozen 1` (checked 40-46 s after the rule came out and again 11 s later); the proof thawed it by hand (`echo 0 > cgroup.freeze`) before the next step. That matches the claim.
- **Agent stopped** (`systemctl stop aether-host`, link fine): the timer fired 30.074 s after the last push; `host status` said `host serve is not running ...`, exit 3. Started again: linked at once, freeze.jsonl `agent-start` `frozen` (already frozen), `host status` exit 0, slice still frozen.
- **Sleep hook**, run by hand as systemd-sleep would (`systemctl suspend` was not run): `pre suspend` exit 0, freeze `by sleep` logged, slice `freeze=1 frozen 1`; `post suspend` exit 0 and does nothing (the slice stays frozen; the script exits for anything but `pre`); the link stayed connected (no primary thaw on this link, so `Answered` has nothing to end).
- **No aether.slice** (scratch unit and slice stopped): the cut's timer run logged `{"by":"timer","event":"no-group"}`, service exit 0, `Result=success`; `host status` unreachable (exit 3) during the cut, connected (exit 0) after, no `session VMs:` line.

## 7. P's side

23 journal lines since the join code, all INFO: the join, `host connected`/`host reported` at each link, `closing ... answered no heartbeat` and `host disconnected; its link is unreachable` at each cut (immediately on the agent stop, `last_heard` 0.9 s before). `host list`: the host, mode joined, last seen at the last relink, exit 0.

## 8. Root tests on H (raw/root/)

`sudo env "PATH=$PATH" go test -count=1 -v -tags integration -run '^TestRoot' ./internal/hostfreeze ./internal/serversetup`, worktree at 04a6d2047, three times: all PASS (TestRootGroupFreezeHoldsThroughAUnitKill frozen in 7, 56, 45 ms; TestRootFenceLoadsAndLifts; TestRootFreezeTimerFiresThirtySecondsAfterTheLastPush fired 30.066, 30.062, 30.061 s after the last push). Machine state before, after each run and after cleanup identical (aether.slice 0, nft tables unchanged, no test unit, file or cgroup left).

## Restart timings (client answers / `recovery: sessions done`)

| Restart | main 27ccd4be6 | branch 33267cfb3 |
| --- | --- | --- |
| first start | 0.15 s / not found (no session yet) | 0.16 s / 0.12 s |
| 1 | 0.23 s / 0.17 s | 0.19 s / 0.14 s |
| 2 | 0.20 s / 0.13 s | 0.22 s / 0.15 s |
| 3 | 0.20 s / 0.13 s | 0.21 s / 0.16 s |

## Observations (not claims of the PR)

- **Journal volume.** Each push restarts the timer, and systemd logs four lines for it (Stopping, Deactivated, Stopped, Started) every 2 s: 901 lines in 14 minutes on H, about 92,000 a day in the system journal of a linked host.
- **Nothing thaws on this build.** A joined host's `host serve` freezes aether.slice at every start and at every link loss, and only a later pull request thaws it. Harmless here because nothing starts a VM on a host yet.

## Not shown

- A real VM frozen (H has no KVM setup; a scratch `sleep` unit stood in), and the `aether-vm-*` per-unit rule with real units (the root test covers it with its own slice).
- An engine operation in flight at the freeze (`Operation`, the at-once fence and the wait), and a freeze not confirmed in 5 s, the fence on the machine and `host status`'s `session VMs: freeze not confirmed` line (the root fence test loads and lifts the fence in its own table).
- A real suspend, and a timer that cannot be restarted (`timer-failed`).
- The primary's thaw (`Group`) and `fence_unconfirmed` reaching P: nothing calls or shows them on this build.
- A reboot of H.

## Restore and cleanup

- **H.** aether-host and the freeze timer stopped and disabled; aether-host.service, aether-host-freeze.timer, aether-host-freeze.service, the sleep hook, /usr/local/bin/aether-server and cloudfield-server, /var/lib/cf-host-1580 removed; scratch unit and transient units gone (one failed tcpdump unit, exit 124 from `timeout`, reset); aether.slice started again empty (`freeze 0`, as before); `nft list tables` as before (ip security, ip filter, inet aether_vm); `iptables -S OUTPUT` only `-P OUTPUT ACCEPT`; no `aether-host*` unit file or timer; root-test worktree and Go cache removed. linkmon active throughout, 0 `drop` lines; port 22 not touched; no reboot.
- **P.** Host row removed with `host remove` (then dropped by the restore); the proof's sessions closed; `db-1590-main` put back (schema 128, host tables 0) with main 27ccd4be6's binaries; server active, client answers 0.16 s, only WARN the `browser's disk image` line, 0 cloud-hypervisor processes; spike-proxy and spike-serve active.
