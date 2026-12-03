PASS (all four parts matched the claim: on main and on the branch the link behaves the same, and the branch logs nothing about the new channels)

## Build

`origin/feat/host-channels` at 0d192ccd7 (the PR #1583 head) was merged with `origin/main` a4cce67a3 into the local branch `verify-1583` on P. The merge commit is 9db926c7d. The merge was clean and was never pushed. The branch server binary's sha256 is 28c1f06d...; main's is 7c2120d7....

- **Baseline.** a4cce67a3 was rebuilt on P with the server stopped. The database was copied before the rebuild (`/var/lib/aether/verify/db-1583-oldmain`, schema 127) and after main's migration to 128 (`db-1583-main`). main's binaries are in `verify/main-bin`.
- **H.** The same server binary went in as `/usr/local/bin/aether-server` with the link `cloudfield-server`, first main's and then the branch's. H's data directory was `/var/lib/cf-host-1583`, passed with `--data-dir`.
- **Order.** Two machines on main, then one machine on main and on the branch, then two machines on the branch.
- **Clocks.** Both machines were within 30 µs of NTP.

## 1. One machine (raw/one/)

Both builds ran the same baseline:
- W (fake) was working, S was asleep, and C1 and C2 were closed.
- A launch, sleep (5 min 15 s), wake and close.

After the update to the branch:
- W was still working: ticks 519 to 524 in 5 s.
- S woke and answered ssh `awake`.
- C1 reopened as Working and was closed again.
- The new session N launched, its turn ended, it slept after 315 s, woke in 0 s (`ssh: awake`) and closed.

The schema was 128 before and after, so the branch adds no migration. The client binary differs by checksum and was replaced; the change touches no client code. The only WARN/ERROR line on either build is the `browser's disk image` line that main logs too.

| Restart | main: client answers / recovery done | branch: client answers / recovery done |
| --- | --- | --- |
| first start | - | 0.18 s / 0.11 s |
| 1 | 0.22 s / 0.17 s | 0.20 s / 0.13 s |
| 2 | 0.19 s / 0.14 s | 0.19 s / 0.13 s |
| 3 | 0.19 s / 0.14 s | 0.19 s / 0.13 s |

## 2. Two machines, the same steps on each build (raw/two-main/, raw/two-branch/)

| Step | main | branch |
| --- | --- | --- |
| never joined `host status` | exit 3, `has not joined ... no .../host/link.json` | same |
| join | `joined as host host-n33cqm7nrq, mode joined`, exit 0 | `joined as host host-4z9qtgagkz, mode joined`, exit 0 |
| `host status` after join | `link: connected since 14:56:44`, exit 0 | `link: connected since 15:51:46`, exit 0 |
| P `host list` | the host, mode joined, exit 0 | the same |
| idle with no session (36 once-a-minute samples per side) | 14:57:18-15:33:23: 36/36 exit 0, same `connected since 14:56:44`; P 2 connections in every sample; 0 aether-host journal lines and 0 aether-server journal lines (any kind) in the window | 15:52:21-16:28:24: 36/36 exit 0, same `connected since 15:51:46`; P 2 connections in every sample; 0 lines on both journals |
| link age when the idle ended | 36 min 39 s | 36 min 38 s |
| cut (45.48 / 45.50 s held): last P data packet on H (tcpdump) | 15:33:32.335 | 16:28:32.847 |
| H `unreachable ... no heartbeat for 30s` (journal) | **+30.018 s** | **+30.012 s** |
| first 1-s `host status` sample showing it (exit 3) | 15:34:03.005 | 16:29:02.863 |
| P `closing a host's control connection that answered no heartbeat` | last_heard + 32.98 s | last_heard + 31.98 s |
| after the rule came out: H linked / P `host connected` | +0.90 s / +0.89 s | +0.73 s / +0.71 s |
| restart aether-server on P: P `host connected` / H linked | +0.92 s / +0.94 s (client answers 0.19 s) | +0.58 s / +0.61 s (client answers 0.18 s) |
| restart aether-host on H: linked / `host status` exit 0 / P `host connected` | +0.09 s / +0.23 s / +0.07 s | +0.06 s / +0.23 s / +0.04 s |

In the idle window, every journal line on either machine would have counted as a FAIL, and there were none. Every reconnect line in either journal came from a step that caused it (join, cut, restart). They are listed in raw/two-*/6-grep.txt.

## 3. Journals on the branch (raw/two-branch/journal-*.log, 6-grep.txt)

- **WARN/ERROR kinds.** The branch had the same kinds as main, and the same count of each:
  - H: `the primary is not reachable` with `the primary answered no heartbeat for 30s`, `dial tcp ...: i/o timeout`, and `the control connection closed: EOF`.
  - P: the `browser's disk image` line.
- **The new channels.** `grep -i -E 'host-down|host-guest|host-stream|down channel|guest stream|tunnel'` matched 0 lines in both journals, on both builds.

## 4. TCP connections (`ss -tnp`, port 22 left out)

Both builds had 2 connections between H and P:2222, owned by `aether-server` on each side. This was the count after the join, after the idle, and after the restarts.

## Not shown

- **The new paths.** Nothing in this build opens `cloudfield-host-down@1` or a guest or stream channel: `host serve` passes empty options and the server sets no `HostStreams`. So the down channel, guest streams and host streams were not exercised on the machines. What was shown is only that they stay inert. The PR's tests cover the paths themselves.
- **The 30-minute idle fix.** Main also stayed connected for 36 minutes. Its heartbeats on the control connection's gRPC client keep it out of gRPC's idle mode, so this run cannot tell the fix apart from main. The fix applies to the down channel's client, which nothing opens here.
- **Excluded by the brief.** A reboot of H, and the file-mode and secret-leak checks; the #1495 proofs covered those.
- **P's link state.** P's in-memory link state has no reader from the console. P's close line and its connection count stand in for it.
- **First-start timings.** The first starts after the main rebuild and after the restore found no `recovery: sessions done` line (`recovery_took=NOT-FOUND`). The client answered in 0.16 s each time.

## Restore and cleanup

- **P.**
  - Database: `db-1583-main` was put back (schema 128, 0 hosts rows, none of this proof's sessions).
  - Binaries: main a4cce67a3 (sha256 7c2120d7..., client ab7b2858...).
  - Source: detached at a4cce67a3. The local branch `verify-1583` stays and was never pushed.
  - Server state: active, and the only WARN is the `browser's disk image` line.
  - Other services: spike-proxy and spike-serve are still active.
  - This proof's sessions W, S, C1, C2 and the two N runs were closed on the branch before the restore, and the restored database predates them.
- **H.**
  - aether-host was stopped and disabled, and its unit file deleted.
  - /usr/local/bin/aether-server and cloudfield-server were removed, along with /var/lib/cf-host-1583 and the /tmp/v1583-* files.
  - The failed `v1583-tcp-h` unit was reset: it was tcpdump ending through `timeout`, exit 124.
  - `iptables -S OUTPUT` shows only `-P OUTPUT ACCEPT`.
- **linkmon.** Active the whole time, with 0 `drop` lines. Port 22 was never touched, and neither machine was rebooted.
