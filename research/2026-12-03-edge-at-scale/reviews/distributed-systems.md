# Review: distributed systems (relay and connection-holding services)

Reviewer role: a senior distributed-systems engineer who has run relay and
connection-holding services at scale. Reviewed
`docs/plans/2026-12-03-edge-at-scale.md` against `evidence/02`, `03`, `06`,
the harness under `measure/`, and the code at `origin/main` (`b38b32453`,
read 2026-12-03). The plan was written at `6f177c29b`; three edge commits
landed since (#1418, #1463, #1475) and are taken into account.

Scratch experiments are outside the repository because this reviewer may
write only this file. They are described closely enough here to rerun:

- **E1, `/tmp/rvbench/main.go`**: N goroutines, each with a 10 s deadline
  (the handshake deadline), run on one SQLite file opened with the edge's
  own DSN (`internal/edge/store/edgestore.go:99-100`, modernc.org/sqlite
  v1.58.0 as in `go.mod:47`). Each does a read, the edge's
  `enrollQuery` with unchanged values (`store/servers.go:81-83`), and,
  with `-tx`, a `BEGIN IMMEDIATE` transaction with one `UPDATE`. The test
  compares the pool as built (no `SetMaxOpenConns`) with
  `SetMaxOpenConns(k)` plus `SetMaxIdleConns(k)`. It ran under
  `GOMAXPROCS=2 taskset -c 6,7`, like the storms, with `nproc` 8 and a
  load average of about 3 to 5.
- **E2, `/tmp/rvscan/scan_test.go`**: the per-connect scan in
  `relay/connect.go:409-418` (iterate `r.conns`, two field compares) at
  3,840, 38,400 and 100,000 entries. `GOMAXPROCS=1`, one CPU.

## Findings

### F1. The mechanism in verdict item 1 is incomplete, and step 2's main remedy points at the wrong statement

> "Each reconnect makes two committed database writes and they queue on
> SQLite's one write lock."

> Step 2: "write a reconnecting server's owner and directory only when
> they changed, bound the store's connections ..."

**Why it is wrong.** The evidence shows the collapse with **no committed
write at all**. The as-built storms (no owner report, no directory, no
origin recording) failed 2 of 5 kill restarts at 3,000 servers on tmpfs
(`02-measurements.md` section 6). `EnrollServer` with the same values
writes 0 WAL frames (Verification, "Writes of one re-enrollment"). The
verifier's dump of the failed as-built 3,000 run
(`measure/out/verify/v-storm-tmpfs-kill-3000-b.logsummary.txt`) has
2,280 goroutines in `store.(*Store).EnrollServer` and 2,266 in
`_sqlite3BtreeBeginTrans`. Its refusals are 12,628
`enroll server: context deadline exceeded` and only 81 elsewhere. The
2,000-server run with agent messages
(`v-storm-tmpfs-kill-2000-agent-a.logsummary.txt`) also fails at
`enroll server` (8,076). The statement everyone waits on is the
unconditional `UPDATE servers ...` in `EnrollServer`
(`store/servers.go:68-83`). It takes the write lock whether or not it
changes a row. Step 2 does not name it.

E1 isolates the cause. Every enrollment opens its own SQLite connection:
the store sets no limit (`edgestore.go:101`), and database/sql keeps
only 2 idle connections (`defaultMaxIdleConns = 2`, Go 1.27
`database/sql/sql.go:965`). Thousands of connections then poll for one
lock.

| E1 case | Pool as built | Pool bounded to 4 | Bounded to 1 |
| --- | --- | --- | --- |
| tmpfs, 3,000, unchanged enroll only | all done, last at 8.19 s | all done, 0.40 s | 0.28 s |
| tmpfs, 3,000, plus an unchanged `BEGIN IMMEDIATE` transaction | **914 of 3,000** within 10 s | all done, 0.42 s | all, 2.83 s |
| ext4 `/tmp`, 1,000 / 2,000, unchanged transaction | 2.71 s / 4.52 s | 0.07 s / 0.50 s | - |
| ext4 `/tmp`, 3,000, unchanged enroll only | 4.31 s | 0.14 s | - |
| ext4 `/tmp`, 2,000, a transaction that **commits** (fsync) | **62 of 2,000** within 10 s (about 6 a second) | 573 of 2,000 (about 57 a second) | 668 of 2,000 |

Unchanged writes cost almost nothing in disk time. The unbounded pool
makes them 10 to 60 times slower, and a real commit drops from the disk's
50 to 80 a second (`02` section 5) to about 6.

**What the plan should say.** The verdict item: "The edge gives every
waiting handshake its own SQLite connection, and thousands of them
contend for the one write lock. Even a reconnect that changes nothing
takes that lock, and the storm collapses on tmpfs with no disk write.
Each committed write (2 per real reconnect) makes it worse." Rank
step 2's parts by evidence:

1. One write connection (`SetMaxOpenConns`/`SetMaxIdleConns` on a
   writer handle) and a separate pool for reads.
2. Skip **`EnrollServer`**, `TransferOwner` and `ReplaceDirectory` when
   nothing changed. Read and compare outside `BEGIN IMMEDIATE`: the DSN
   sets `_txlock=immediate` (`edgestore.go:100`), so a compare inside
   the existing transactions still takes the write lock. Under origin
   recording, `enrolled_at` changes on every reconnect
   (`servers.go:81-83`), so that column needs its own decision (batch it
   or drop it).
3. Refuse fast (F2).
4. Spread reconnects.

Severity: **changes a ranked step** (step 2's content and order) and
**changes a sentence** (verdict item 1).

### F2. "So handshakes wait in order instead of timing out" is false for database/sql, and bounding alone does not stop timeouts

> Step 2: "bound the store's connections so handshakes wait in order
> instead of timing out inside SQLite"

**Why it is wrong.** database/sql gives a freed connection to a random
waiter (`db.connRequests.TakeRandom()`, Go 1.27 `database/sql/sql.go:1554`).
There is no order. E1's last row shows that bounding restores the disk's
rate but does not stop timeouts: 573 to 668 of 2,000 committing
enrollments finished within the 10 s deadline, and the rest timed out.
Above the arrival rate the edge can serve, only shedding load prevents
the feedback loop the Verification section describes (a timeout leads
to a redial, which adds load). A failed directory store also closes the
control channel (`relay/control.go:693-695` at `origin/main`), which
turns database slowness into another reconnect.

**What the plan should say.** "Bound the store's connections, and admit
at most as many enrollments as the store can finish within the deadline.
Refuse the rest at once, before the store, so the server's own backoff
spreads them. During overload, a directory that cannot be stored is
retried later instead of closing the channel." A refused enrollment
already makes old agents back off (1 s to 60 s doubling,
`agent/agent.go:192-238`). This works for every server in the field,
since `MinVersion` is 1 (`proto/edgeproto.go:30`). Severity: **changes
a ranked step**.

### F3. "Spread reconnects over a window that grows with the number of servers" does not cover a crash, and collides with step 11

> Step 2: "spread reconnects over a window that grows with the number of
> servers"; Step 11: "Sessions at a regional relay survive an edge
> restart"

**Why it is wrong.**

- A server does not know the fleet size, so only the edge can scale the
  window. The edge can do it today, without a protocol change, through
  `Drain{RetryAfterMS, JitterMS}` (`relay/relay.go:149-153`, `:636`). The
  agent clamps each value to 60 s (`agent/session.go:33-45`). A drain is
  sent only on SIGTERM. A crash, an OOM kill or a lost host sends none.
  Agents then redial within 1 to 2 s (`agent.go:217`), and only F1 and
  F2 protect the edge.
- Step 11 needs the opposite. A server keeps its relayed sessions only
  for `CarriedGrace` = 30 s after its control connection ends
  (`proto/limits.go:69`; `agent/relay.go:211-240`). #1418, merged today,
  deliberately caps the redial window at 14 s while that grace runs
  (`agent/agent.go:206-217` at `origin/main`). Spreading enrollments
  over more than 30 s ends exactly the sessions step 11 exists to keep.
  The measured supply does not fit either: 1,000 servers with real
  messages needed 11 to 26 s on tmpfs and 100 to 106 s on ext4, with p90
  61 to 62 s (`02` Verification).

**What the plan should say.** Step 2 spreads through the drain hint and
says that a crash is covered only by F1 and F2. Step 11 states its
prerequisite: every server that holds relayed sessions re-enrolls
within the grace. That means one of these: step 2's no-write path proven
at the target size inside 30 s, the edge admitting relay-holding servers
first, or a longer grace while a drain is announced, which is a
protocol change. Severity: **changes a ranked step** (2 and 11).

### F4. "(c) mostly removes" the restart problem is unsupported: in the model's expected case regional relays carry nothing

> Decision 2: "(d) costs ten or more pull requests ... for a problem (c)
> mostly removes."

**Why it is wrong.** Step 11 keeps only connections at regional
relays. The model's expected case sets
`share_ssh_bytes_on_regional_relays` to 0.0 (`model/assumptions.json:98`,
"whether the hosted edge lists any relay is not established"). The
model output has "of them carried by regional relays: 0" at every size
(`python3 model.py`). The plan's own "People cut off by one restart"
row (12 / 120 / 1,200 / 12,000) is therefore unchanged by step 11 in the
expected case. Connections the edge splices itself drop on any restart
whatever step 11 does.

**What the plan should say.** "(c) removes the cut-off only for the
share of connections at regional relays. That share is 0 in the model
and not established in production (section 7, `aether_edge_carried_connections`
over `aether_edge_splices`). Choose between (c) and (d) after that
reading." Severity: **changes a ranked step** (the justification of the
decision 2 pick).

### F5. Step 11: the report has to carry the edge's signed grant, and the registry scans become quadratic in the storm

> Step 11: "the server reports the connections it still holds, the edge
> checks each against its tokens and blocks before keeping it"

**What is sound.** A server gains no new power over its own
connections. A regional relay checks the pass once and then copies
until either side closes (`regional/regional.go:170-196`, `pair`). Only
the cooperating server ends a carried connection (`agent/relay.go`
`carried`, `revokeDevice`), today as after step 11. Re-checking device
tokens and blocks before keeping a connection handles a device revoked
during the outage, as the plan says.

**What is missing.**

1. **Provenance.** If the report carries bare connection ids, a server
   can attribute connections to any account and device. The per-device
   count is not the concern: a carried connection counts against its
   device only at that server (`relay/connect.go:413-417`). The
   connection records of step 9 and the per-account usage of step 4
   are, because both would name accounts on the reporting server's word.
   The agent already holds the edge-signed `Grant` (account, device,
   server, connection, `proto/grant.go:39-53`). The report should carry
   it. The edge verifies its own signature, ignoring expiry, and checks
   `ServerID` is the reporter's, `Issuer` is its own origin, the
   connection id is new to it, and the named relay is still configured.
2. **Limits.** Re-adopted connections count against the 48 per server
   and 16 per device. Say which are dropped when a report exceeds them.
3. **Registry cost.** `enroll` scans every connection under the one
   mutex (`relay/control.go:239-243`), as do `unregister`
   (`:326-328`) and every connect (`connect.go:409-418`). Today the scan
   is empty right after a restart. With step 11 it holds the re-adopted
   connections, so N enrollments times C connections, all under one
   lock. E2 measured one scan at 0.069 ms with 3,840 entries, 0.66 ms
   with 38,400 and 11.5 ms with 100,000 (cache misses). At the expected
   10,000 servers and 38,400 connections, the enrollment scans alone
   hold the lock for about 3 to 7 s of the 30 s grace. At 100,000
   connections it is minutes. Index connections by server id first.

**What the plan should say.** Add these three to step 11's text. Its PR
count of 3 to 5 holds only with them. Severity: **changes a ranked step**.

### F6. Step 4 cannot "let a block end open connections" at regional relays, and relays cannot count bytes per server

> Step 4: "Count relayed bytes per server and account, export the top
> users, and let a block end open connections without a restart"; Data
> path verdict: "More relays where people are."

**Why it is wrong.** A regional relay counts only one total
(`regional/regional.go:83`, `:338`, `:405`). Its pass names no account or
device (`proto/regionalpass.go:19-31`), and it has no channel from the
edge. A connection there ends only when its server closes it. The abuser
in the plan's own scenario owns both ends ("One owner of both ends can
relay anything", section 6.2) and so controls the server that would
have to obey. Every relay added under "more relays where people are"
moves bytes out of reach of step 4's count and block. Per-server bytes
at a relay could be reported only by that same server.

**What the plan should say.** Step 4 has two parts. The edge's own
splices are as planned. At regional relays it needs a relay-to-edge
channel (or a pass the relay re-checks) carrying per-connection bytes
and a kill list. That is a protocol change for relays, not servers, so
it grows 2 to 3 pull requests by at least one. Until it exists, a block
does not stop an abuser who is routed through a relay. Severity:
**changes a ranked step**, and it is a failure mode of regional relays
the plan misses (question 6).

### F7. A rotation-capable key pin is the one protocol change that gets more expensive later

> Section 2, "Not recommended now", and section 6.3: "rotation of
> `edge_key`" is listed as missing, but no step adds it. Step 10 says only
> "document key custody".

**Why it matters.** Every server pins exactly one edge key. A different
key is refused with `edge key changed` until someone runs
`edge trust` by hand on that host (`agent/agent.go:288-290`;
`docs/edge.md:390-394`, `:1997-2003`). Rejecting several active edges,
a direct path and QUIC is right on the evidence. Each can ship later as
an optional capability next to `MinVersion` 1 servers, so postponing
them costs little. Key rollover is different. Unless shipped agents
accept a successor key signed by the current one, a compromise or a
buyer's rotation demand means a manual step on every server in the
field, and that set grows every month. It also bears on step 12, which
copies the key to a second host.

**What the plan should say.** Add a step: "The server accepts a next
edge key announced and signed by the pinned key. 1 to 2 pull requests,
now, so the installed base can follow a rotation." Severity: **changes a
ranked step** (a new one, early).

### F8. Manual DNS failover has the same split brain as automatic failover unless the old primary is fenced

> Step 12: "a second host with a replicated database and the key,
> switched by DNS by hand"; Decision 3: "(d) risks two edges running at
> once with one key."

**Why it is wrong.** The split brain is not specific to automatic
failover. Control connections are long-lived and never re-resolve DNS
while they stay up. A primary that looks lost to the operator but is
reachable to some servers (a partition, a provider console outage)
keeps those servers after the switch. Both edges then sign grants with
one key from diverging databases. A device revoked on one stays valid on
the other, and claims and owed deletions diverge. Evidence 06 (lines
328-345) lists split brain and the stale replica that "brings back
revoked device tokens" (`docs/edge.md:2016-2018`). The plan's step 12
drops both.

**What the plan should say.** Step 12's procedure: fence the old primary
before the DNS change (stop it through the provider, or withdraw its
address), and never fail back without carrying the newer database
across. A restore from an hourly backup (step 6) brings back up to an
hour of revoked device tokens, so list them and revoke them again after
a restore. Whether the hosted names sit behind a proxying CDN, which
decides whether a DNS change is instant or waits out the TTL, is not
established. Severity: **changes a sentence** (step 12, decision 3).

### F9. #1418 is merged, not an open draft, and it does bear on a restart

> Section 6.4: "**#1418** (open draft, another session's) ... It does
> not change what a restart of the edge does."

**Why it is wrong.** `gh pr view 1418` shows it merged at
2026-12-03T04:19:25Z as `678961a88`. #1463 (relay measurement after a
failed attach) merged too. #1418 caps the redial window at 14 s for
servers holding relayed sessions during the first 30 s after a drop
(`agent/agent.go:206-217`). With today's empty `Carried` after a restart
its effect is small, because the sessions close at the first enrollment.
It is, however, the mechanism step 11 relies on, and it constrains
step 2's spreading (F3).

**What the plan should say.** "Merged as #1418 (`678961a88`). It keeps
relay-holding servers redialing within 15 s while the grace runs. Step 11
depends on it and step 2 must not undo it." Severity: **changes a
sentence**.

### F10. The mutex: underrated for event storms, rightly dismissed for bytes; "6,000 to 12,000" is independent ceilings, not a run

> Section 1: "one 4-core, 8 GB host holds until roughly 6,000 to 12,000
> servers (model on measured costs)"; section 4: "contention on the one
> mutex ... (code; not measured under load)"

**Assessment.** The byte path takes no global lock once spliced. Only
the throttled pacer serializes, and only when a budget is spent. So the
mutex does not limit throughput, and the plan is right not to count it
there. Per event it costs O(connections) under the lock: connect
(`connect.go:409`), enroll (`control.go:239`), unregister (`:326`),
revoke and closeConns (`:728`; `relay.go:606`), noteHTTPLimit and
admitHTTP (`http.go:87`, `:108`). E2 puts one scan at 0.66 ms at the
expected 38,400 connections. Steady connects (33 a second at 10,000
servers, model) use about 2% of the lock. A mass reconnect while
connections are held, such as a region's network flapping or step 11,
serializes seconds of scans. The 6,000 to 12,000 range combines four
separately modeled ceilings (port 6,053, one core 6,719, writer 11,204,
memory 11,767). It is a model, and the plan labels it so. No combined
load ran.

**What the plan should say.** Keep the range, labeled "model, never run
as one load". Add to section 4's "does not hold": "per-event scans of
every connection under the registry mutex: 0.66 ms each at 38,400
connections (reviewer microbenchmark), harmless in steady load, seconds
in a mass reconnect while connections are held". Severity: **changes a
sentence**.

### F11. Note: the sign-in index is not a restart fix

> Step 2: "... index the sign-in lookup"

`SignIn` runs only on a browser GitHub sign-in (`service/oauth.go:187`,
per `02` section 5), and no storm path calls it. It belongs in its own
one-line step, so step 2's test ("rerun the storm") is not read as
covering it. Severity: **note**.

## Checked and sound

- Section 1 and the table quote the restart numbers correctly against
  `02` Verification: 1,000 recovered in 100 to 106 s at 10 ms `fsync`;
  2,000 failed 3 of 3; the updater needs 90% in 120 s
  (`scripts/edge-update.sh:89-90`, `:360-373`). The 2 CPUs and
  "more CPUs not established" are stated.
- The harness (`measure/fake.go`, `storm.go`) copies the agent's backoff
  line for line and, with `-agent-msgs`, the owner report and directory.
  Its bias without them is optimistic, as stated. One-member directories
  understate the cost of `ReplaceDirectory`, as section 8 says.
- Rejecting a direct path, QUIC and several active edges now is right on
  the evidence, apart from F7. `MinVersion` 1 means each can ship later
  as an optional capability without stranding old servers.
- Both strengths survive every step, with F5's grant check keeping
  step 9's records honest. None of steps 2, 3, 11 or 12 needs the relay
  to read SSH. All are edge-side or optional for a self-hoster.
- Step 3 (the updater's window scales with the count) is needed whatever
  step 2 achieves: on a disk where every reconnect writes, 10,000 servers
  need 4 to 7 minutes (`02` section 6, computed).
