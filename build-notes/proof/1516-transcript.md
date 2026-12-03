# #1516 transcript: egress pieces, one-machine behaviour unchanged

All commands run from the lead's sandbox with `s=/tmp/mm/verify/scripts2`
and `R=/tmp/mm/verify/1516-scripts/remote-1516.sh` (a copy of the #1477
remote script with the merge branch `verify-1516` and a new `egress` step;
kept in raw/scripts/). Each step runs on `<server>` as user cf in a
transient unit. Full outputs under raw/out/.

Keep the schema-126 database the server had (main a3e8036d5) before main is
rebuilt at v127.

```
$ sh $s/h.sh -f pre.sh
saved: 40683646 aether 79861863 aether-server 1273856 aether.db 41 source-head
saved schema: 126
source head: a3e8036d5fb9311d40de0cffa4a590730256bde4
web/dist: .gitkeep
server: active
```

Step 1, baseline: rebuild `origin/main` 276d2a449 and install it (126 -> 127
on start), launch W (fake, working), S (mock Claude, Enhanced, falls
asleep), C1 and C2 (closed), drive a launch, sleep, wake and close, three
timed restarts.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 baseline 276d2a449c1a61f4c8d357052e608dbc9c43c924
rebuilt and installed main at 276d2a449c1a61f4c8d357052e608dbc9c43c924
reopen C2 on main: aether: rpc error -32603: runtime: the host could not start the container now: vm runtime: VM run-kg3wra5mwc failed to boot: mount volumes: mount home 0 at /root: interrupted system call
N matches [(asleep)] after 335s ... wake N: session run-m7ex1w96z0 needs-attention ... ssh: awake
N matches [Closed]
S matches [(asleep)]
main-restart-1 restart client_answers=0.18s recovery_done=0.13s recovery_took=29ms
main-restart-2 restart client_answers=0.17s recovery_done=0.12s recovery_took=23ms
main-restart-3 restart client_answers=0.18s recovery_done=0.13s recovery_took=23ms
schema_version 127; rows per version, last 3: 127|1 126|1 125|1
```

The C2 reopen on main hit the known main boot flake (EINTR mounting the
home, seen before on this machine, HOWTO-2.md); main's behaviour, not the
branch's.

Egress on main: `cloudfield workspace env egress on` (docs/environments.md
"Egress control"; `github.com` is on the default list), launch E (fake,
Standard), probe inside it with `cloudfield ssh`, restart the server, probe
again, read nftables, close E, `egress off`.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 egress main
list: workspace ws-pk7q5e1tss demo egress control on ; github.com listed: 1
launched E run-smhr7e02vc agent=fake mode=standard task=ticks 1200
$ cloudfield ssh E 'env | grep -i proxy | sort'
HTTPS_PROXY=http://<server>:3128   (and HTTP_PROXY, lower-case, NO_PROXY, NODE_USE_ENV_PROXY=1)
$ cloudfield ssh E 'curl -sI https://github.com; echo exit=$?'
HTTP/1.1 200 Connection established

HTTP/2 200
$ cloudfield ssh E 'curl -sI https://example.org; echo exit=$?'
HTTP/1.1 403 aether: egress to example.org denied; allow it with aether workspace env egress allow --workspace ws-pk7q5e1tss example.org
Content-Type: text/plain; charset=utf-8
Content-Length: 124
Connection: close

exit=56
$ cloudfield ssh E 'getent hosts github.com; echo exit=$?'
exit=2
$ cloudfield ssh W 'getent hosts github.com; echo exit=$?'   (W: no egress control)
<server>    github.com
exit=0
egress-main-restart restart client_answers=0.19s recovery_done=0.14s recovery_took=39ms
(after the restart: the same five outputs; W and E still Working)
nft: tables [table ip security table ip filter table ip nat table ip6 nat table ip6 filter table ip raw table inet aether_vm ]; rejects in inet aether_vm: 3; aether_vm_link table: 0
```

E's timeline on main (`cloudfield timeline <E>`), the note once before and
once after the restart:

```
312  2026-12-03 09:17:51   run-smhr7e02vc  workspace.timeline  note: aether: egress to example.org denied; allow it with aether workspace env egress allow --workspace ws-pk7q5e1tss example.org
319  2026-12-03 09:18:02   run-smhr7e02vc  workspace.timeline  note: aether: egress to example.org denied; allow it with ...
```

Step 2: fetch `feat/egress-pushed`, merge it into main's commit in a local
scratch branch (never pushed), build, stop, copy the database, install,
time the first start and three restarts.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 update feat/egress-pushed
branch feat/egress-pushed at 791332f4eadfba79ea08371174516e1f79234321 merged with main 276d2a449c1a61f4c8d357052e608dbc9c43c924 in local branch verify-1516 (never pushed): 8bf1fa02d84475e043518c71dd858d5dba8a7099
server stopped; database copied: -rw------- 1 root root 1347584 Dec  3 09:18 aether.db
client binary differs from main's; replaced
branch-first-start start client_answers=0.15s recovery_done=0.11s recovery_took=33ms
branch-restart-1 restart client_answers=0.16s recovery_done=0.12s recovery_took=28ms
branch-restart-2 restart client_answers=0.16s recovery_done=0.11s recovery_took=24ms
branch-restart-3 restart client_answers=0.17s recovery_done=0.12s recovery_took=30ms
```

The diff against main is the six files of the pull request (raw/out/update/diffstat.txt).
The client differs byte-wise though no client file changed (the build
stamps the source revision). Schema stays 127 (one row), `runs` and host
table schemas identical to main's, host tables empty, no run with a machine
or vm_generation set; server status differs only in free memory and the
count time.

Step 3: the sessions from step 1 on the branch, then a new launch, sleep,
wake and close.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 drive branch-drive
W working: ticks.log last line then [tick 586 ...] 5 s later [tick 591 ...]
wake S: session run-sbg3vy1fwr needs-attention
S after wake: Waiting ...; ssh: awake
reopen C1: session run-vrnedq895r running
C1 after reopen: run-vrnedq895r Working
launched N run-8m2qetchwg ... N matches [(asleep)] after 340s
wake N: session run-8m2qetchwg needs-attention; ssh: awake
N matches [Closed]
$ comm -13 baseline/journal-main.warnings.norm branch-drive/journal-branch.warnings.norm
(empty: no new warning or error line)
```

Step 4: the same egress drive on the branch.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 egress branch
launched E run-qr4vhaqzhh agent=fake mode=standard task=ticks 1200
github.com: HTTP/1.1 200 Connection established, HTTP/2 200 (before and after the restart)
example.org: HTTP/1.1 403 aether: egress to example.org denied; allow it with aether workspace env egress allow --workspace ws-pk7q5e1tss example.org ... exit=56 (before and after)
getent hosts github.com: E exit=2, W resolves, exit=0 (before and after)
egress-branch-restart restart client_answers=0.20s recovery_done=0.16s recovery_took=40ms
nft: tables [same seven]; rejects in inet aether_vm: 3; aether_vm_link table: 0
timeline notes naming egress denied: 2
diff main vs branch nft-tables: 0 lines
diff main vs branch nft-aether_vm-rejects: 0 lines
diff main vs branch nft-aether_vm: 16 lines
diff main vs branch nft-ruleset: 28 lines
```

The probe files differ from main's only in the `date` and `etag` headers
github.com sent. The three rejects, identical on both builds:

```
20:		iifname "aethervme*" reject
29:		iifname "aethervme*" reject with icmpx admin-prohibited
32:		iifname "aethervm*" reject with icmpx admin-prohibited
```

The `inet aether_vm` diff is only the DNS relay's two ports, which the
server picks at each start. A second diff on the machine, before the
addresses were scrubbed, masked the `:port` form; the four lines left differ
only in the `dport <port>` numbers, the addresses are the same
(raw/out/egress-branch/diff-nft-aether_vm-ports-masked.txt).
The rest of the ruleset diff is packet counters.

```
<   iifname "aethervm*" ip daddr { <server>, <server> } udp dport 53 dnat ip to <server>:33328
>   iifname "aethervm*" ip daddr { <server>, <server> } udp dport 53 dnat ip to <server>:56008
```

Step 5: restore main's binaries and the database copy from step 2, start,
check, close W and S.

```
$ REMOTE=$R sh $s/unit.sh /tmp/mm/verify/1516 restore
database copy and main binaries restored; source at 276d2a449c1a61f4c8d357052e608dbc9c43c924
restore-start start client_answers=0.17s recovery_done=0.11s recovery_took=30ms
active: active
$ sh $s/h.sh -u $s/after-restore-check.sh <restore epoch>
W ticks.log: tick 1079 ...
N (run-8m2qetchwg) in restored database: 0
N leftovers:
warnings since restore:
WARN vm runtime: build the browser's disk image=aether/browser:test error="... No such image: aether/browser:test"
session run-xb4p18e090 abandoned
session run-sbg3vy1fwr abandoned
active
```

That one warning is in every journal of this proof, main's included. After
the restore: schema 127, egress control off, the branch's E unknown to the
database with no checkout or scheduler leftovers, `aether-server` equal to
main's saved binary, `nft list tables` the same seven tables.
