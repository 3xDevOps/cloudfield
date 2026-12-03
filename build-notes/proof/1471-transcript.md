# PR #1471 (`feat/host-control`, 8b26380a2) on a one-machine test server

Server: the second test server on `<server>` (/tmp/mm/verify/HOWTO-2.md),
mock agents only, already on #1437's build (7b29e136e) with this proof's
sessions from /tmp/mm/verify/1437. The branch contains 7b29e136e
(`git merge-base --is-ancestor 7b29e136e origin/feat/host-control`: yes);
its head 8b26380a2 is 1f846fc26's three commits rebased onto it. Scripts:
`/tmp/mm/verify/scripts2/`. Full outputs: `raw/` (`raw/out/` is the
machine's cumulative `~cf/verify/out`; this proof's parts are
`update/` (06:14 on), `hosts/` and `branch-drive/` (06:16 on)).

## Update to the branch

```
$ sh scripts2/update-to-branch.sh feat/host-control /tmp/mm/verify/1471
06:14:06 branch feat/host-control at 8b26380a21232031f370690438a749148032efa1
06:14:11 server stopped; database copied: -rw------- 1 root root 1236992 Dec  3 06:14 aether.db
06:14:11 client binary differs from main's; replaced
branch-first-start start client_answers=0.14s recovery_done=0.09s recovery_took=21ms
branch-restart-1 restart client_answers=0.16s recovery_done=0.11s recovery_took=25ms
branch-restart-2 restart client_answers=0.18s recovery_done=0.12s recovery_took=16ms
branch-restart-3 restart client_answers=0.16s recovery_done=0.11s recovery_took=21ms
```

No migration (the branch adds none): `schema_version 127`, rows per version
`127|1 126|1 125|1`; the four host tables have 0 rows.

## A collaborator, made with Cloudfield's own commands

As the super admin `admin`, an invite code; a second client home on the same
machine with its own key links with it (`raw/out/hosts/collab-setup.log`):

```
$ cloudfield invite --ttl 3600
expires 2026-12-03T07:15:44Z
$ HOME=~cf/verify/collab cloudfield link 127.0.0.1:2222 --invite <code> --name collab
linked to 127.0.0.1:2222 as collab (collaborator)
$ cloudfield member list
ID              NAME    ROLE          PENDING
mem-7f1dfh8hv6  admin   super_admin
mem-akfhgyva9y  collab  collaborator
```

Each member runs `cloudfield gui --json` (one gateway each, on 127.0.0.1);
every call below is `curl -X POST -H 'Authorization: Bearer <token>' -H
'Content-Type: application/json' --data '<params>' http://127.0.0.1:<port>/api/v1/<method>`,
shown as request, answer, HTTP status (`raw/out/hosts/calls.log`).

## 1. host.list with no host, any member

```
admin:  POST /api/v1/host.list {}   -> {"hosts":[]}  HTTP 200
collab: POST /api/v1/host.list {}   -> {"hosts":[]}  HTTP 200
```

## 2. Super admin: an unknown host, a mode that cannot be set

```
admin: POST /api/v1/host.set {"host_id":"host-none","mode":"on"}
{"error":{"code":-32000,"message":"store: not found"}}                                    HTTP 404
admin: POST /api/v1/host.set {"host_id":"x","mode":"joined"}
{"error":{"code":-32602,"message":"host.set: mode must be named, on or off, not joined"}}  HTTP 400
```

## 3. Collaborator: host.set

```
collab: POST /api/v1/host.set {"host_id":"x","mode":"on"}
{"error":{"code":-32001,"message":"host.set: permission denied: this requires the super_admin role"}}  HTTP 403
```

## 4. host.member.set without `allowed`

```
collab: POST /api/v1/host.member.set {"host_id":"x"}
{"error":{"code":-32602,"message":"host.member.set: allowed is required, true or false"}}  HTTP 400
admin:  POST /api/v1/host.member.set {"host_id":"x"}
{"error":{"code":-32602,"message":"host.member.set: allowed is required, true or false"}}  HTTP 400
```

## 5. One planted host

A fresh ed25519 key made on the machine (`ssh-keygen -t ed25519`; the
private half deleted at once), its public line inserted as
web/e2e/machines-hosts.spec.ts does:

```
$ sudo sqlite3 /var/lib/aether/aether.db "INSERT INTO hosts (id, name, public_key, joined_at)
    VALUES ('host-verify0001', 'build-box', '<ssh-ed25519 line>', <now ns>)"
rows: host-verify0001|build-box|joined|0|||||      (id, name, mode, session_cap, enabled_by,
                                                    enabled_at, removed_at, joined_addr, last_addr)
```

```
admin: POST /api/v1/host.list {}
{"hosts":[{"id":"host-verify0001","name":"build-box","fingerprint":"SHA256:<fingerprint>","mode":"joined",
 "session_cap":0,"link":"never","joined_at":"2026-12-03T06:15:45.217049368Z","home_allowed":false}]}  HTTP 200
CHECK fingerprint in host.list equals ssh-keygen -l of the planted key: yes
collab: POST /api/v1/host.list {}
{"hosts":[{"id":"host-verify0001","name":"build-box","fingerprint":"SHA256:<fingerprint>","mode":"joined",
 "session_cap":0,"link":"never","joined_at":"2026-12-03T06:15:45.217049368Z","home_allowed":false}]}  HTTP 200
```

Changes, each followed by the rows in the database (read-only):

```
admin: POST /api/v1/host.set {"host_id":"host-verify0001","mode":"named"}
{"id":"host-verify0001","name":"build-box",...,"mode":"named","session_cap":0,"link":"never",...,"home_allowed":false}  HTTP 200
rows: host-verify0001|build-box|named|0|mem-7f1dfh8hv6|1796278545305414301|||

admin: POST /api/v1/host.set {"host_id":"host-verify0001","session_cap":2}
{...,"mode":"named","session_cap":2,...}  HTTP 200
rows: host-verify0001|build-box|named|2|mem-7f1dfh8hv6|1796278545305414301|||

collab: POST /api/v1/host.workspace.set {"host_id":"host-verify0001","workspace_id":"ws-pk7q5e1tss","allowed":true}
{"error":{"code":-32001,"message":"host.workspace.set: permission denied: this requires the super_admin role"}}  HTTP 403
admin:  POST /api/v1/host.workspace.set {"host_id":"host-verify0001","workspace_id":"ws-pk7q5e1tss","allowed":true}
{...,"session_cap":2,...,"home_allowed":false,"workspaces":["ws-pk7q5e1tss"]}  HTTP 200
rows: host_workspaces: host-verify0001|ws-pk7q5e1tss|mem-7f1dfh8hv6

collab: POST /api/v1/host.member.set {"host_id":"host-verify0001","allowed":true}
{...,"mode":"named","session_cap":2,...,"home_allowed":true}  HTTP 200
rows: host_members: host-verify0001|mem-akfhgyva9y
```

A second host.list shows the changes, each member their own view:

```
admin:  {"hosts":[{...,"mode":"named","session_cap":2,"link":"never",...,"home_allowed":false,"workspaces":["ws-pk7q5e1tss"]}]}
collab: {"hosts":[{...,"mode":"named","session_cap":2,"link":"never",...,"home_allowed":true}]}
```

The collaborator's view has no `workspaces`. Neither view has an address:
the wire struct `protocol.Host` has no address field, and the row's
`joined_addr` and `last_addr` are empty for a planted host.

Remove:

```
collab: POST /api/v1/host.remove {"host_id":"host-verify0001"}
{"error":{"code":-32001,"message":"host.remove: permission denied: this requires the super_admin role"}}  HTTP 403
admin:  POST /api/v1/host.remove {"host_id":"host-verify0001"}   -> {}  HTTP 200
rows: host-verify0001|build-box|named|2|mem-7f1dfh8hv6|1796278545305414301|1796278545510434090||
      host_workspaces: (none)   host_members: (none)
admin:  POST /api/v1/host.list {}   -> {"hosts":[]}  HTTP 200
collab: POST /api/v1/host.list {}   -> {"hosts":[]}  HTTP 200
admin:  POST /api/v1/host.remove {"host_id":"host-verify0001"}
{"error":{"code":-32000,"message":"store: not found"}}  HTTP 404
```

The removed row stays with `removed_at` set (as #1437 says: its key stays
refused); its allow-list rows are gone.

The audit history (`raw/out/hosts/audit.txt`): every change call, refused or
not, with the host as target; no row for host.list.

```
$ cloudfield audit --limit 15
SEQ  TIME                 MEMBER          VIA  METHOD              TARGET           OUTCOME
13   2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.remove         host-verify0001  error -32000
12   2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.remove         host-verify0001  ok
11   2026-12-03 06:15:45  mem-akfhgyva9y  cli  host.remove         host-verify0001  error -32001
10   2026-12-03 06:15:45  mem-akfhgyva9y  cli  host.member.set     host-verify0001  ok
9    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.workspace.set  host-verify0001  ok
8    2026-12-03 06:15:45  mem-akfhgyva9y  cli  host.workspace.set  host-verify0001  error -32001
7    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.set            host-verify0001  ok
6    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.set            host-verify0001  ok
5    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.member.set     x                error -32602
4    2026-12-03 06:15:45  mem-akfhgyva9y  cli  host.member.set     x                error -32602
3    2026-12-03 06:15:45  mem-akfhgyva9y  cli  host.set            x                error -32001
2    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.set            x                error -32602
1    2026-12-03 06:15:45  mem-7f1dfh8hv6  cli  host.set            host-none        error -32000
```

(`VIA cli`: the `cloudfield gui` gateway reaches the server over the
member's SSH connection.)

The console commands the pull request adds are not reachable yet, as its
description says (registered with B2):

```
$ sudo cloudfield-server host list
aether-server: unknown command "host"
exit 2
```

## Sessions and restarts on the branch (BRIEF.md step 3)

```
$ sh scripts2/drive.sh /tmp/mm/verify/1471
06:16:17 W working: run-pz8eyab4x0 Working; ticks.log last line then [tick 1608 ...] 5 s later [tick 1613 ...]
06:16:17 S matches [(asleep)] after 0s: run-rq778e8jh5 Waiting (asleep)
06:16:18 wake S: session run-rq778e8jh5 needs-attention
06:16:18 S after wake: ...; ssh: awake
06:16:21 reopen C1: session run-h130dvmge0 running
06:16:31 C1 after reopen: run-h130dvmge0 Working            (then closed again)
06:16:33 launched N run-79pksj2jk0 agent=claude mode=enhanced task=demo
06:22:00 N matches [(asleep)] after 320s
06:22:00 wake N: session run-79pksj2jk0 needs-attention
06:22:01 N after wake (0s): ...; ssh: awake
06:22:01 N matches [Closed]
```

Database after the drive: W running, S needs-attention, C1, C2, N abandoned;
`hosts 1` (the removed planted row), the other host tables 0.

Journal since this update, normalised, against main's baseline:

```
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
WARN gitengine: refused what a session VM reported run=run-<id> error="gitengine: receive objects of
session run-<id>: guest: objects run-<id>: rpc error: code = Canceled desc = context canceled"
```

Its context in `raw/out/branch-drive/journal-branch.log`: printed at
06:14:52 by the stopping server process (pid 127185) between `Stopping
aether-server.service` and `Deactivated successfully`, during
`branch-restart-2`; W's in-flight report was cancelled by the stop. The new
process printed no such line.
