# #1477 on the test server: transcript

Pull request #1477, branch `feat/host-join` at 4a3bba78c. Built as a local
merge with `origin/main` a3e8036d5 (branch `verify-1477` on the machine,
never pushed; merge commit bc204dc41, clean). Baseline: `origin/main`
a3e8036d5 rebuilt. Full outputs under `raw/`; scripts under `raw/scripts/`
(`remote-1477.sh` is `scripts2/remote.sh` with the update step building the
merge; `hostjoin.sh` is part B). `<server>` replaces the machine's name and
addresses; `<secret>` replaces the secret half of every join code.

## 0. Before the proof

The server ran #1472's build on a schema-127 database, which main refuses
(`store: database schema version 127 is newer than this binary supports`).
No schema-126 copy was left on the machine. The database and binaries were
kept, then v127 was undone on the live file with the server stopped (v127
only creates four tables and two indexes):

```
$ sudo sh prep.sh
saved: 36503714 aether 64655522 aether-server 1253376 aether.db 41 source-head
saved schema: 127
web/dist now: .gitkeep          (#1472's built page moved aside so main's go build does not embed it)
hosts rows before undo: 3
live schema now: 126
host names left in sqlite_master: 0
integrity: ok
foreign keys: 0 problems
```

The pre-proof copy is at `/var/lib/aether/verify/before-1477/` on the machine.

## A. One machine, main against the branch (BRIEF.md steps 1-5)

Baseline on main a3e8036d5 (`raw/out/baseline/steps.log`, `raw/out/main-drive/steps.log`):

```
07:02:49 rebuilt and installed main at a3e8036d5fb9311d40de0cffa4a590730256bde4
07:02:52 launched W run-4576zgnb7k agent=fake mode=standard task=ticks 5400
07:02:53 launched S run-vf0cf1x9g7 agent=claude mode=enhanced task=demo
07:03:00 C1, C2 closed; 07:03:12 C2 reopened Working, closed again
07:03:14 launched N; 07:09:06 N asleep after 345s; woke (ssh: awake); closed
07:09:08 S matches [(asleep)]
main-restart-1 restart client_answers=0.18s recovery_done=0.14s recovery_took=24ms
main-restart-2 restart client_answers=0.17s recovery_done=0.11s recovery_took=17ms
main-restart-3 restart client_answers=0.16s recovery_done=0.11s recovery_took=23ms
schema_version 126
```

Update to the merge, database copied with the server stopped, server and
client replaced (`raw/out/update/`):

```
branch feat/host-join at 4a3bba78c9af96673e5ab33e1e04acd246d56f36 merged with main a3e8036d5fb9311d40de0cffa4a590730256bde4 in local branch verify-1477 (never pushed): bc204dc41fe45345fa9002eb1c4883d4399a84b3
server stopped; database copied: aether.db 1265664 bytes
client binary differs from main's; replaced
branch-first-start start client_answers=0.15s recovery_done=0.09s recovery_took=21ms
branch-restart-1 restart client_answers=0.17s recovery_done=0.12s recovery_took=21ms
branch-restart-2 restart client_answers=0.16s recovery_done=0.10s recovery_took=20ms
branch-restart-3 restart client_answers=0.16s recovery_done=0.11s recovery_took=20ms
schema_version 127
rows per version, last 3: 127|1 126|1 125|1
hosts 0 / host_join_codes 0 / host_workspaces 0 / host_members 0
```

Drive on the branch (`raw/out/branch-drive/steps.log`):

```
W working: ticks.log last line then [tick 568 ...] 5 s later [tick 573 ...]
S matches [(asleep)]; wake S: needs-attention; S after wake: Waiting; ssh: awake
C1 Closed; reopen C1: running; C1 after reopen: Working; closed again
launched N run-5yaz54hrgs; N asleep after 325s; woke (0s), ssh: awake; closed
```

New warning lines against main's journal (`comm -13` of the normalised
files): none. Both journals have the same single warning, `vm runtime:
build the browser's disk image=aether/browser:test ... No such image`.

## B. A host joining, from the console and plain OpenSSH

All from `raw/out/hostjoin/log.txt`, the server on the merge build, run as
user `cf` on the machine. Keys k1 and k2 are throwaway ed25519 keys made
there (k1 SHA256:iq7g7g7w..., k2 SHA256:NdGaOocV...), deleted at the end.

### B1. A join code

```
$ sudo cloudfield-server host join-code
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
(valid for 30 min, until 2026-12-03 07:48 UTC, 5 attempts; it replaces any earlier code)
this server: <server>:2222, server id 7alouzseon7lupftqn7civ4eoh
exit 0
```

The row (hash shortened):

```
id | hash | expires_at (ns) | expires (UTC) | attempts_left
1|4df617ce69b7...(64)|1796284129562634038|2026-12-03 07:48:49|5
CHECK stored hash = sha256 of the printed code: yes
CHECK the code's secret part appears in the database files: 0 lines
CHECK expiry - now = 1800 s
```

### B2. A bad port

```
$ sudo cloudfield-server host join-code --address <server>:65536
aether-server: --address "<server>:65536": want the host:port a host dials, such as server.example:2222
exit 1
1|4df617ce69b7...(64)|1796284129562634038|2026-12-03 07:48:49|5
CHECK row unchanged (all columns): yes
```

### B3. A second code replaces the first

```
$ sudo cloudfield-server host join-code
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
rows: 1
1|072447b5688a...(64)|1796284129758875674|2026-12-03 07:48:49|5
CHECK one row, hash = sha256 of the second code: yes; differs from the first: yes
```

### B4a. User `host` with an unknown key

```
$ ssh -i <k1> -l host -p 2222 -o IdentitiesOnly=yes -o BatchMode=yes 127.0.0.1 -N
this machine is not a host of this server
host@127.0.0.1: Permission denied (publickey).
exit 255
```

### B4b. Wrong codes, then the right one after the attempts are spent

Try 1 is the first code, which B3 replaced; tries 2 to 5 are the server id
with the secret `aaaaaaaaaaaaaaaa`. The row's `attempts_left` after each:

```
try 1: wrong join code                                    attempts_left 4
try 2: wrong join code                                    attempts_left 3
try 3: wrong join code                                    attempts_left 2
try 4: wrong join code                                    attempts_left 1
try 5: this join code has no attempts left: run `sudo cloudfield-server host join-code` on the server for a new one
                                                          attempts_left 0, hash '' (length 0)
try 6, the right (second) code:
       this join code has no attempts left: run `sudo cloudfield-server host join-code` on the server for a new one
                                                          attempts_left 0
each: <user>@127.0.0.1: Permission denied (publickey).  exit 255
```

The fifth wrong try already answers "no attempts left", not "wrong join
code": it is the last attempt and the store forgets the hash on it
(`internal/store/hosts.go`, `JoinHost`). A user name that is not a code:

```
$ ssh -i <k1> -l host-join:nonsense ... 127.0.0.1 -N
not a join code: a join code looks like <server id>-<secret>, as `cloudfield-server host join-code` printed it
```

`hosts` stays empty: k1 never joined.

### B4c. A fresh code and key k2 join

```
$ sudo cloudfield-server host join-code
join code: 7alouzseon7lupftqn7civ4eoh-<secret>
1|cef9e892e068...(64)|1796284130748899120|2026-12-03 07:48:50|5
$ ssh -i <k2> -l host-join:7alouzseon7lupftqn7civ4eoh-<secret> -p 2222 ... 127.0.0.1 -N -v
debug1: Server accepts key: /home/cf/verify/hj-keys/k2 ED25519 SHA256:<fingerprint> explicit
Authenticated to 127.0.0.1 ([127.0.0.1]:2222) using "publickey".
debug1: Entering interactive session.
exit 124          (still connected when `timeout 8` ended it)
```

No banner or text on success. Rows after:

```
host_join_codes rows: 0
id | name | mode | session_cap | joined_at | joined_addr | release | protocol | last_seen_at | last_addr | removed_at | key
host-bqpxq26gws||joined|0|1796282330863625252|127.0.0.1:36176||0||||ssh-ed25519 AAAAC3NzaC1lZDI1NT...
CHECK fingerprint of the stored key SHA256:NdGaOocV... = ssh-keygen -lf k2.pub SHA256:NdGaOocV...: yes
```

Journal: `INFO sshd: a host joined host=host-bqpxq26gws name="" key=SHA256:<fingerprint> addr=127.0.0.1:36176`.

### B4d. User `host` with k2: accepted, and nothing but its own channels

```
$ timeout 5 ssh -v -N -i <k2> -l host 127.0.0.1 -p 2222
Authenticated to 127.0.0.1 ([127.0.0.1]:2222) using "publickey".
exit 124 (still connected when timeout ended it)

$ ssh -i <k2> -l host ... 127.0.0.1 -tt                 # shell
channel 0: open failed: unknown channel type: unsupported channel type
$ ssh -i <k2> -l host ... 127.0.0.1 -T                  # session channel, no command
channel 0: open failed: unknown channel type: unsupported channel type
$ ssh -i <k2> -l host ... 127.0.0.1 echo hello          # exec
channel 0: open failed: unknown channel type: unsupported channel type
$ ssh -i <k2> -l host ... 127.0.0.1 -W 127.0.0.1:22     # direct-tcpip
channel 0: open failed: unknown channel type: unsupported channel type
stdio forwarding failed
$ ssh ... -N -L 127.0.0.1:47777:127.0.0.1:22, then nc 127.0.0.1 47777
channel 1: open failed: unknown channel type: unsupported channel type
nc through the forward: []
$ ssh ... -N -o ExitOnForwardFailure=yes -R 127.0.0.1:47778:127.0.0.1:22   # global request
Error: remote port forwarding failed for listen port 47778
$ sftp -b - -i <k2> -P 2222 host@127.0.0.1
channel 0: open failed: unknown channel type: unsupported channel type
Connection closed
```

### B4e/f. Keys under the other kind of user

```
$ ssh -i <member's ~/.ssh/id_ed25519> -l host ... -N
this machine is not a host of this server
host@127.0.0.1: Permission denied (publickey).
$ ssh -i <k2> -l aether ... -N                          # aether = the member's SSH user in its config.json
this key is a host's: it signs in no member
aether@127.0.0.1: Permission denied (publickey).
$ ssh -i <member's key> -l aether ... -N
exit 124                                                 # accepted, held open
```

### B6. Members while a host connection is open

A loop kept `ssh -N -l host` with k2 open; all of B6 fell inside its first
connection, which the server closed at its 30 s idle limit (no channel
opened):

```
host connections open now: 1
$ cloudfield sessions          -> full list, W Working, S Waiting (asleep)  (exit 0)
$ cloudfield session "demo" --agent claude --mode enhanced
session run-0d4httxws8 running
after 5s: run-0d4httxws8 Waiting claude enhanced admin admin demo demo
cloudfield logs: ... assistant: pong
$ cloudfield close run-0d4httxws8 --outcome abandoned --force
session run-0d4httxws8 abandoned
host connections open now: 1
host connection 07:19:20 to 07:19:50: 30.09 s, exit 255 Connection to 127.0.0.1 closed by remote host.
```

### B5. host.list and removal

The branch has no control methods (`internal/protocol/hosts.go` names
`host.list` and `host.remove`; nothing serves them), so the database row is
the view, and removal is `removed_at` set with the server stopped:

```
host-bqpxq26gws||joined|0|1796282330863625252|127.0.0.1:36176||0||||ssh-ed25519 AAAAC3NzaC1lZDI1NT...
$ sudo systemctl stop aether-server
$ sudo sqlite3 /var/lib/aether/aether.db "UPDATE hosts SET removed_at = 1796282391680963192 WHERE id = 'host-bqpxq26gws'"
$ sudo systemctl start aether-server
client answers after 1 s
host-bqpxq26gws||joined|0|...||0|||1796282391680963192|ssh-ed25519 ...
$ ssh -i <k2> -l host ... -N
this machine is not a host of this server
host@127.0.0.1: Permission denied (publickey).
$ ssh -i <k2> -l host-join:<the spent third code> ... -N
this server has no join code waiting: run `sudo cloudfield-server host join-code` on the server for a new one
$ cloudfield sessions          -> exit 0, W Working, S Waiting (asleep)
```

`last_seen_at` and `last_addr` stay empty: per `hostDisconnected` they are
written only for a host that was heard (a `Hello` on the control channel),
which plain ssh cannot send.

### Journal during B

```
journal lines: 18, with host/join: 1, WARN/ERROR: 2   (both the browser-image warning above)
CHECK journal lines holding a code's secret part: 0   (first code)
CHECK journal lines holding a code's secret part: 0   (second code)
CHECK journal lines holding a code's secret part: 0   (third code)
throwaway keys deleted: yes
```

## Restore

```
database copy and main binaries restored; source at a3e8036d5fb9311d40de0cffa4a590730256bde4
restore-start start client_answers=0.16s recovery_done=0.12s recovery_took=34ms
schema_version 126; no host tables
active: active
W ticks.log: tick 1052 ...            (W still working after the restore)
N and run-0d4httxws8 in restored database: 0; leftovers: none
warnings since restore: the browser-image warning only
session run-4576zgnb7k abandoned; session run-vf0cf1x9g7 abandoned
```
