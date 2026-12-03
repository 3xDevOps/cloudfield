# PR #1437 (`feat/host-store`, 7b29e136e) on a one-machine test server

Server: a real Cloudfield server for session VMs on `<server>` (the second
test server, /tmp/mm/verify/HOWTO-2.md), mock agents only. Scripts:
`/tmp/mm/verify/scripts2/`. Full outputs: `raw/` (`raw/out/` is the
machine's `~cf/verify/out`). Sessions: W `fake` Standard `ticks 5400`
(working), S Enhanced `demo` (asleep after the 5 min idle default), C1 and
C2 closed, N a new launch per drive.

## 1. Baseline on main

The server was rebuilt at the branch's merge base with main, so the update
carries only this pull request.

```
$ sh scripts2/baseline.sh /tmp/mm/verify/1437 3155192aef97b19d165187bcadb6edc4323de164
05:48:57 rebuilt and installed main at 3155192aef97b19d165187bcadb6edc4323de164
05:48:59 launched W run-pz8eyab4x0 agent=fake mode=standard task=ticks 5400
05:49:00 launched S  agent=claude mode=enhanced task=demo        (no id: the launch failed, below)
05:49:05 closed C1: session run-h130dvmge0 abandoned
05:49:10 closed C2: session run-504p6kvmfq abandoned
05:49:12 reopen C2 on main: session run-504p6kvmfq running
05:49:23 C2 matches [Closed]                                     (closed again)
```

The first S failed to boot on the main build (`raw/out/baseline/launch.txt`):

```
aether: rpc error -32603: session run-kpynm5j4qc failed: provisioning: start container: runtime:
the host could not start the container now: vm runtime: VM run-kpynm5j4qc failed to boot: mount
volumes: mount home 3 at /root/.gemini/oauth_creds.json: interrupted system call
```

A replacement S was launched by hand on main (`scripts2/replace-s.sh`):

```
05:59:21 replacement S launched by hand: run-rq778e8jh5
06:04:39 S matches [(asleep)] after 565s: run-rq778e8jh5 Waiting (asleep)
```

A launch, a sleep, a wake and a close on main (`raw/out/main-drive/steps.log`):

```
05:49:24 launched N run-6kwr9bny8r agent=claude mode=enhanced task=demo
05:55:10 N matches [(asleep)] after 340s
05:55:11 wake N: session run-6kwr9bny8r needs-attention
05:55:11 N after wake (0s): run-6kwr9bny8r Waiting ...; ssh: awake
05:55:12 N matches [Closed]
```

Three timed restarts on main (`systemctl restart` to the first answered
`cloudfield sessions`; to the journal line `scheduler: recovery: sessions done`):

```
main-restart-1 restart client_answers=0.16s recovery_done=0.11s recovery_took=24ms
main-restart-2 restart client_answers=0.16s recovery_done=0.12s recovery_took=21ms
main-restart-3 restart client_answers=0.16s recovery_done=0.11s recovery_took=21ms
```

State after the restarts (`cloudfield sessions`, this proof's rows):

```
run-pz8eyab4x0  Working           fake    standard  ...  ticks 5400
run-rq778e8jh5  Waiting (asleep)  claude  enhanced  ...  demo
run-h130dvmge0  Closed (asleep)   claude  enhanced  ...  demo
run-504p6kvmfq  Closed (asleep)   claude  enhanced  ...  demo
```

The database, read-only (`sqlite3 -readonly /var/lib/aether/aether.db`):

```
schema_version 126
rows per version, last 3: 126|1 125|1 124|1
hosts Error: in prepare, no such table: hosts
host_join_codes Error: in prepare, no such table: host_join_codes
host_workspaces Error: in prepare, no such table: host_workspaces
host_members Error: in prepare, no such table: host_members
select type, name from sqlite_master where name like '%host%'   -> (nothing)
```

## 2. Update to the branch

Fetch and build on the machine, stop, copy the database, replace the
binaries, start; then three restarts.

```
$ sh scripts2/update-to-branch.sh feat/host-store /tmp/mm/verify/1437
06:06:10 branch feat/host-store at 7b29e136e47f0a7cd878fc99dceb3a6186d2a759; main build was 3155192aef97b19d165187bcadb6edc4323de164
06:06:22 server stopped; database copied: -rw------- 1 root root 1183744 Dec  3 06:06 aether.db
06:06:22 client binary differs from main's; replaced
branch-first-start start client_answers=0.14s recovery_done=0.09s recovery_took=20ms
branch-restart-1 restart client_answers=0.16s recovery_done=0.11s recovery_took=23ms
branch-restart-2 restart client_answers=0.17s recovery_done=0.12s recovery_took=21ms
branch-restart-3 restart client_answers=0.15s recovery_done=0.10s recovery_took=23ms
```

The diff from the main build is the pull request's 16 files
(`raw/out/update/diffstat.txt`: 2328 insertions, 13 deletions).

## 3. After the update

The migration ran once, 126 to 127; the four tables exist and are empty:

```
schema_version 127
rows per version, last 3: 127|1 126|1 125|1
hosts 0
host_join_codes 0
host_workspaces 0
host_members 0
table|host_join_codes  table|host_members  table|host_workspaces  table|hosts
index|idx_host_members_member  index|idx_host_workspaces_workspace
index|sqlite_autoindex_host_members_1  index|sqlite_autoindex_host_workspaces_1
index|sqlite_autoindex_hosts_1  index|sqlite_autoindex_hosts_2
```

The tables' `CREATE` text is in `raw/out/update/after-update/schema-hosts.sql`
and matches migration v127 in `internal/store/migrate.go` on the branch.

Every session from step 1, then a new launch, sleep, wake and close:

```
$ sh scripts2/drive.sh /tmp/mm/verify/1437
06:07:58 W working: run-pz8eyab4x0 Working; ticks.log last line then [tick 1117 ...] 5 s later [tick 1122 ...]
06:07:58 S matches [(asleep)] after 0s: run-rq778e8jh5 Waiting (asleep)
06:07:59 wake S: session run-rq778e8jh5 needs-attention
06:07:59 S after wake: run-rq778e8jh5 Waiting ...; ssh: awake
06:07:59 C1 matches [Closed] after 0s: run-h130dvmge0 Closed (asleep)
06:08:02 reopen C1: session run-h130dvmge0 running
06:08:12 C1 after reopen: run-h130dvmge0 Working            (then closed again)
06:08:14 launched N run-q7cw0mprz6 agent=claude mode=enhanced task=demo
06:13:35 N matches [(asleep)] after 315s
06:13:36 wake N: session run-q7cw0mprz6 needs-attention
06:13:36 N after wake (0s): ...; ssh: awake
06:13:37 N matches [Closed]
```

Second view, the database after the drive (read-only):

```
schema_version 127
W run-pz8eyab4x0|running   S run-rq778e8jh5|needs-attention   C1 run-h130dvmge0|abandoned
C2 run-504p6kvmfq|abandoned   N run-q7cw0mprz6|abandoned
hosts 0  host_join_codes 0  host_workspaces 0  host_members 0
```

`cloudfield-server status` and `cloudfield sessions` read as on main (only
the free memory and disk figures and the count's time differ:
`raw/out/baseline/after-restarts/` against `raw/out/branch-drive/after-drive/`).

Journal: warning and error lines since the update, normalised, against main's:

```
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(nothing)
```

The branch printed one kind of line, which main printed too:
`WARN vm runtime: build the browser's disk image=aether/browser:test ... No such image`
(no browser image is built on this test server).

## 4. Should see new

Nothing a person sees: the pull request is inert. Nothing new was seen.

## 5. Restore

Not done: the lead asked to keep this build for #1471, which is stacked on it.
