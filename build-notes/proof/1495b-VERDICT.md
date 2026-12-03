PASS (all six parts matched their claims; the cut's timing failure from the first proof is fixed: unreachable 30.01 s after the last answered heartbeat, three cuts out of three)

## Build

`origin/feat/host-link` e1c463cc4 was merged with `origin/main` 56e10bed0, which includes #1477 (5954ac912), into the local branch `verify-1495b`. The merge commit is ba83f0d67; the merge was clean and was never pushed. The server binary's sha256 is 708b0ee2...

The binary was installed the way the first proof did it. On P (primary): the server was stopped, the database copied to /var/lib/aether/verify/db-main, the server and client installed, and the server started. Schema went from 127 to 128. On H (host1): the same binary went in as /usr/local/bin/aether-server, with the link cloudfield-server.

H's data directory was /var/lib/cf-host-1495b, passed with `--data-dir`, because the default /var/lib/aether there holds the spike's build cache. A second data directory, /var/lib/cf-host-1495b-noserve, was joined with `--no-service`.

The two machines' clocks were within 15 µs of NTP (chrony), so times from P and H are compared directly.

## 1. The cut (raw/cut-1.txt, cut-2.txt, cut-3.txt, cut-times.txt)

Each cut was `iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP` on H. H sampled `host status` every 1 s, and P sampled its connections from H, last_seen_at and its newest host journal line every 1 s, for 110 s. tcpdump on H recorded every packet carrying data from <primary>:2222, so the last heartbeat answer before each cut is a measured time. It agrees to within 2 ms with P's own `last_heard`.

| Cut | Rule in | Last answer at H (tcpdump) | P last_heard | H unreachable (journal) | After last answer | `host status` T | P close line | After last_heard | Rule out | H linked again | P `host connected` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 12:20:07.456 | 12:20:07.031 | 12:20:07.033 | 12:20:37.042 | **30.01 s** | 12:20:37 | 12:20:38.011 | **30.98 s** | 12:21:07.586 | 12:21:13.916 (+6.33 s) | 12:21:13.895 (+6.31 s) |
| 2 | 12:22:37.376 | 12:22:35.920 | 12:22:35.921 | 12:23:05.931 | **30.01 s** | 12:23:05 | 12:23:07.894 | **31.97 s** | 12:23:37.170 | 12:23:40.220 (+3.05 s) | 12:23:40.206 (+3.04 s) |
| 3 | 12:24:58.934 | 12:24:58.223 | 12:24:58.224 | 12:25:28.233 | **30.01 s** | 12:25:28 | 12:25:31.205 | **32.98 s** | 12:25:59.613 | 12:26:02.849 (+3.24 s) | 12:26:02.833 (+3.22 s) |

- **H's side.** Each time, `host status` printed `link: unreachable since 2026-12-03 <T> UTC: the primary answered no heartbeat for 30s` with exit 3. T was 30 s after the last answered heartbeat; the claim allows 30 ± 2 s. The first 1-s sample to show it came 0.4-0.9 s after the journal line. Later samples, while H redials, read `... since <T> UTC: dial tcp <primary>:2222: i/o timeout`, keeping the same T.
- **P's side.** P logged `sshd: closing a host's control connection that answered no heartbeat host=... grace=30s` at 30.98, 31.97 and 32.98 s after last_heard. In the same millisecond it logged `sshd: host disconnected; its link is unreachable host=... last_heard=...`.
  - The claim allows 30 ± 3 s for P's state to turn unreachable, then 3 s more for the close line. P's in-memory link state has no reader from the console: `host list` says so. So the close line is the measured bound, and it falls within 30-33 s.
  - The 1-3 s spread matches the watch's 3 s tick (`defaultRevalidateInterval`).
- **Back.** After the rule came out, H relinked in 3.05-6.33 s and P logged `host connected` 15-20 ms earlier. No action was taken.
- **Not part of the claim.** P closes only the control connection. The bulk connection stayed ESTABLISHED on P (conns_from_host 2 → 1) until H's new link replaced it.

## 2. A join's own connection (raw/join.txt, raw/join-noservice.txt)

Both joins were followed by `grep -c 'its link is unreachable'` over P's journal since the code was made, and it returned 0 both times. On the first run this line appeared once per join. P logged `a host joined`, `host connected` (twice: the join's connection and then the unit's) and `host reported`.

## 3. `host status` in each state

| State | First line(s) | Exit |
| --- | --- | --- |
| Never joined (default dir and `--data-dir`) | `cloudfield-server: the link to the primary is not connected: this machine has not joined a Cloudfield server: no <dir>/host/link.json; run ...host join <address>` first` | 3 |
| Joined with `--no-service`, before `host serve` ran | `link: host serve has not run yet (start it with: sudo systemctl start aether-host)` then `cloudfield-server: the link to the primary is not connected` | 3 |
| Connected | `link: connected since 2026-12-03 12:18:11 UTC, round trip 0.9 ms`, server id line, `this machine: host host-ax6afvpzac, mode joined` | 0 |
| Cut | `link: unreachable since ... UTC: the primary answered no heartbeat for 30s` | 3 |
| Refused (after `host remove`) | `link: refused since 2026-12-03 12:27:58 UTC: this machine is not a host of this server`, server line, host line, `cloudfield-server: the link to the primary is not connected` | 3 |

## 4. A code made for another server (raw/foreign-code.txt)

The foreign code came from a second data directory on P's machine, /var/lib/cf-foreign-1495b: an online backup of P's database plus a host key of its own. `host join-code --config /var/lib/cf-foreign-1495b.conf --address <primary>:2222` made it, giving server id `dhimcl4p...`; P's own id is `7alouzse...`.

H joined into its real data directory D, at a terminal, with that code:
- The prompt showed the foreign server id. After `y`, it printed `the machine at <primary>:2222 is not the Cloudfield server the join code named (server id dhimcl4p...)` and exited 1.
- D before the join: absent. D after: only `drwx------ root:root /var/lib/cf-host-1495b` and `/var/lib/cf-host-1495b/ssh`, both empty. **No key file.** On the first run this case left `ssh/host_ed25519_key` behind.
- P logged nothing and has no hosts row.
- The second data directory was then removed.

## 5. `host list` and `host remove` on P (raw/part5-list-remove.txt)

- **`host list`** exited 0. It prints a table with ID, NAME, MODE, SESSION CAP, FINGERPRINT, RELEASE, JOINED and LAST SEEN, with both hosts in it, followed by `Whether each host is connected now is unknown from the console: the running server holds it in memory.`
- **`host remove host-ax6afvpzac`** printed `Removed host host-ax6afvpzac (<host>). Its key is refused from now on; a connected host is disconnected at its next heartbeat.` and exited 0 at 12:27:58.670.
  - P logged `host disconnected; its link is unreachable ... last_heard=12:27:56.852` at 12:27:58.853.
  - H's unit logged `the primary refused this machine; trying again in a while ... reason="this machine is not a host of this server" retry=5m0s` at 12:27:58.866.
  - H's `host status` read `refused since 12:27:58`, exit 3, from the first sample at 12:27:58.985, about 0.3 s after the remove. It stayed refused for all 38 samples.
  - P's row has removed_at 2026-12-03 12:27:58 and last_seen_at 12:27:56.852, and P has no connections from H.
  - `host list` afterwards shows only the other host.
- **Errors.** Removing the same id again printed `host host-ax6afvpzac (<host>) was removed at 2026-12-03T12:27:58Z` and exited 1. An unknown id printed `no host host-doesnotexist: store: not found` and exited 1.
- **Cleanup.** Removing the `--no-service` host exited 0, and `host list` then printed `No host has joined this server.` with exit 0.

## 6. One machine with the host linked (raw/out/drive/)

`cloudfield session demo --agent claude --mode enhanced` launched run-zzppnjsxe9 at 12:27:21. It was Working, its turn ended at 12:27:26 with Waiting, and its log shows `assistant: pong`. `cloudfield close --outcome abandoned --force` then printed `session run-zzppnjsxe9 abandoned`, and the session read `Closed (asleep)`.

The only WARN/ERROR line during the drive was the `browser's disk image` line, which main logs too (first proof). H's status stayed `connected` throughout.

## Notes

These are observations, not claims of the brief, so they do not affect the verdict:
- **`--no-service` hint.** In the not-run-yet state, `host status` suggests `sudo systemctl start aether-host`, but a `--no-service` join installed no unit. The join itself had printed `keep the link with: cloudfield-server host serve --data-dir ...`.
- **Removal wording.** After `host remove`, P logs the removed host's disconnect as `its link is unreachable`. P did not log `closing a removed host's connection`, because the refused heartbeat came before the 3 s watch tick.
- **Empty directories.** The refused foreign join left the empty directories D and D/ssh, but no files.
- **Script error.** My restore and update scripts printed `NO ANSWER after start`. That is a bug in my script: a POSIX `until` loop returns the status of its body's last command. The server answered each time: `cloudfield sessions` succeeded later in the same script, and on P by hand.
- **Not shown.** A reboot of H, and the secret-leak and file-mode checks; the first proof showed those and this brief did not repeat them.

## Restore and cleanup

- **P.**
  - Database: restored from the copy taken at 12:15 with the server stopped, so schema 127 and 0 hosts rows.
  - Binaries: main 10e017a94, matching sha256 f63e5d3f... and 4e1d3def....
  - Source: detached at 10e017a94.
  - Server state: active, answers, and logs only the `browser's disk image` WARN.
  - Other services: spike-proxy and spike-serve are still active.
- **H.**
  - aether-host was stopped and disabled, and its unit file deleted.
  - /usr/local/bin/aether-server and cloudfield-server were removed, along with both data directories (D, D-noserve).
  - `iptables -S OUTPUT` shows only `-P OUTPUT ACCEPT`.
  - No `v1495*` units remain.
- **linkmon.** Active the whole time, with 0 `drop` lines. Port 22 was never touched, and neither machine was rebooted.
