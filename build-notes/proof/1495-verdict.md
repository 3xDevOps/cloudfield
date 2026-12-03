FAIL (one timing claim: a cut shows `unreachable` after 42 s, not within the 30 s the docs give or the 40 s the steps give; everything else matched)

Build: `origin/feat/host-link` at 1cc66e601 merged with `origin/main`
10e017a94 on P (local branch `verify-1495`, merge 48bc7ed10, clean, never
pushed). #1477 is NOT on main: its commits come in through this branch.
Server binary sha256 6205f542...; the same file was copied to H as
/usr/local/bin/aether-server (the name `aether-host.service` runs) with the
link cloudfield-server. Baseline: main 10e017a94 rebuilt on P.
H data directory: `/var/lib/cf-host-1495` (`--data-dir`). The default
/var/lib/aether exists on H holding the spike's build cache and spike
directories (no aether.db, no homes/, so it would have been accepted).

## The FAIL

Step 3, `raw/step3-cut.txt` (and again in `raw/status-unreachable.txt`):
cut at 10:11:59 (`iptables -I OUTPUT -d <primary> -p tcp --dport 2222 -j DROP`
on H); `host status` read `connected ... round trip 0.7 ms`, exit 0, at
+34 s and +39 s; at 10:12:43 `link: unreachable since 10:12:41 UTC: the
primary answered no heartbeat for 42s`, exit 3. The repeat: cut 10:21:56,
unreachable since 10:22:37, "for 42s". docs/machines.md says "The link is
up while a heartbeat was answered within 30 seconds" and "no answer for 30
seconds" triggers a redial; the builder's step says "wait 40 s; host status
-> unreachable". Source: internal/hostlink/link.go checks `time.Since(heard)
> l.grace` (30 s) only after a heartbeat that itself waited `grace/3` (10 s)
and then makes "one more try" of up to 10 s, so 40-50 s is what the code
does. Either the docs or the code should change; I did not change either.

## Shown

- Never joined: `host status` (default dir and `--data-dir`) prints `the
  link to the primary is not connected: this machine has not joined a
  Cloudfield server: no .../host/link.json; run ...`, exit 3.
- Step 1: `host join-code --address <primary>:2222` prints the code, the
  server id and the line to run. `host join` at a pty: hidden prompt (code
  not echoed), server id shown, `join? [y/N] y`, `joined as host
  host-8qpgk3j72y, mode joined`, `started aether-host.service`, key
  fingerprint = P's hosts row key (`ssh-keygen -lf` both sides). P journal:
  `a host joined`, `host connected`, `host reported` (plus one `host
  disconnected; its link is unreachable` in the same second, when the join's
  own connection closed; again on the re-join).
- Secret: 0 in H's data dir, unit file, H's whole journal this boot (48,664
  lines), 364 `ps` samples at 0.1 s during the join, root's/cf's shell
  history (none exist); 0 in P's server journal and database files. Same on
  the re-join.
- Files: dir, ssh/, host/ 0700 root:root; `ssh/host_ed25519_key` 0600 (no
  .pub); `host/link.json` 0600 (primary, server_id, host_id);
  `host/status.json` 0600; unit /etc/systemd/system/aether-host.service 0644,
  `ExecStart=/usr/local/bin/aether-server host serve --data-dir ...`, enabled.
- Step 2: `link: connected since ..., round trip 0.9 ms`, server id,
  `this machine: host host-..., mode joined`, exit 0; unit journal
  `hostlink: linked to the primary`.
- Step 3 return: rule removed 10:13:30, connected again 10:13:36 (6 s), no
  action. Dial errors in between: `dial tcp <primary>:2222: i/o timeout`.
- Step 4: three P restarts, H relinked each within 1-4 s (status sampled
  every 5 s never left `connected`); `systemctl restart aether-host`
  relinked at once. `systemctl is-enabled aether-host` = enabled, unit shown;
  a reboot was not run.
- Second copy: a second `host serve` on H with the same dir while the unit
  ran: `the primary refused this machine; trying again in a while ...
  reason="another machine is connected with this host's key" retry=5m0s`;
  P: `WARN sshd: a second machine connected with a host's key`; the unit
  stayed connected, its journal silent.
- Step 5: the code as the address: `that is the join code, not the server's
  address ...`, exit 1, output holds 0 lines with the secret. A code with
  another server id: `the machine at <primary>:2222 is not the Cloudfield
  server the join code named (server id q...)`, exit 1, no link.json.
- Step 6: removal (server stopped, removed_at set, started): H `link:
  refused since 10:18:46 UTC: this machine is not a host of this server`,
  exit 3, within 1 s of the start; unit journal `the primary refused this
  machine; trying again in a while ... retry=5m0s`. Key deleted, new code,
  `host join` -> `host-tye50z406n`, status names it.
- Step 7 on P: `/var/lib/aether holds aether.db: it is a Cloudfield
  server's data directory ...`, exit 1; P's /var/lib/aether/ssh unchanged.
- One machine with the host linked: W kept ticking, S woke, C1 reopened, N
  launched, slept (330 s; main 345 s), woke, closed; the only WARN line in
  either journal is the same `browser's disk image` line on main and branch;
  `cloudfield-server status` reads the same; member collab's session list
  answered (empty) before restore and after.
- linkmon: active, 0 `drop` lines from start to end; port 22 never touched.

Restart timings (client_answers / recovery_done; recovery took):
- main 10e017a94: 0.20/0.14 (23ms), 0.19/0.13 (21ms), 0.18/0.12 (20ms)
- branch, no host: first start 0.16/0.11 (23ms); 0.19/0.14 (29ms),
  0.19/0.13 (20ms), 0.17/0.12 (22ms)
- branch, host linked: 0.18/0.12 (29ms), 0.17/0.12 (28ms), 0.18/0.12 (22ms)
- restore on main: 0.17/0.12 (27ms)

## Not shown / notes

- P's view of a cut: during the 90 s cut P's two TCP connections stayed
  ESTABLISHED, `last_seen_at` stood still, and P logged nothing; when H
  redialed, the new connection took over and the old control was dropped
  without the `its link is unreachable` line (sshd/host_link.go logs it only
  when the dropped connection still held control). So the builder's "P's
  journal 'its link is unreachable' once the TCP connections drop" never
  had its condition met here. P's in-memory link state has no reader yet
  (no host.list), so the hosts row and journal were the only P views.
- A reboot of H (not run, by the brief).
- The refused pin join left a new key at `<dir>/ssh/host_ed25519_key` in its
  scratch dir (no link.json).
- The step-5 code typed as an argument is in H's sudo log by the person's
  own mistake; not counted.
- Sessions on H (step 1c).
- Restore: P is back on main 10e017a94 with the database copied at the
  update (09:59, after the baseline); the pre-proof copy (main 85ed6cddd)
  is at /var/lib/aether/verify/before-1495/. W and S closed.
- raw/scripts/scrub.sh is itself scrubbed (its patterns replaced).
