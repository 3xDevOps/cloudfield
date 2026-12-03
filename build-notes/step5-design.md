# Step 5 design, v2: who relays the bytes, and a block that ends connections

Goal, as the owner approved it: relayed bytes per server and account at the
edge, top users exported, a block that ends open connections without a
restart; then the same at regional relays.

Design only. This v2 replaces v1 (not in these notes) and stands alone. It applies
the attack `step5-attack.md` (not in these notes; S1 to S8, nine wrong code claims) under the
lead's rulings; section 9 maps each finding to its fix and pull request.

Citations are `origin/main` at `9694411f9`. Between `3d6f036ad` (which v1 and
the attack cite) and `9694411f9` only `docs/privacy.md` changed, after line
515, so every code line cited by either is unchanged. Step 3's connection
index is cited from `origin/perf/edge-conn-index` (`82449eaa7`); step 4 from
an unpublished draft of the step 4 design (the published one is
`research/2026-12-03-edge-at-scale/step4/design.md` on main). Line counts of pull requests are
estimates.

Kept: SSH stays end to end (the edge and relays count bytes they copy and
never parse them); one binary; no new dependency or service.

## 0. Today, in short

- **Counting.** Each read of a splice adds to one edge-wide monthly meter and
  a since-start counter before the write (`internal/edge/relay/splice.go:46-71`,
  `:148-153`); a failed write gives the bytes back unless the meter's month
  changed since (`:155-167`). The meter's month changes only at a flush, so
  bytes belong to the month of the flush that saves them
  (`splice.go:197-232`). It is saved once a minute and at a clean stop
  (`relay.go:137`, `splice.go:176-193`, `relay.go:651`) into
  `egress(month, bytes)` (`internal/edge/store/egress.go:24-30`). Connector
  bytes count the same way on the pooled connection
  (`internal/edge/relay/http.go:528-557`). Nothing is kept per server,
  account or device; `docs/privacy.md:320` says "Bytes relayed per month, not
  per person".
- **Budget.** Off by default; once spent, every connection is paced together
  to 256 KiB/s (`relay.go:138-141`, `splice.go:94-107`, `:169-171`), and no
  connection is handed to a regional relay (`connect.go:281-283`).
- **Who a connection belongs to.** `relayConn` holds server id, account,
  device id, and `carrier` for one a regional relay carries
  (`connect.go:21-47`). Only `ssh` connections are ever carried
  (`connect.go:159`). A connector (`KindHTTP`) connection has no account or
  device and is pooled per server across requests (`http.go:510-524`). The
  server mints connector tokens; the edge forwards by token prefix and
  "mints and stores no token" (`docs/edge.md:753-756`). On the server a
  connector grant records the edge account (provider, subject) or the edge
  device that authorized it (`internal/store/identity.go:217-220`).
- **Metrics and readiness.** `/metrics` has no per-server or per-account
  series (`cmd/aether-edge/metrics.go:287-391`); regional relays appear as
  `aether_edge_regional_relay_up{relay}` (`:350-359`). `/readyz` checks the
  database, listener and draining (`metrics.go:101-156`); a relay's state
  never makes the edge unready (`:116-118`). The listener is loopback only
  and GET only (`metrics.go:43-67`, `cmd/aether-edge/options.go:498`).
- **Closing.** In-process paths close live connections: `RevokeDevice`
  (`relay.go:541-549`), `AccountDeleted` (`:552-567`), `Unenroll`
  (`:579-597`, which marks the registration, sends, cancels, then runs
  `CloseServer`). A carried connection is closed by `endCarried`
  (`connect.go:334-349`), which runs in `context.AfterFunc`
  (`connect.go:437`) and sends `close_conn` only while `r.servers` holds a
  registration for its server; it sends nothing when the server is away.
  After a server stays away `CarriedGrace` (30 s,
  `internal/edge/proto/limits.go:69`), `unregister` cancels its carried
  connections (`control.go:315-344`) and `endCarried` returns without telling
  anyone. The relay keeps copying: it checks a pass only at connect
  (`internal/edge/regional/regional.go:170-195`), and "only stopping the
  relay ends that connection" (`docs/edge.md:1569-1572`).
- **Blocks.** `servers block` adds `blocked_servers` and deletes the claim;
  `accounts block` adds `blocked_accounts` and deletes the account's
  sessions, devices and pending sign-ins, each in one transaction
  (`internal/edge/store/admin.go:26-43`, `:105-125`); a repeated block keeps
  the first `blocked_at` (`ON CONFLICT DO NOTHING`, `:32-33`, `:111-112`).
  The commands are a separate process writing `edge.db` beside the running
  edge (`cmd/aether-edge/admin.go:19-28`, `:121-158`); the edge is never told,
  so open connections stay until they end or the edge restarts
  (`docs/edge.md:613`, `:2328-2341`). `Admit` never reads `blocked_servers`:
  a client of a blocked server gets `unknown server` because the claim row is
  gone (`internal/edge/service/access.go:77-80`). `AdmitClaim` reads only
  `ServerOwned` (`access.go:121-136`). After `serveConnect`'s check,
  `attachDevice` re-checks access only for `ssh` (`connect.go:357-379`); a
  claim connection re-checks only its device token (`:361`), a connector
  dial nothing (`:203-204`). `admitLocked` admits any kind on a live claimed
  registration (`connect.go:394-424`).
- **What a relay holds per link today:** only which sides are present and
  whether they are paired (`regional.go:86-98`). It verifies a side's pass
  and keeps nothing of it (`regional.go:178-189`); a pass names only relay,
  connection id, side and its times (`internal/edge/proto/regionalpass.go:25-31`).
  No server id, account or device reaches the relay; the grant that carries
  them (`connect.go:298-309`) goes to the server in the open.
- **Carried connections do not survive an edge restart today.** A server
  keeps its relay links for `CarriedGrace` after its control connection ends,
  waiting for the edge's `Carried` list (`internal/edge/agent/relay.go:210-239`),
  and redials within half of it (`internal/edge/agent/agent.go:206-212`). The
  restarted edge holds nothing, so the `Carried` it sends at enrollment is
  empty (`control.go:262-275`) and the server closes every link it lacks
  (`agent/relay.go:183-206`). `docs/edge.md:2158-2159` says so: "Updating the
  edge and updating a relay each end the connections the relay carries".
- **Regional relays** pair sides by connection id and keep one byte total
  (`regional.go:77-98`, `:335-351`), report it unauthenticated in
  `GET /v1/relay` (`regional.go:161-168`, `internal/edge/proto/api.go:303-314`),
  and take nothing from the edge but passes. The edge probes each relay every
  `PingInterval` (20 s, `limits.go:54`; `regionals.go:62-75`), one probe per
  relay at a time (`regionals.go:80-125`, `wg.Wait`), and adds the total's
  increase to its meter only when the probe passes (`regionals.go:96-114`).
- **Updates.** Edge and relays share the updater's default timer, 04:00 UTC
  plus up to an hour (`docs/edge.md:2072`); 02:00 for relays is an optional
  drop-in the docs recommend (`:2158-2173`). `TestEdgeUpgrade` runs its relay
  only on this tree's `v99.0.1` (`docs/testing.md:1033-1036`, check 6).
- **Schema rule.** A migration keeps the previous floor only when an older
  binary stays correct without reading or maintaining what it adds; a new
  block or revocation raises it (`internal/edge/store/edgestore.go:136-146`).
  A database a newer binary migrated runs unmigrated when its floor allows
  (`edgestore.go:342-346`), and the updater's rollback keeps it then
  (`scripts/edge-update.sh:379-392`). Schema 3, floor 1, protocol 7 today
  (`packaging/edge/upgrade.json:2-6`; `internal/edge/proto/edgeproto.go:29`).
  `foreign_keys(1)` is on for every connection (`edgestore.go:100`).
- **Step 4 (not merged) takes edge protocol 8**, gives each regional relay up
  to two edge keys (`RegionalInfo.Fingerprints`, per-key `Check`), marks a
  relay that lists a retired key down so it "carries nothing for the edge",
  and adds the signature contexts `aether-edge-root-cert-v1\x00` and
  `aether-edge-root-intro-v1\x00` (step 4 v3, 2.4, 2.5, 2.8).

## 1. Counting

**Granularity:** UTC month x server x account. No device: no block acts on a
device (the person's own revoke does), and device labels are host names,
more personal data for no action. Claim bytes count at the claimed server
and the claiming account. Connector bytes count at their server, and at the
account the server names for the request (section 1.4).

### 1.1 Hot path, coupled to the meter (fixes S6.3)

`relayConn` gains `used int64`, guarded by `egressMeter.mu`, the lock every
read already takes (`splice.go:139-146`). `count(n)` becomes `count(c, n)`:
under that one lock it adds `n` to the meter, as today, and to `c.used`, and
returns the meter's flush generation (a counter the flush bumps under the
same lock). `giveBack(c, n, gen)` subtracts `n` from the meter and from
`c.used` only when no flush ran since the count (same generation); otherwise
it subtracts from neither.

- Neither can go negative: within one generation `c.used` already holds the
  `n` being given back, and the meter's `pending` holds every `c.used`.
- Changed meter behaviour: today a give-back after a flush still lowers the
  meter's `used` (`splice.go:162-167`); now it does not. The budget can
  over-count by at most one failed write (32 KiB, `copyBufferSize`) per
  connection whose write fails across a flush, and only on that
  connection's last write. Stated in `docs/edge.md` "Egress budget".
- Callers: `splice.go:61-63`, `http.go:545`, `:551-554`. Cost: one field
  add under a lock already held; 8 bytes a connection. PR 1 carries a
  benchmark of `pipe` before and after.

### 1.2 Aggregation, exactly once

Step 3's `removeConnLocked` (`perf/edge-conn-index` `connect.go:529`) also
appends the connection to a new `Relay.endedConns` (v1 called it `r.ended`,
which already names the month that ended, `relay.go:244-246`). Once a
minute, `flushEgress` takes `Relay.mu` and then `egressMeter.mu` (the count
path takes only the latter, and nothing takes them in the other order), and
in that one hold: reads the meter's `pending`, takes and zeroes `used` of
every live and ended connection, clears `endedConns`, takes the regional
buckets (section 4.5), bumps the generation, and sums per (server, account).
The hold iterates at most every live connection; at the 3,840 connections of
the growth model's expected case that is microseconds once a minute, and PR
1 measures it.

Because every byte enters the meter and exactly one `used` (or one regional
bucket) under the same lock, and the flush reads all of them under it:
**edge-relayed bytes in `server_bytes` equal the edge's part of the month's
egress, flush by flush.** A byte is taken by exactly one flush, so drop and
flush can race without loss or double count.

### 1.3 Stored (migration 4, floor 1, additive)

```sql
CREATE TABLE server_bytes (
	month     TEXT NOT NULL,     -- "2006-01" UTC, the flush's month, as egress
	server_id TEXT NOT NULL,
	bytes     INTEGER NOT NULL,  -- every byte of the server's connections, edge and regional
	regional  INTEGER NOT NULL,  -- of which a regional relay reported per connection
	PRIMARY KEY (month, server_id)
) WITHOUT ROWID;
CREATE TABLE account_bytes (
	month      TEXT NOT NULL,
	server_id  TEXT NOT NULL,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	bytes      INTEGER NOT NULL,
	regional   INTEGER NOT NULL,
	connector  INTEGER NOT NULL, -- of which MCP connector requests the server named this account on
	PRIMARY KEY (month, account_id, server_id)
) WITHOUT ROWID;
CREATE TABLE unattributed_bytes (
	month  TEXT NOT NULL,
	cause  TEXT NOT NULL,        -- section 1.5
	relay  TEXT NOT NULL,        -- regional relay origin
	bytes  INTEGER NOT NULL,
	PRIMARY KEY (month, cause, relay)
) WITHOUT ROWID;
```

The flush writes `egress` and these rows in **one** transaction
(`Store.AddUsage(month, total, rows)` replacing `AddEgress` at
`splice.go:209`). Account rows resolve `SELECT id FROM accounts WHERE
provider = ? AND subject = ?`; bytes of an account deleted meanwhile stay in
the server row. Server rows have no foreign key, so a removed or blocked
server's history stays for review. Account rows are a breakdown of server
rows, never added to them.

**Flush cost.** One write transaction a minute with one upsert per (server,
account) pair active that minute. During a reconnect storm (step 3's failure
mode) that is a longer write-lock hold. PR 1 times it with the storm harness
from `research/2026-12-03-edge-at-scale/measure/` on step 3's single writer.
If it hurts, the flush keeps the rows in memory and retries next minute
(nothing is lost; the meter already retries, `splice.go:205-214`). The
upsert count at thousands of active pairs on a 10 ms `fsync` disk is not
established until PR 1 measures it.

**Restart.** An unclean stop loses up to one minute of both meter and rows,
equally, as egress does today; a clean stop flushes both (`relay.go:651`).
Carried connections are owed nothing after a restart because the relay
closes them (section 4.3), not because servers cooperate.

### 1.4 Connector bytes per account (S4)

The edge cannot know a connector request's account: the server minted the
token. The server can: its grant records the authorizing edge account or
edge device (`internal/store/identity.go:217-220`).

- **Server, protocol 9** (the version after step 4's 8; re-check
  `edgeproto.Version` on `main` before merging): on each relayed MCP
  response whose request it authenticated with a connector grant tied to an
  edge account, the server sets the response header
  `Aether-Edge-Account: <provider>:<subject>`. The edge agent's `serveHTTP`
  (`internal/edge/agent/http.go:21-48`) sets it from a value the connector
  handler puts on the request context. A grant from a pairing code has no
  edge account and gets no header.
- **Edge.** The header never reaches the client: `responseFilter` forwards
  only `responseHeaders` (`http.go:32-35`, `:585-600`). Only the server writes
  responses on its http connection, so no client can forge it. `forwardOnce`
  learns the `httpConn` in `GotConn` (`http.go:319-324`); the PR gives the
  conn a per-request accumulator that `count(c, n)` also fills. At the
  request's end, the accumulator moves to the named account's `connector`
  bucket, or is dropped from the breakdown when no account was named (its
  bytes stay in the server row through `c.used`).
- Bytes of a request that spans a month boundary land in the month of its
  end, so one month's connector column can lead the server row by that
  request's bytes; it never changes `egress` or "not attributed".
- A server below protocol 9 names no account: its connector bytes are
  per server only, and `usage` says so for that server.

**Who speaks protocol 9.** The edge protocol version is one integer each
build announces (`edgeproto.Version`, `edgeproto.go:29`) and checks against
`MinVersion` 1 (`edgeproto.go:39-46`); `MinVersion` stays 1.

| Party | Must speak 9? | Why |
| --- | --- | --- |
| Server (`cloudfield-server`'s edge agent) | Yes, to send the header | It is the only party that knows a token's account |
| Edge | Yes, to read it | It records the server's version per registration (`reg.version`) and treats a missing header from a 9 server as "no account" (a pairing-code grant), from an older server as "not reported" |
| Client (`cloudfield`) | No | Clients never see the header and send no connector traffic through this path's change |
| Regional relay | No | Relays carry no connector traffic (only `ssh` is carried, `connect.go:159`) and have no edge protocol version; their command capability is `control` in `RegionalInfo` (4.1) |

**Riding on 8.** A version number promises that every build announcing it
does everything up to it. PR 5 can share 8 with step 4 only if no build is
published between step 4's protocol-8 PR and PR 5 (any published build,
including a nightly). If one is, an edge on 8 could meet a server on 8 that
never sends the header and wrongly read its silence as "no account"; then PR
5 takes 9. The PR re-checks `edgeproto.Version` on `main` and the release
tags just before merging and picks accordingly.

**An edge on 9 with a server on the current release (7, or 8).**

- Counted where: every connector byte still counts in the meter and in that
  server's `server_bytes` row through the http connection's `used`
  (1.1, 1.2); no `account_bytes.connector` is written for it.
- Shown how: `usage --by server` prints `CONNECTOR per server only
  (protocol 7)` for that server; `usage --by account` cannot show those
  bytes under any account and its header line says `connector bytes of
  servers below protocol 9 are counted per server only`.
- Blocked account's connector there: **not refused**. The edge cannot tell
  whose request it is, and no response names the account, so neither the
  header check nor the token map (3.3) ever fires. The account block's
  output lists that server under `not reached` with "block the server, or
  have its owner revoke the connector" (3.5), and `docs/edge.md` "Revoking
  access" says so. Its SSH, claim and sign-in are refused as for any server.
- A server can name the wrong account, as a relay can mis-report: it is the
  server's word (security check 6).

### 1.5 What can land in "not attributed" (S6)

Every byte the edge splices is attributed (1.2). The rest of egress comes
from regional relays (section 4.5), and each part of it lands in exactly one
of: a server's `regional` column, or an `unattributed_bytes` row with its
cause:

| Cause | When | Bound |
| --- | --- | --- |
| `unknown-conn` | The relay reports a link this edge process does not hold: links alive when the edge started, until the relay closes them (4.4) | Bytes such a link copies between the edge's first answer after start and the reconciling command, which the edge sends right after it: at most 2 x `probeTimeout` (5 s, `regionals.go:26`) of copying per link |
| `relay-forgot` | The relay dropped an ended link before the edge acknowledged it (section 4.2: after 10 minutes, or past its cap) | Only after the edge was unreachable for 10 minutes or the cap of 8,192 unacknowledged links was hit; the relay counts them in its total |
| `no-counts` | A relay on a release without per-connection counts (section 4.7) | Everything that relay copies until it updates |

`usage` prints, per month:

```
egress 812.4 GiB = attributed 790.1 GiB + not attributed 22.3 GiB
  not attributed: 21.9 GiB at https://<relay-a> (release v0.9.3 reports no per-connection bytes; update it)
                   0.3 GiB at https://<relay-b> (connections that outlived an edge restart, until closed)
                   0.1 GiB counted by an edge release without per-server counts (rollback)
```

The last line is `egress - attributed - sum(unattributed_bytes)`. With this
release running it does not grow, because each flush writes egress,
attributions and unattributed rows from one locked read; it grows only while
an older binary runs on the database after a rollback, which meters but does
not attribute. It is never negative: the older binary only adds to egress.
All three quantities are sums of non-negative increments, so no line can be
negative and no byte is in two.

### 1.6 Retention (S8)

Rows of `server_bytes`, `account_bytes` and `unattributed_bytes` whose
`month` is before the previous two UTC months are deleted **at the edge's
start and every 24 hours after**, by row date, not on an in-process month
change. `egress` stays indefinite as today. Account deletion removes the
account's rows through the foreign-key cascade, also when an older binary
deletes the account after a rollback, because the cascade is in the schema.
An older binary does not prune: `docs/privacy.md` says that after a rollback
the rows stay until the next upgrade's start prunes them.
`docs/privacy.md:320` changes to: bytes relayed per month per server and per
account, kept for the current and two previous UTC months.

**With and without origins recorded.** Counting does not depend on
`RecordOrigins` (`cmd/aether-edge/main.go:143`,
`internal/edge/service/access.go:198-205`): no row is keyed by relay origin
of a server and no statement is added to enrollment, so step 3's "no write
when unchanged" holds in both modes. PR 1's flush test runs with recording on
and off.

## 2. Export

**Command** (read-only, like `aether-edge retiring`, through a read-only
connection that never migrates, `internal/edge/store/origins.go:315-341`):

```sh
sudo -u aether-edge aether-edge usage [--month 2026-12] [--by account|server] [--top 20] [--json]
```

```
month 2026-12 (UTC), counted to 2026-12-03T14:05:00Z; up to one minute behind the running edge
egress 812.4 GiB = attributed 790.1 GiB + not attributed 22.3 GiB
  (the not-attributed lines of section 1.5)

ACCOUNT        LOGIN      STATE    BYTES      SHARE  VIA REGIONAL  CONNECTOR  SERVERS
github:<id>    <login>    active   402.0 GiB  49.5%  0 B           1.2 GiB    1
github:<id>    <login>    blocked  12.7 GiB   1.6%   0 B           0 B        3
```

`--by server` prints `SERVER ID  NAME  STATE  OWNER  OWNER LOGIN  BYTES  SHARE
VIA REGIONAL  ACCOUNTS  CONNECTOR`, where `CONNECTOR` is `per account` or
`per server only (protocol <n>)` for a server below 9. `--json` prints the
same fields. The share is of the month's egress. States come from
`accounts`, `servers` and the two block tables as `accounts list` and
`servers list` read them (`cmd/aether-edge/admin.go:194-266`).

**Metrics**, for alerting without ids: after each flush the running edge
reads the month's largest account and server totals and exports

```
aether_edge_usage_top_bytes{by="account"} <bytes>
aether_edge_usage_top_bytes{by="server"} <bytes>
aether_edge_usage_unattributed_bytes <bytes>
```

An alert on `aether_edge_usage_top_bytes / aether_edge_egress_month_bytes`
then says "run `aether-edge usage`". No series carries a server id, account
or login: `/metrics` is scraped into systems with their own retention and
answers any local process.

**Who sees what.** `usage` runs only as the owner of `edge.db`
(`cmd/aether-edge/data.go:383-390`, `cmd/aether-edge/owner_unix.go:18`), who can
already read logins and emails with `accounts list`. It prints GitHub user id
and login, never email; server id, name and owner login. A backup holds the
tables like everything else.

## 3. The block

**What.** The existing server and account blocks, unchanged in what they
store and delete (`store/admin.go:26-43`, `:105-125`). No device block and no
new "suspend" kind: either would be a block an older binary must honour,
which raises the compat floor and makes a rollback need a restore
(`edgestore.go:136-146`).

```sh
sudo -u aether-edge aether-edge servers block [--reason <text>] <server id>
sudo -u aether-edge aether-edge accounts block [--reason <text>] github:<user id>
```

`--reason` (PR 4) is at most 256 bytes without control characters. In the
documented Docker deployment the same commands run as
`docker exec <container> aether-edge ...` (`docs/edge.md:2304`).

### 3.1 How the running edge learns: key sets, not a time mark (S3)

Once a second the service reads, through the read pool, the full key sets of
`blocked_servers` (ids) and `blocked_accounts` (provider, subject); both are
small. It hands them to the relay through a new `ServerLink` method,
`SetBlocks(servers, accounts)` (`internal/edge/service/service.go:166-200`).
The relay keeps the current sets and acts on every key not in its previous
set. The first call after start acts on every key (an empty previous set),
so a block committed between start and the first poll is not missed.

- No clock is read: a host clock step cannot hide a block.
- A block written by an older CLI is applied too. (v1 said "`docker exec`
  with the previous image"; `docker exec` runs the running container's
  image. An older CLI is `docker run --rm` with the old image and the data
  volume, which `OpenCurrent` allows, `edgestore.go:71-90`.)
- Running the block again: with PR 4, every new `operator_log` row for a
  block is also passed to `SetBlocks` as a key to close again, so a repeat
  closes anything matching once more and is confirmed (3.5). Before PR 4 a
  repeat needs no action: the key is already in the set, and admission
  refuses the key (3.2), so nothing new can open.
- A poll error closes nothing, keeps the previous sets, and is logged.
- An unblock removes the key from the set. Nothing reopens.

No endpoint is added: the only authority to block stays write access to
`edge.db`.

### 3.2 Refuse first, then close (S2)

The relay's blocked sets are consulted, under `Relay.mu`, by:

- `admitLocked` (`connect.go:394`): a connection of any kind (`ssh`,
  `claim`, `http`) to a blocked server, and an `ssh` or `claim` connection of
  a blocked account, is refused with `RefusalServerBlocked` or
  `RefusalAccountBlocked` (`api.go:150-151`).
- The registration path in `control.go` that puts a new registration in
  `r.servers`: refused for a blocked id even when `ServerConnected` read the
  store before the block committed.
- `AdmitClaim` (`access.go:121-136`) reads `blocked_servers` and refuses with
  `RefusalServerBlocked`; `Admit` reads it on the not-found path, so a client
  of a blocked server gets `403 server is blocked by this edge's operator`
  instead of `404 unknown server`. (v1 wrote this as if `Admit` did it
  today; it does not.)

`SetBlocks` for a newly blocked server, in `Unenroll`'s order
(`relay.go:579-597`):

1. In one hold of `Relay.mu`: add the id to the set (from now on nothing of
   that server is admitted), and cancel every connection of the server
   (step 3's `byServer` index), spliced, claim, connector and carried, with
   `RefusalServerBlocked`.
2. Carried ones: each id goes into the relay close list (section 4.3), sent
   at once to its relay. Each cancel also runs `endCarried`, which sends the
   server `close_conn` for a cooperating server; the block waits for those
   sends with one deadline of `writeTimeout` (10 s, `relay.go:129`), so a
   server that stops reading its control socket delays nothing else and gains
   nothing: it can no longer open anything.
3. Cancel the registration with `RefusalServerBlocked`; run `CloseServer`
   once more as a sweep.

For a newly blocked account: in one hold of `Relay.mu`, add it to the set and
cancel every connection whose account matches (`sameAccount`,
`relay.go:569-571`), claim connections included, carried ones as above; one
scan of `r.conns`, as `AccountDeleted` does. Its connector: 3.3.

Races: a connection between `serveConnect`'s check and `register` is refused
by `admitLocked` once the key is in the set; one registered before is
cancelled by step 1. The v1 claim that "the second check before attach"
catches it holds for `ssh` only (`connect.go:361-372`); claim and connector
connections are now covered by the set check, not by that re-check.

### 3.3 An account block covers that account's MCP connector (S4)

With protocol-9 servers naming the account on each response (1.4), the edge
enforces the block itself:

- A response that names a blocked account is replaced, before any byte
  reaches the client, by `403 account is blocked by this edge's operator`
  (`refuseHTTP`, `http.go:471-506`). This covers `/mcp/token`, so a refresh
  fails too.
- Each open connector request whose response named an account is listed
  under that account; `SetBlocks` cancels a newly blocked account's open
  requests (a long streaming answer ends).
- The edge remembers, in memory, which account the server named for each
  bearer token: key SHA-256 of (server id, `Authorization` value), at most
  16,384 entries, each dropped 24 hours after last use. A request whose
  token maps to a blocked account is refused before it is forwarded.
- Residual, stated in `docs/edge.md` "Revoking access": after an edge start,
  or once a token's entry expired, the first request on that token reaches
  the server before the edge learns its account; its answer is refused.
  So a blocked person's connector can make one request per token per edge
  start, and never receives an answer.
- Servers below protocol 9 name no account: the block does not reach their
  connector. The block's output names them (3.5), from the servers the
  account is a member of or reached, the lists `DeleteAccount` already builds
  (`store/admin.go:194-206`, `store/deletions.go:69-72`), with: "block
  the server, or have its owner revoke the connector".

Why not deliver the block to servers, as deletions are delivered
(`relay/control.go:642`, `internal/sshd/edge.go:785-813`): telling every
server the edge's block list discloses whom the operator blocked to every
server owner, and the server's deletion handler removes the identity, which
a reversible block must not. The edge-side refusal discloses nothing.
Decision 6 offers delivery as a follow-up.

### 3.4 What the blocked party sees

Texts from `internal/edge/proto/api.go:136-151`:

- An open session through the edge: WebSocket close 1008 with reason
  `account is blocked by this edge's operator` or `server is blocked by this
  edge's operator` (`connect.go:240-249`). At a regional relay: close 1008
  with the same reason, sent by the relay (4.3). Whether `cloudfield` prints
  a reason that ends a session mid-way is not established; PR 3's end-to-end
  check asserts the printed line and fixes the client if it hides it.
- A blocked account's next connection: `401 device token revoked` (its
  devices are gone, `api.go:136`); its next sign-in: `account is blocked by
  this edge's operator` (`internal/edge/service/oauth.go:187-189`); its
  connector: 3.3.
- A client of a blocked server: `403 server is blocked by this edge's
  operator`.
- The blocked server: its control connection closes with that reason, and
  every redial is refused with it (`access.go:141-148`, `control.go:151-156`).

**Undo.** `servers unblock`, `accounts unblock` as today
(`cmd/aether-edge/admin.go:235-288`). Nothing reopens: the server's
administrator claims again (`docs/edge.md:2328`), the person signs in again.

### 3.5 Audit and confirmation (S7)

Migration 5, floor 1:

```sql
CREATE TABLE operator_log (
	id         INTEGER PRIMARY KEY,
	at         INTEGER NOT NULL,
	action     TEXT NOT NULL,   -- block-server, unblock-server, block-account, unblock-account
	target     TEXT NOT NULL,   -- server id, or provider:subject
	os_uid     INTEGER NOT NULL,-- the process's uid
	os_user    TEXT NOT NULL,   -- that uid's name from the user database, empty when none
	sudo_user  TEXT NOT NULL,   -- SUDO_USER as the environment gave it, empty when unset; unverified
	command    TEXT NOT NULL,   -- the process's arguments, at most 1 KiB
	reason     TEXT NOT NULL,
	applied_at INTEGER,         -- when the running edge closed the connections
	closed     INTEGER          -- how many it closed
);
```

The row records what the process can know and claims no more. In
`docker exec` the uid is 65532 and `SUDO_USER` is unset, so the row names no
person; any process running as the edge's user can set `SUDO_USER`. The
docs say: the row is the command's own account of itself, **not
tamper-evident** (anyone who can write `edge.db` can edit or delete it);
the identity record is the host's or Docker's own audit log. The running
edge also logs each applied block with its target, log id and count to its
own log (journald or the container log), which a writer of `edge.db`
cannot edit. A block an older CLI wrote has no row; `aether-edge audit`
lists such blocked keys as `blocked at <time> by a release without an audit
row`.

The CLI inserts the row in the block's own transaction. The edge sets
`applied_at` and `closed` after closing (one write a block). The CLI waits up
to 10 s and prints:

```
blocked account github:<id>
the running edge closed 3 connections (1 at https://<relay-host>) at 2026-12-03T14:05:02Z
not reached: 1 connection at https://<relay-old> (release v0.9.3 cannot close connections for the edge; it ends when its server closes it or the relay restarts)
not reached: the MCP connector at server <name> (<id>), protocol 7; block the server, or have its owner revoke the connector
```

or `the running edge did not confirm within 10s; it closes them when it next
reads the blocks, or at its next start` (an older edge never confirms), or,
when no process holds `edge.lock`: `no edge runs on <dir>; it applies the
block when it starts. A blocked party's connections at regional relays that
take the edge's commands are closed when the edge starts, with every link
those relays carry, or 2 minutes after the relay last heard from an edge`. v1's "nothing was open" is gone: relay links outlive the edge.
`aether-edge audit [--json]` lists the log.

### 3.6 What the security pass must check

1. No new authority: blocking still needs write access to `edge.db`; no
   endpoint takes a block; the metrics listener stays GET-only;
   `TestOperatorCommandsOnlyRemoveAndBlock` (`cmd/aether-edge/admin_test.go:149-170`)
   gains `usage` and `audit` and still nothing grants.
2. The watcher only closes and refuses. Unblock reopens nothing; a poll
   error closes nothing; a clock step changes nothing (no time is read).
3. Every connection kind of the party ends and none reopens during the
   block: spliced, claim, connector, carried, one between check and attach,
   one opened while the server stalls its control socket.
4. The relay command (4.2): its context is prefix-free against grants,
   passes, assertions, notices, enrollment and step 4's root contexts; scoped
   to one relay origin, at most `GrantTTL`; a replay only repeats closes; a
   reordered older command is refused by sequence; a closed id cannot be
   reattached with valid passes; an unsigned caller learns no id or count.
5. Personal data: account rows cascade on deletion under the old binary
   too; prune at start and daily; no id in metrics; `usage` shows no email;
   the token-to-account map stays in memory and holds hashes only.
6. A relay host's per-connection counts and a server's connector account are
   their word, like a relay's total today (`docs/edge.md:1554-1556`): either
   can attribute bytes to the wrong account. The `regional` and `connector`
   columns show how much rests on that word. A server naming a blocked
   account on others' requests only breaks its own connector.

## 4. Regional relays

**What a relay can do itself:** count bytes per link, end a link, refuse an
id it ended, and close links the edge no longer holds. **What must come from
the edge:** which server and account a connection id is, every block
decision, attribution. The relay keeps holding no account, device or token.

### 4.1 Discovery

`RegionalInfo` (`api.go:307-314`) gains `control: 1` and `instance` (random
per relay start). The edge decodes without refusing unknown fields
(`regionals.go:151-152`), so a current edge ignores them; a new edge reads 0
from a current relay. Step 4 adds `Fingerprints` to the same struct; both
are additive.

### 4.2 The command

`POST /v1/relay/control`, body a `RegionalCommand` signed in the envelope
passes use (`internal/edge/proto/regionalpass.go:59-66`) under the context
`aether-edge-regional-command-v1\x00`:

```
{relay, edge_instance, seq, issued_at, expires_at,
 close: [{conn_id, reason}], held: [conn_id], ack: <seq>}
```

- `relay`: the relay's origin; `edge_instance`: random per edge process
  start; `seq`: per instance, increasing; lifetime at most `GrantTTL` (60 s,
  `internal/edge/proto/grant.go:31`), checked against the relay's clock with
  `ClockSkew` (30 s, `grant.go:32`) as passes are.
- Keys: the relay verifies a command under any key it verifies passes
  under (one today; step 4's two during an overlap). The edge signs each
  relay's command with the newest key that relay lists in `RegionalInfo`
  (`Fingerprint`, or step 4's `Fingerprints`). This works in every step 4
  phase: `key install-cert` requires every relay to list the new key, and
  `retire` requires none to list the old one.
- Accepted: a valid command for this relay whose `edge_instance` differs
  from the last one, or whose `seq` is above the last one's. Older or equal
  `seq` from the same instance is refused (reordered or replayed).
- Bodies at most 2 MiB each way, read through `http.MaxBytesReader`; the
  signature is checked before anything else, and an unsigned or invalid
  caller gets `403 command refused` and no id or count.
- Answer: `{instance, edge_instance, seq, total, conns: [{conn_id, bytes,
  ended}]}`, echoing the command's `edge_instance` and `seq` (the edge
  refuses an answer that does not): each live link's bytes since it
  started, and each ended link not yet acknowledged. `ack` in a command
  drops ended links reported in the
  answer to that `seq` or earlier. Ended links are kept at most 10
  minutes and at most 8,192; past either, the relay drops them and adds
  their bytes to a `forgotten` part of `total`.
- `total` is derived, not separately counted: `forgotten` plus the bytes
  of every link still listed, read in the same hold of the relay's lock.
  Each copy adds to its link's counter (`byteCounter`, `regional.go:341-351`,
  gains a per-link counter); a link that the relay drops after an
  acknowledgement moves its bytes into an `acknowledged` part that the
  next answer's `total` keeps. So `total` equals the sum of what the
  answer lists plus what was reported before, exactly, and
  `GET /v1/relay`'s `relayed_bytes` is the same derivation.

### 4.3 Closing and reconciliation (S1)

On a command the relay:

1. Closes each link in `close` with 1008 and the reason, both sides, and
   refuses that id for `GrantTTL + ClockSkew` (90 s), so passes a client and
   server kept cannot rebuild it (today they can,
   `docs/edge.md:1569-1572`).
2. On a **new `edge_instance`**: resets its command count for the new
   instance to 0 and records `k0 = 0` for every link it holds, so the
   instance's second command reconciles them (step 3, 4.4).
3. **Reconciles**: each link records the count of commands the
   relay had applied from this instance when the link was taken (`k0`).
   The command that brings the count to `k0 + 2` or more closes the link
   when `held` does not list it. Why two: commands to one relay are
   sequential (the probe of a relay waits for the previous one,
   `regionals.go:80-125`), so command `k0 + 2` was built after the answer to
   `k0 + 1`, which came after the link was taken, which came after the edge
   put the connection in `r.conns` and signed its passes
   (`connect.go:277-318`). A link the edge still holds is listed. No clock is
   compared. After a restart, links that predate the new instance have
   `k0 = 0`, so the instance's second command, which the edge sends right
   after the first answer (4.4), closes every one it does not list: all of
   them, since a restarted edge holds none.

On the edge, **every edge-side end of a carried connection, whatever the
cause** (block, revoke, deletion, unenroll, `CarriedGrace`, server reports
it closed, a refused open), puts its id in the next command's `close` list:
`endCarried` (`connect.go:334-349`) queues it before its early returns,
including the `reg == nil` return that scenario A of S1 takes. A block also
sends a command at once instead of waiting for the probe. `held` lists the
relay's carried connections in `r.conns` at the time the command is built.
The command goes at the first probe after start and every probe after.

**A relay that has not heard from the edge.** Since its start, a relay that
has received no valid command behaves exactly as today: passes alone admit
sides, nothing is closed. That is what keeps a new relay correct beside a
current edge, which never sends commands. Once it has applied a command it
is under control. If it then hears no valid command for 2 minutes (six
probes), it closes every link with `the edge stopped confirming this
connection` and returns to the no-command state. It does not refuse new
sides: after a rollback to an older edge, which sends no commands, the relay
keeps carrying that edge's hand-offs as today; a new edge does not hand off
while its commands fail (4.6), so nothing new reaches a relay that cannot
hear it.

### 4.4 After an edge restart

The restarted edge holds no carried connection, so its `held` lists none.
The relay applies the new instance's first command (step 2 of 4.3), and the
edge sends the second right after that answer; it closes every link the
relay held, with `the edge no longer holds this connection`. Until then the
relay keeps copying, at most two command round trips (2 x `probeTimeout`,
10 s) after the edge's first probe, or 2 minutes after its last valid
command if the edge does not come back (the silence rule). This is today's
outcome, since honest servers already close these links when the restarted
edge's `Carried` is empty (section 0; `docs/edge.md:2158-2159`); what is new
is that the relay closes them too, so a server that ignores `Carried` keeps
nothing. Keeping honest connections through a restart is a separate
proposal, not part of step 5 (section 12).

### 4.5 Edge side: attribution

At each probe, to each relay that answered `control >= 1`, the edge sends the
command. For the answer (a relay `instance` change is treated as today's
"relay started again", `regionals.go:107-109`):

- The meter takes `total`'s increase, under `egressMeter.mu`, together with
  the per-link split below, in one hold, so the flush (1.2) sees both or
  neither. While control works, the GET probe's total is no longer metered
  for that relay, so nothing counts twice.
- Per link, the increase since the last answer this edge processed from
  that relay instance (first sight: from 0, except in the edge's first
  answer from a relay after start, where it is a baseline, mirroring today's
  rule that the first total belongs to the previous run,
  `regionals.go:102-104`):
  - a connection the edge holds or still remembers: its server and account
    `regional` buckets;
  - any other id: `unknown-conn` for that relay;
  - the increase of `forgotten`: `relay-forgot`.
- The edge remembers (server, account) of each carried connection it handed
  to the relay from `register` until it processed an answer listing that id
  as `ended`, or until two commands after the connection ended at the edge
  that did not list it (it never reached the relay). Removing it from
  `r.conns` no longer loses its last bytes (S6.1). The next command carries
  `ack` for the answer just processed; an answer the edge did not process (a
  timeout) is not acknowledged, so the relay reports those ended links again
  (S6.2).

Bound on what a relay report can occupy: the edge hands at most 8,192
carried connections to one relay at a time (`MaxCarriedPerRegional`, a new
limit checked in `register` beside the throttle check, `connect.go:281`); at
about 75 bytes per answer entry and 35 per `held` entry, live plus
unacknowledged ended links fit the 2 MiB bodies. A relay connection count at
scale is not modelled; the limit, not the model, bounds it.

`relays list` gains a `CONTROL` column; `/readyz` relay entries gain
`control` and its reason; `aether_edge_regional_relay_controlled{relay}` is
1 when the latest command succeeded.

### 4.6 When the edge hands off to a relay

A relay is **up** when the GET probe passes, as today, and is metered by
its total whenever it is up. It **carries for the edge** when up and either:

- it answered `control >= 1`, the latest command succeeded, and the
  relay `instance` matches the one that command answered; or
- it answered `control` 0 (an older relay; 4.7).

A relay that answers `control >= 1` but whose command fails (signature
refused, clock, timeout) is up but carries nothing new, with the reason in
`relays list`, until a command succeeds. A relay step 4 marks as listing a
retired key carries nothing, as step 4 says, but still gets commands, so its
remaining links are reconciled and closed.

### 4.7 An older relay beside a new edge (S5)

The lead ruled: keep handing off. Kept, because refusing would move all of
that relay's traffic onto the edge's host and take regional routing away
from its servers for as long as the relay stays old, which S5 shows can be a
day or indefinitely (a relay held at exit 3, rolled back, or updated by
hand). It is not less safe than today: an older relay is exactly today's
relay, beside which no block closes a carried connection and nothing is
counted per connection; this design does not make that worse, and makes it
visible.

What is not counted or closable there until it updates, and where the
operator sees it:

| Not done at an older relay | Where it shows |
| --- | --- |
| Per-connection bytes: the relay's whole increase goes to `no-counts` | `usage` "not attributed" line naming the relay and its release; `relays list` `CONTROL` column `no: release <v> takes no commands; update it` |
| Closing a carried connection the server keeps open, on a block or any edge-side end | The block's output (`not reached: N connections at <relay>`); `relays list`; `/readyz` relay entry; `aether_edge_regional_relay_controlled{relay} 0`; a warning logged once per change |
| Reconciling links that outlive the edge (S1) | Same; `docs/edge.md:1569-1572` keeps its "only stopping the relay ends that connection" for an older relay |

The relay is still probed and metered by its total (S5's "down stops
metering" does not apply: up and carrying are separate, 4.6). An operator
who wants no gap removes the relay from `--regional-relays` and restarts
the edge until it updates (`docs/edge.md:1560-1561`). `docs/edge.md`
"Updating a regional relay" drops any claim that the gap is short and says:
update relays before the edge; with the default timer they run in random
order.

### 4.8 A new relay beside a current edge

The current edge probes `GET /v1/relay` and never calls the command
endpoint; the relay never leaves the no-command state and works as today.

### 4.9 What stays as today

Budget pacing does not reach connections already at a relay; bytes a relay
copies between the edge's last answer before a stop and its first after a
start are lost to both meter and counts, as the meter loses them today
(`regionals.go:102-104`).

## 5. Upgrade and rollback

- Migrations 4 and 5 are additive with floor 1. A current-release binary
  runs on the migrated database unmigrated (`edgestore.go:342-346`); the
  updater's rollback keeps the database (`scripts/edge-update.sh:379-392`).
  `packaging/edge/upgrade.json` moves to `store_schema` 5, floor 1, and with
  PR 5 to protocol 9.
- After a rollback: the older binary meters but does not attribute (the
  `usage` rollback line grows); blocks close nothing live (today's
  behaviour); relays that were under control close their links 2 minutes
  after the last command and then carry the older edge's hand-offs as
  today; `DeleteAccount` still removes the account's byte rows through the
  cascade; no prune runs until the next upgrade's start. Upgrading again
  resumes; nothing to repair.
- Servers below protocol 9 are unaffected; their connector bytes stay per
  server. Clients are unaffected.
- Qualification (`docs/testing.md:1013-1062`, `TestEdgeUpgrade`), extended:
  - after the update, a connection of the test account is open, `usage`
    lists the account, `accounts block` closes it within the confirmation
    wait; after `--rollback` the old edge starts on schema 5 with the
    "running on it unmigrated" line and serves the starting release's
    server (PR 4);
  - **an older relay beside the new edge** (PR 8): a relay on the starting
    release beside the updated edge. Asserted: `relays list` shows it up
    with `CONTROL no` and the reason; connections are still handed to it;
    its total is metered and appears in `usage` as `no-counts`; after the
    relay updates to `v99.0.1`, `CONTROL yes`, and a block closes a carried
    connection there;
  - the existing relay-at-`v99.0.1` path (PR 8): after an edge update, the
    relay closes the previous edge process's links at the new instance's
    second command.
- Migration and protocol numbers race with step 3, step 4 and any other edge
  change: re-check `migrations` in `internal/edge/store/edgestore.go` and
  `edgeproto.Version` against `main` right before each merge.

## 6. Pull requests

Eight, each under about 400 lines. Step 3 touches `internal/edge/store` and
`internal/edge/relay/{control,connect}.go`; step 4 touches protocol 8 and
`internal/edge/regional` pass verification.

| # | Title and goal sentence | Files | Tests | Parallel with |
| --- | --- | --- | --- | --- |
| 1 | `feat(edge): count relayed bytes per server and account` - the edge stores each month's relayed bytes per server and per account, equal to its egress. | `internal/edge/relay/{splice,connect,http,relay}.go`, `internal/edge/store/{edgestore,usage}.go`, `packaging/edge/upgrade.json`, `docs/privacy.md`, `docs/edge.md` (Egress budget). About 350 | per flush, edge part of egress equals the sum of server rows, under `-race`, with drop, flush and give-back interleaved; give-back across a flush leaves both untouched and nothing negative; month change; prune at start and after 24 h by row date; cascade with the old schema's `DeleteAccount`; recording on and off; `pipe` benchmark; flush timed in the storm harness | After step 3's connection index (uses `removeConnLocked`); rebase on step 3's store writer. Parallel with step 4 |
| 2 | `feat(edge): add aether-edge usage to show who relays the most bytes` - the operator sees the month's top accounts and servers and the not-attributed split, and can alert on the largest share. | `cmd/aether-edge/{usage,main,metrics}.go`, `internal/edge/store/usage.go`, `cmd/aether-edge/admin_test.go`, `docs/edge.md` (Operator commands, Monitoring). About 300 | output and `--json` on a fixture database incl. rollback line and per-relay causes; read-only open beside a running edge; metrics carry no id | After 1. Parallel with everything else |
| 3 | `feat(edge): end a blocked server's or account's open connections without a restart` - a block refuses the party at once and closes what is open within about a second. | `internal/edge/service/{block,access,service}.go`, `internal/edge/store/admin.go` (key sets read), `internal/edge/relay/{relay,connect,control}.go`, `cmd/aether-edge/admin.go`, `docs/edge.md` (Revoking access, Operator commands). About 380, no migration | spliced, claim, connector and carried closed with the right reason; claim attempt during a server block refused; server that stops reading its control socket gains no connection; token-check race; block by an older CLI applied; block committed before the first poll applied; end-to-end: an open `cloudfield` session ends and prints the reason | After step 3's index (same files). Parallel with 1, 2, step 4 |
| 4 | `feat(edge): record who ran each block and confirm what the edge closed` - each block has an audit row of what the command knew, and the command says what the edge closed and did not reach. | `internal/edge/store/{edgestore,admin,operator}.go`, `internal/edge/service/block.go`, `cmd/aether-edge/{admin,audit}.go`, `packaging/edge/upgrade.json`, `docs/edge.md`, `docs/privacy.md`, `internal/edge/edgetest` upgrade check. About 350 | row in the block's transaction with uid, user, `SUDO_USER`, args; repeated block closes again and confirms; confirmation, timeout and no-edge outputs; journald line; older-CLI block listed without row; qualification: block after update, rollback unmigrated | After 3, and after 1 for the migration number |
| 5 | `feat(edgeagent): name the edge account on each relayed connector response` - a server tells its edge whose connector grant each MCP request used. | `internal/edge/proto/{edgeproto,api}.go` (protocol 9, header name), `internal/edge/agent/http.go`, the connector handler in `internal/connector/`, `packaging/edge/upgrade.json`, `docs/connectors.md`, `docs/edge.md` (MCP connectors, version table). About 200 | header set for an account grant and a device grant, absent for a pairing-code grant and an unauthenticated request; absent below protocol 9 | After step 4's protocol-8 PR. Shares 8 only if no build is published between the two; otherwise 9 (1.4). Parallel with 1 to 4 |
| 6 | `feat(edge): count connector bytes per account and refuse a blocked account's connector` - connector bytes reach the account that made them, and an account block stops its connector. | `internal/edge/relay/{http,relay}.go`, `internal/edge/service/block.go`, `docs/edge.md` (Revoking access), `docs/privacy.md`. About 300 | bytes land in `connector`; header never forwarded; response naming a blocked account replaced by 403 before any byte; open streaming request cancelled on block; mapped token refused before forwarding; map bound and expiry; server below 9 listed as not reached | After 1, 3, 5 |
| 7 | `feat(regional): count bytes per connection and take the edge's signed commands` - a relay counts each link, closes links on the edge's word, and closes links the edge no longer holds. | `internal/edge/proto/{regionalcommand,api}.go`, `internal/edge/regional/{regional,control}.go`, `docs/edge.md` (Regional relays). About 400 | context prefix-free incl. step 4's; scope, expiry, size; older `seq` refused; close with reason; closed id refused 90 s with valid passes; links held when a new instance's first command arrives are closed at its second unless listed; link unlisted at `k0+2` closed, at `k0+1` kept; answer echoes `edge_instance` and `seq`; silence 2 min closes all and returns to pass-only; ended kept until `ack`, 10 min, 8,192 cap into `forgotten`; `total` equals listed plus reported; unsigned caller learns nothing; current edge unaffected | After step 4's regional two-key PR (verifies under its key set), or parallel and rebased on it. Parallel with 1 to 6 |
| 8 | `feat(edge): count and close connections at regional relays` - bytes at relays reach the same counts, every edge-side end and every block closes the link there, and an older relay is shown as such. | `internal/edge/relay/{regionals,connect,relay}.go`, `cmd/aether-edge/{metrics,usage}.go`, `docs/edge.md`, `docs/testing.md` (Edge upgrade qualification), `internal/edge/edgetest` relay checks. About 400 | attribution into `regional`; `unknown-conn`, `relay-forgot`, `no-counts` land once; egress unchanged by control; answer timeout re-reported, not lost; block closes a carried link whose server ignores `close_conn`; server away past `CarriedGrace` leaves no link; hand-off gated on a successful command; older relay keeps hand-offs and shows why; qualification: older relay beside new edge | After 1, 3, 7 |
v1 had six pull requests; S4 adds 5 and 6 (a server change and its edge
use). 1, 3, 5 and 7 can be built at once; 2 and 4 follow 1 and 3; 6 and 8
come last. None depends on section 12's proposal.

## 7. Wrong code claims in v1, corrected

| v1 said | Correct, against `origin/main` |
| --- | --- |
| "Connections the edge carried end at a restart, so nothing in memory is owed" (1) and "an edge restart ends carried connections" (4) | Only for a server that honours `carried`; the relay checks passes only at connect (`regional.go:170-195`; `docs/edge.md:1569-1572`). Honest servers do close them today, because the restarted edge's `Carried` is empty (`control.go:262-275`, `agent/relay.go:183-206`). This design keeps that outcome and makes the relay close them too, so it no longer depends on the server (4.3, 4.4) |
| "The documented timers update relays at 02:00 UTC, before the edge at 04:00" | Both default to 04:00 UTC plus up to an hour (`docs/edge.md:2072`); 02:00 is an optional drop-in (`:2158-2173`). Not relied on (4.7) |
| `r.ended` as a list of connections | `Relay.ended` is the month that ended (`relay.go:244-246`); the list is `endedConns` (1.2) |
| "a block written by an older CLI (`docker exec` with the previous image)" | `docker exec` runs the running container's image; an older CLI is `docker run --rm` with the old image (3.1) |
| A connection between token check and registration "is caught by the second check before attach (`connect.go:351-379`)" | True for `ssh` only; a claim connection re-checks its device token only (`:361`), a connector dial nothing (`:203-204`). Covered now by the blocked sets in `admitLocked` (3.2) |
| BlockServer "sends the server `close_conn` while its control connection is still up ... then ends the control connection" | `endCarried` runs in `context.AfterFunc` (`connect.go:437`); a send after the registration ends fails at once on `reg.ctx` (`control.go:80-83`). The block now waits for those sends with one deadline before cancelling, and does not rely on them (3.2) |
| "Unattributed bytes" lists relay totals and ids lost at a restart | Also `CarriedGrace` drops, the ended-list clearing, and connectors without an account. Replaced by 1.5's causes with bounds |
| "`Admit` reads `blocked_servers` only on the not-found path (`access.go:77-80`)" | Proposed, not today: `Admit` never reads it. PR 3 adds it |
| "The flush writes `egress` and these rows in one transaction, so a month's server totals never exceed its egress" | A relay's per-link counts and its total were separate claims and could disagree, and give-backs could go negative. Now `total` is derived from the links (4.2), give-backs are coupled to the meter (1.1), and edge part equals egress per flush (1.2) |
| `relay.go:539-548`, `:550-565`, `:576-597` for revoke, deletion, unenroll | `RevokeDevice` `:541-549`, `AccountDeleted` `:552-567`, `Unenroll` `:579-597` |
| `AdmitClaim` "`access.go:127-133`" (attack) | The function is `access.go:121-136`; `ServerOwned` at `:127-133` |

## 8. Not established

- Whether `cloudfield` prints a close reason that ends a session mid-way (PR
  3 checks it).
- The flush transaction's write-lock time at thousands of active pairs on a
  10 ms `fsync` disk during a reconnect storm (PR 1 measures it).
- How many links one relay carries at scale; `MaxCarriedPerRegional` bounds
  the report, not a model.
- What `cloudfield-server edge status` shows for a server refused as blocked.
- Where in `internal/connector/` the grant's account is resolved per request;
  PR 5 finds it (the store links grants to an account or device,
  `internal/store/identity.go:217-220`).

## 9. Finding, fix, pull request

| Finding | Fix | Pull request |
| --- | --- | --- |
| S1 forgotten carried links stay up | Every edge-side end queues a relay close; each command carries `held`, and the relay closes links unlisted two commands after it took them; after a restart the relay closes every link at the new instance's second command, as servers already do; 2 minutes of silence closes all and returns to pass-only; CLI drops "nothing was open" (4.3, 4.4, 3.5) | 7, 8 (CLI text: 4) |
| S2 blocked server opens connections during its block | Blocked sets refuse every kind in `admitLocked` and at registration before anything closes; `AdmitClaim` reads `blocked_servers`; close, then one bounded wait for `close_conn`, then cancel and sweep (3.2) | 3 |
| S3 time watermark misses blocks after a clock step | Compare full key sets each second; first poll acts on all; repeat block re-closes by its `operator_log` row (3.1) | 3 (repeat: 4) |
| S4 account block misses the MCP connector, connector bytes per server only | Protocol-9 servers name the account per response; edge counts per account, refuses responses and mapped tokens of blocked accounts, cancels open requests; older servers named as not reached (1.4, 3.3) | 5, 6 |
| S5 older relay: gap, metering, untested | Keep hand-offs; up and carrying separate, metering kept; what is not counted or closable shown in `relays list`, `/readyz`, metric, block output, `usage`; no "short gap" claim; upgrade test with an older relay beside the new edge (4.6, 4.7, 5) | 8 |
| S6 carried bytes lost, double counted or negative | Give-backs coupled to the meter's flush generation; ended carried connections remembered until the relay's `ended` report; relay keeps ended links until `ack`; `total` derived from links; three explicit causes with bounds shown in `usage` (1.1, 1.5, 4.2, 4.5) | 1, 7, 8 (display: 2) |
| S7 audit overstates who blocked | Row holds uid, user name, `SUDO_USER` marked unverified, args, reason; docs say not tamper-evident and point to host or Docker audit; edge logs each applied block outside `edge.db`; older-CLI blocks listed without row (3.5) | 4 |
| S8 retention misses restarts and rollbacks | Prune by row date at start and every 24 h; privacy doc states the rollback gap (1.6) | 1 |
| Wrong code claims 1 to 9 | Section 7 | Design text |

No finding is rebutted.

## 10. Decisions for the owner

1. **Retention of per-account byte counts (personal data).** Current and two
   previous UTC months, pruned by row date at start and daily; kept until the
   next upgrade after a rollback. Pick: three months; enough to review an
   abuse case against a monthly bill, bounded personal data.
2. **Granularity.** Server and account per UTC month, no device. Pick: yes;
   no action works on a device, and device labels are more personal data.
3. **Servers telling the edge whose connector made each request**
   (protocol 9). New personal data flowing from servers to the edge: which
   account used a connector, held in memory as a token-hash map and stored
   only as monthly bytes. Pick: yes; without it an account block cannot
   reach the connector and connector bytes stay per server.
4. **Whether to take up section 12** (keeping relayed connections through
   an edge restart), a new capability outside step 5. Pick: decide after
   step 5 ships, with section 12's measurement of how long the updater
   keeps the edge away; step 5 does not depend on it.
5. **Operator log retention.** It holds OS user names and free-text reasons
   that may name people. Pick: kept as long as `edge.db`, like the blocks it
   explains; small, and needed to review a block later.
6. **Delivering account blocks to servers** so even the first connector
   request after an edge start is refused. Pick: not in step 5; it would
   tell every server owner whom the operator blocked. Open a follow-up issue
   to decide.
7. **Clients of a blocked server see `server is blocked by this edge's
   operator`**, not `unknown server`. Pick: yes; show the real error.
8. **Export surface.** `aether-edge usage` with ids and logins; metrics only
   id-free top totals. Pick: as stated.

Not in step 5 (follow-up issue, lead's call): `accounts delete` and
`servers remove` closing live connections with the same watcher; v1 decision
9.

## 11. Changes after v2

From two lead rulings, revised in place:

1. **Edge restart.** v2 closed every relay link at a new edge instance's
   first command. Checked against `origin/main`: a relay holds no server,
   account or device per link (`regional.go:86-98`, `:178-189`;
   `regionalpass.go:25-31`), and honest carried connections already end at
   an edge restart, because the restarted edge's `Carried` is empty
   (`control.go:262-275`, `agent/relay.go:183-206`). Per the lead's second
   ruling, step 5 keeps that outcome: the new instance's first command
   resets the relay's count, and the second, sent right after, closes every
   link the edge does not list, which after a restart is all of them, now
   also on the relay side (4.3, 4.4). Re-adoption is moved to section 12,
   not approved. Changed in PRs 1 to 8: 4.2 (no `pass` in answers, 2 MiB
   bodies), 4.3 step 2, 4.4, 1.5's `unknown-conn` bound, the no-edge line in
   3.5, PR 7's tests, the qualification in 5, the S1 row in 9, and decision
   4. Attribution is 4.5; hand-off, older relay, newer relay, "stays as
   today" are 4.6 to 4.9.
2. **Protocol number.** 1.4 now states who speaks 9 (server and edge; not
   clients or relays), when PR 5 may share 8, and what an edge on 9 does
   with an older server: connector bytes in the server row only, shown as
   per server in `usage`, and a blocked account's connector there is not
   refused, only listed as not reached.

## 12. Proposal outside step 5: keep relayed connections through an edge restart

**Not approved. Not part of step 5.** Pull requests 1 to 8 do not depend on
it. Recorded here so the work is not lost; the owner decides whether to take
it up (decision 4).

Today a relay-carried connection ends at every edge restart (section 0;
`docs/edge.md:2158-2159`), and step 5 keeps that. This proposal would let a
restarted edge keep the honest ones. It builds on step 5's command (4.2,
4.3) and changes two things in it:

- On a new `edge_instance`'s first command the relay still closes nothing,
  and its answer also carries, per link, the server side's pass it kept
  (`conns: [{conn_id, bytes, ended, pass}]`). Only that answer carries
  passes; it may be up to 8 MiB (8,192 links of about 1 KiB; a pass is at
  most `MaxGrantSize`, 8 KiB, `grant.go:36`, in practice far less).
- The edge sends the instance's second command only after adoption ends,
  listing the adopted links in `held`; the relay closes the rest (4.3 step
  3, unchanged).


Goal: a restarted edge keeps the honest connections relays carry, and still
refuses those it would not admit now.

**What the relay reports, and why it cannot be forged.** The relay holds no
facts about a link (section 0), so the edge gives it some it cannot read or
change:

- The server side's `RegionalPass` gains `facts`: server id, account
  (provider, subject), device id and kind, sealed with AES-GCM (Go standard
  library) under a key derived by HKDF (`crypto/hkdf`, standard library) from
  the edge's signing key seed with the label
  `aether-edge-relay-facts-v1`. No new key file, no new dependency; a backup
  with the key restores it. The pass signature covers the sealed field.
- The relay keeps each link's verified server-side pass string and returns
  it in the adoption answer (above). The relay host learns nothing it does not
  learn today: the facts are sealed, so `docs/edge.md:1557-1558` ("cannot
  ... learn an account, a device or a token") stays true.
- An older relay ignores the field: `openPayload` decodes with
  `json.Unmarshal` (`grant.go:139`), which skips unknown fields, and
  `RegionalPass.validate` does not reject it (`regionalpass.go:41-55`). The proposal's
  pull request tests that.
- Forged report: a relay cannot make a pass or a facts blob; the edge
  verifies its own signature and opens the seal. Replayed report: the
  answer comes over TLS from the relay's origin to a command signed for
  this edge instance and `seq`, and must echo both; a third party cannot
  replay it without breaking TLS. A relay replaying a pass it once saw, for
  a link that already ended, makes the edge adopt a phantom; the server's
  answer to `Carried` reports any listed id it does not hold as closed
  (`agent/relay.go:192-203`), which ends it (`errConnClosed`), and a server
  that never enrolls drops it after `CarriedGrace` (below). Its cost is a
  limit slot for at most that long: the relay host's power to hold a slot is
  already conceded (`docs/edge.md:1550-1555`).

**What the restarted edge does, in order.**

1. At start, before any enrollment writes a `Carried`, it sends each relay
   that answered `control >= 1` its first command (no `held`, no closes) and
   waits for the answers, at most `probeTimeout` (5 s). Enrollment waits on
   that round before the hold that installs a registration and reads
   carried connections (`control.go:225-243`), inside `handshakeTimeout`
   (10 s, `relay.go:128`).
2. For each reported link it verifies, and adopts only if every check passes:
   - the pass verifies under a key the edge holds (one today, step 4's two
     during an overlap), names this relay origin and the reported
     connection id, side `server`, and was issued no later than now plus
     `ClockSkew`; expiry is not checked, since a link outlives its pass;
   - the facts open and the kind is `ssh`;
   - the connection id is not already held (a second report of it, from any
     relay, is closed);
   - the server is not blocked (`blocked_servers`), is claimed, and `Admit`
     admits the account to it now (`access.go:77-97`), so a removal, a
     changed directory or a member leaving refuses it;
   - the account exists and is not blocked; the device row exists for that
     account (revoking a device deletes its row,
     `internal/edge/store/devices.go:291-292`; blocking or deleting the
     account deletes its devices);
   - adding it keeps the server under `MaxSSHConnsPerServer` and the device
     under `MaxConnsPerDevice`, counted as `admitLocked` counts
     (`connect.go:408-421`); over a limit, links are adopted oldest pass
     first and the rest refused.
3. Adopted links enter `r.conns` and step 3's indexes as carried
   connections, with their `endCarried` hook; their (server, account)
   attribution starts from the adoption answer's bytes, which are a
   baseline, as today's first total is (`regionals.go:102-104`). A server
   with adopted links and no registration gets the `CarriedGrace` timer
   `unregister` uses (`control.go:329-344`), so links of a server that does
   not come back are dropped and closed at the relay.
4. Then it sends each relay the instance's second command, listing every
   adopted link in `held`; the relay closes the rest (4.3 step 3).
5. Enrollments proceed; each server's `Carried` lists its adopted links, so
   the server keeps them and closes any the edge refused
   (`agent/relay.go:183-206`).

**A link whose facts the edge cannot verify** (a pass issued by a release
before this one, so no facts; a signature under a key the edge no longer
holds, as after step 4's `key retire`; a seal that does not open; facts that
fail a check) is not adopted and not listed: the relay closes it at the
second command with `the edge could not confirm this connection after a
restart`, and the server closes its side when its `Carried` lacks it. The
first restart after upgrading to the release that brings it therefore still ends the
links handed off before it.

**What survives, and what does not.** An honest link at a relay that takes
commands survives an edge restart when the edge is back and the server has
enrolled within the server's `CarriedGrace` (30 s) of losing the edge. A
longer outage ends it at the server, as today. Whether the updater's restart
of the edge fits in 30 s is not established; the measurement below
is the first step with a carried session across `aether-edge-update`. Links at an
older relay are not re-adopted (it reports nothing) and end at the server's
`Carried`, as today.

**Its pull request** (it would follow step 5's PRs 7 and 8):
`feat(edge): keep relay-carried connections through an edge restart` - a
restarted edge re-adopts the honest connections its relays carry and closes
only those it would not admit now. Files: `internal/edge/proto/regionalpass.go`
(sealed `facts`), `internal/edge/regional/{regional,control}.go` (keep the
server-side pass, return it to a new instance), `internal/edge/relay/{connect,control,regionals}.go`,
`docs/edge.md` (Regional relays, Updating the edge), `docs/testing.md`,
`internal/edge/edgetest` upgrade check. About 400. Tests: facts sealed and
opened under both step 4 keys; tampered seal, foreign signature, other relay
or id, old-format pass not adopted; an older relay still accepts the
extended pass; blocked server, blocked or deleted account, revoked device,
removed member, unclaimed server each refused; limits applied oldest first;
duplicate id across relays closed; enrollment waits for the adoption round
at most 5 s and its `Carried` lists adopted links; a replayed pass for an
ended link is ended by the server's `Carried` answer; a server that never
returns drops its adopted links after `CarriedGrace`.

**What must be measured first.** How long `aether-edge-update` keeps the edge
away when it restarts it, against the server's 30 s `CarriedGrace`
(`limits.go:69`): a qualification step with a carried session across an
update that records the gap. If the gap does not fit, the proposal saves
nothing until `CarriedGrace` is raised, which is a server release and makes
servers keep links the edge may no longer hold for longer; that is the
owner's call.
