# The edge at scale: keep, evolve or replace

Written 2026-12-03 as research. The owner read it the same day and
decided; section 3 records each decision. Steps 3, 4 and 5 are approved
to build, in that order. Step 2 is the owner's, from
[`handoff-hosted-edge.md`](../../research/2026-12-03-edge-at-scale/handoff-hosted-edge.md).
The evidence, the model and the reviews are in
[`research/2026-12-03-edge-at-scale/`](../../research/2026-12-03-edge-at-scale/README.md).
The edge is the relay described in [`docs/edge.md`](../../docs/edge.md).

Every number here is one of three kinds, and says which: **code** (a file
and line, in the evidence files), **measured** (run in a sandbox on
loopback on 2026-12-03; scripts and raw output under `measure/`), or
**model** (computed from stated assumptions; rerun it with other numbers).
No production number was read. Where one is needed the text says "not
established" and section 7 lists the reading that settles it. Pull request
counts are estimates and say little about size: the six regional-relay
pull requests ran from 77 to 4,488 lines.

## 1. The verdict, on one page

**Keep the design. Replace nothing. Fix how the edge restarts now, and
start the operations work a growing company needs, in the order below.**

The edge's shape is right for a company that grows fast: both sides dial
out, SSH runs end to end so the relay cannot read it, the server alone
decides what a person may do, and the whole thing is one binary anyone can
run. Regional relays (merged in #1397 to #1408) can take SSH bytes off
the edge's host; whether the hosted edge lists any is not established. No alternative read for this research beats that on the
same model without giving up one of the two strengths or adding a second
transport stack for a gain nobody has measured.

What is not ready for growth is the operation of one process:

1. **A restart is the weak point, and it has no shown margin.** Measured
   on 2 CPUs with servers that send what the real agent sends: with 1,000
   reconnecting the edge recovered, in 100 to 106 s on a disk with a
   10 ms `fsync`, while refusing connections on the way; with 2,000 it
   did not recover within 3 minutes, in 3 runs of 3 (the edge killed,
   not updated; 2 runs on tmpfs, 1 on that disk). Those runs had
   one-entry member lists and no clients reconnecting, so they flatter
   the edge; the model computes trouble from about 600 claimed servers on
   that disk. The cause is a queue on SQLite's one write lock: every
   reconnect runs an update whether or not anything changed, then two
   committed writes, through a connection pool with no bound, and a
   handshake that waits past 10 s is dropped and dials again. The updater
   rolls a release back unless 90% of servers return within 120 s, a
   wait that starts once the new edge is healthy and serves its key. No
   update was run; that it would roll back a good release past that
   point is inferred from the kill runs. Whether more CPUs or the
   production disk move the limit is not established.
2. **Every restart drops every connection**, including those a regional
   relay carries, and there is no second edge. In the model's expected
   case one restart cuts off 100 people mid-work at about 83 servers and
   1,200 at 1,000.
3. **Nothing limits or shows who relays the bytes**, per server or per
   account, and a block ends no open connection. One person relaying
   100 Mbit/s for a month moves as much as about 4,000 expected servers:
   about 13 EUR where transfer is included, about 2,837 USD where it is
   metered.
4. **The signing key can never be replaced without a person at every
   server.** Today a new `edge_key` needs `edge trust` run by hand on
   each server. That cost grows with every server installed, unlike any
   other item here.
5. **A buyer's security review has gaps around the design, not in it**:
   no record of who connected to what, GitHub as the only sign-in, device
   tokens that never expire, no status page, no stated location of the
   data, no incident procedure.

Steady load comes later, by a margin that rests on assumptions. In the
expected case one 4-core, 8 GB host holds until roughly 6,000 to 12,000
servers (four limits modelled apart on measured costs, never run as one
load). Moving one input to the end of its stated range, such as 20
members a server, brings the port or CPU limit to about 1,500 to 2,500.
The bill at 10,000 servers is about 80 to 110 EUR a month where transfer
is included and about 7,300 USD where it is metered, each for one host
that is by then past a 1 Gbit/s port, so more than one host in fact. Of
the costs the model counts, the provider is the only large one. It
counts no labour.

| Part | Verdict | What changes |
| --- | --- | --- |
| Sign-in and accounts | Keep; evolve when a customer needs it | GitHub stays. One generic OIDC provider when a named customer without GitHub asks. A lifetime for device tokens |
| Admission and revocation | Keep | The server checks the edge's signed grant and decides. Add records of admitted connections. Let servers accept a successor signing key |
| Data path | Keep the splice and regional relays | More relays where people are, once a relay can count and end a connection for the edge. No direct path, QUIC, provider tunnel or anycast now; section 5 says what reading would reopen each |
| Database | Keep SQLite | One writer connection, no write when nothing changed, a restore drill, hourly backups. No managed database: it does not allow a second edge process |
| Operations | Evolve, starting now | Restarts that recover; usage per server; alerts and outside probes; a tried recovery; a status page |

Ranked steps are in section 2 and the owner's decisions in section 3.

## 2. Steps, ranked

"When" is the point at which the step becomes necessary, in claimed
servers of the model's expected case unless it says otherwise. Money is a
month, from the vendor pages read on 2026-12-03
(`model/sources-prices.md`).

| # | Step | When | Pull requests | Money a month |
| --- | --- | --- | --- | --- |
| 1 | Take the readings in section 7 on the hosted edge (read-only) | Now | 0 | 0 |
| 2 | Configuration and practice on the hosted edge, no code: lengthen the updater's wait for servers (`AETHER_EDGE_UPDATE_SERVER_WAIT`, `..._SERVER_TOLERANCE` in its env file) and add an `OnFailure=` alert; raise nginx's `worker_connections` if nginx is in front; start outside probes of `/healthz` and certificate expiry and keep their history; run a restore drill with times; back `edge.db` up hourly off the host, with a retention period and without the key; check the key's offline copy; write what to do if the key leaks | Now | 0 | A bucket; a probe service (price not read) |
| 3 | Make a restart recover. In order: one writer connection for the store and a separate pool for reads, so handshakes stop piling up inside SQLite; no write when a reconnecting server's name, access policy, owner and directory are unchanged, and, while the edge records origins, its relay origin and agent version too, compared outside the write lock (the enrollment time changes at every reconnect, so that write has to be made rarer too); refuse early and fast when the queue is long, and do not close a control connection because its directory could not be stored within 10 s: keep the latest directory and retry until it is stored, since the agent sends it again only when it changes; index connections by server, since each connect and disconnect scans all of them under one lock. Then rerun the storm at 2,000, 5,000 and 10,000 with clients reconnecting and member lists of real size, and keep that test | Now; trouble computed from about 600 servers, measured failing at 2,000 online | 4 to 7 | 0 |
| 4 | Servers accept a successor signing key that the current key signed, and carry over what they keep per pinned key, such as the owner, so the server is not left ownerless. It is for planned rotation: a leaked key can sign its own successor, so a compromise still needs trust that does not rest on the old key | Now: every server installed before it ships needs a person later | 2 to 3 | 0 |
| 5 | Count relayed bytes per server and account at the edge, export the top users, let a block end open connections without a restart. Then the same at regional relays, which today report one total and can end nothing for the edge | Before sign-ups grow by themselves; one abuser is enough. Before relays carry much | 2 to 3, then 2 to 4 | 0 |
| 6 | Host the edge and its relays where outbound transfer is included or flat | When transfer becomes a line on the bill; never if already so | 0 | Section 4 |
| 7 | A status page from the probes of step 2; alert rules shipped with the docs; process memory, descriptors and database wait exported | Before the first team pays | 1 to 2 | Not read |
| 8 | One trust page, `SECURITY.md` with a private channel, the hosted edge's facts in `docs/privacy.md` (location, sub-processors, log retention, controller or processor), an incident and breach-notice procedure | Before the first security review | 2 to 3 | 0 |
| 9 | Records with a retention period: the edge writes one line per sign-in and admitted connection; the server records accepted relayed connections and device approvals in a bucket of their own, with an export | Before the first customer of about 100 people (inference) | 2 to 4 | 0 |
| 10 | A lifetime for device tokens, and a server setting for the maximum age of a sign-in. The age is per account and is the edge's word, so it bounds off-boarding lag, not a stolen device | With step 9 | 2 to 4 | 0 |
| 11 | Sessions at a regional relay survive an edge restart: the server reports each connection it holds with the grant the edge signed for it; the edge checks token, account and blocks before keeping it | Only once the readings show a real share of connections on relays (the model's expected case has none). Then when restarts cut off more people than you accept | About the size of the regional-relay feature; with the session that owns it | 0 |
| 12 | A warm standby edge: a second host with a replica and the key, switched by hand after the first is fenced off | When an outage as long as a rebuild is not acceptable. Needs steps 4 and 9 first | 2 to 4 plus running replication | One small host |
| 13 | One generic OIDC provider at the edge | When a named customer without GitHub asks | 4 to 6, and an edge protocol version | 0 |
| 14 | Fewer writes per connection (two timestamp writes per SSH connection), an index for the sign-in lookup, or a faster disk | Before about 11,000 servers at a 10 ms `fsync` in the expected case (model; about 74,000 at 1 ms; about 2,800 with 20 members a server) | 1 to 2 | 0 |
| 15 | Several edge processes | Not before one process is shown too small after steps 3 and 14 | 10 or more | A networked database, more hosts |

**Cheap now, closes the largest risk:** steps 1, 2 and 3. Step 1 is free
and replaces the model's widest assumptions. Step 2 needs no product
change: it stops the updater rolling back a good release, starts the
history an uptime figure needs, and turns "a lost host forgets every
account" into a restore with a known time. Step 3 is the only finding
here that turns a routine update into an outage, and it is in code the
team owns. Step 4 is small and is the one item that gets dearer with
every server installed.

Cautions the reviews added to these steps:

- Step 3: spreading reconnects over a longer window is not in the list.
  Only the edge can scale that window, through its drain hint; a crash
  sends none; existing agents clamp its wait and its jitter to 60 s each,
  so a hint can delay a server by just under 120 s; and a wait past the 30 s
  grace closes the sessions at relays that #1418 just protected.
- Step 5: until relays report bytes per connection and take a close from
  the edge, every relay added moves bytes out of reach of a block. Only
  the server can close a connection at a relay, and an abuser owns the
  server.
- Step 11 changes a promise in `docs/edge.md`: a revocation made at the
  edge while a server cannot reach it closes that server's relay
  connections within about 90 seconds today. A restart the server comes
  back from within that time keeps the bound, if the edge checks each
  reported session before the deadline and closes the rest; keeping
  sessions through a longer outage needs a longer, stated bound.
- Step 12: a replica that lags brings back revoked device tokens, lifted
  blocks and deleted accounts, and loses account deletions still owed to
  servers. Control connections do not look DNS up again, so the first
  host must be stopped before the second serves, or two edges run with
  one key.

**Not recommended now**, with the reading that would change that
(section 5 has the comparison):

- A direct path with the relay as fallback: only if relayed bytes become
  a real bill that included-transfer hosting does not remove, or relay
  latency is a measured complaint that regional relays do not fix.
- QUIC between hops: it does not change the bill, the single host or how
  a byte stream behaves. Its one gain is a phone keeping a session across
  a network change.
- A provider's tunnel or Workers as the data path: each takes away
  "anyone can run their own edge" or puts a provider where it reads
  sign-in tokens. Cloudflare's self-serve terms forbid using the services
  "to provide a virtual private network or other similar proxy services"
  without its written permission; whether that covers a relay is a legal
  question.
- A T3 Connect style control plane: its data path is a provider's tunnel
  that hands the host plain HTTP, so TLS ends at the provider.
- A managed database: the registry of connections in memory, not the
  database, is what keeps the edge to one process.

## 3. Decisions that are the owner's

Decided by the owner on 2026-12-03: the pick in each of 1 to 3 and 5 to
10. Decision 4 waits for the readings of section 7.

1. **Does Cloudfield operate its own relays, or rent a provider's
   network as the path?**
   Options: (a) operate the edge and regional relays as today; (b) move
   the data path to a provider (Cloudflare Tunnel or Workers, ngrok);
   (c) hosted-only, no self-hosted edge.
   Pick: (a). (b) and (c) each give up one of the two strengths, and the
   bill that (b) would remove is small where transfer is included.
   **Decided: (a).**
2. **How much may a restart of the edge disturb people?**
   Options: (a) as today: every connection drops; (b) fix recovery only
   (step 3), restarts stay visible; (c) also keep sessions at regional
   relays across a restart (step 11); (d) several edge processes
   (step 15).
   Pick: (b) now. (c) only after the readings show how many connections
   relays carry: it helps only those, and past a restart of about 90
   seconds it lengthens the documented 90-second revocation bound. (d) costs ten or more pull requests and
   puts the single-binary edge at risk.
   **Decided: (b).**
3. **What happens when the edge's host is lost?**
   Options: (a) rebuild from backup, as documented; (b) the same,
   drilled, with hourly off-host backups (step 2); (c) a warm standby
   switched by hand (step 12); (d) automatic failover.
   Pick: (b) now, (c) when a paying team depends on the hosted edge and
   steps 4 and 9 exist. (d) risks two edges with one key.
   **Decided: (b).**
4. **Where is the hosted edge hosted?** The repository does not say where
   it is today. Options: (a) a provider with included or flat transfer;
   (b) a hyperscaler with metered transfer, for its other services.
   Pick: (a) for the edge and every relay. Of the costs the model counts,
   this choice is the only large one at 10,000 servers.
   **Not decided: waits for the readings.**
5. **Is sign-up open to any GitHub account, with no limit on bytes?**
   Options: (a) as today; (b) open, with bytes counted per server and
   account and a way to stop one (step 5); (c) the same plus a monthly
   allowance for accounts that do not pay; (d) invitation only.
   Pick: (b) now. (c) is a pricing decision to take once step 5 counts
   what each account uses; step 1 gives only the edge's total.
   **Decided: (b).**
6. **When does sign-in go beyond GitHub?**
   Options: (a) when a named customer needs it; (b) design now, build
   then; (c) build now.
   Pick: (a), and say in the trust page that a company without GitHub
   can already use its own identity provider through a tailnet
   ([`docs/networking.md`](../../docs/networking.md)). The cost is known; demand
   is not.
   **Decided: (a).**
7. **Does the hosted edge publish an uptime figure?**
   Options: (a) nothing; (b) probes now (step 2), a status page next, a
   figure after 90 days of history; (c) a figure now.
   Pick: (b). There is no measurement to base (c) on.
   **Decided: (b).**
8. **Where do records of connections live?**
   Options: (a) nowhere, as today; (b) lines in the edge's log and the
   server's audit history, each with a retention period (step 9); (c) a
   queryable store at the edge.
   Pick: (b). It answers "who connected to what, when" on a hosted and a
   self-hosted edge alike, and keeps the edge from holding more personal
   data than a log.
   **Decided: (b).**
9. **Should setup steer teams harder to `approved-devices`?** Under it a
   forged sign-in only yields a device waiting for approval; under
   `account` a compromised edge reaches every member of the server. The
   server's flag defaults to `approved-devices`, and setup and the docs
   already recommend it for a team with code or credentials to protect,
   but setup makes the administrator choose and lists `account` first.
   How many servers of the hosted edge chose which is a reading in
   section 7.
   Options: (a) as today; (b) list `approved-devices` first in setup and
   say in the trust page that it is the policy the claim "a compromised
   edge cannot let itself in" holds under.
   Pick: (b). It is small, and it decides whether that claim is true for
   most customers.
   **Decided: (b).**
10. **When does the company buy a penetration test and start SOC 2?**
    Options: (a) when a sale needs it; (b) a penetration test of the edge
    now, SOC 2 when a sale needs it; (c) both now.
    Pick: (b) after steps 3 to 5, so the test is of the edge you mean to
    keep. This research found no evidence of demand either way.
    **Decided: (b), the test after steps 3 to 5.**

## 4. The model

The model is `research/2026-12-03-edge-at-scale/model/model.py` with its
inputs in `assumptions.json`. Run `python3 model.py`, change any input
with `--set name=value`, pick `--scenario low|expected|high`. Its
write-up, with every assumption judged, is
`evidence/03-growth-model.md`.

Inputs that carry the result, expected case: 5 members and 7.5 devices
per server, 80% of servers online, 24% of members active at peak, 1.5 GiB
relayed per member a month (7.66 GiB per server). No traffic input is a
measurement of a real member; the low and high cases put every input at
its light or heavy end at once (0.12 and 997 GiB per server a month), a
corner bound and not a likely range. One reading replaces the whole
traffic block: bytes a month divided by claimed servers.

| Expected case | 10 servers | 100 | 1,000 | 10,000 |
| --- | --- | --- | --- | --- |
| Members | 50 | 500 | 5,000 | 50,000 |
| Control connections | 8 | 80 | 800 | 8,000 |
| SSH connections at peak | 38 | 384 | 3,840 | 38,400 |
| Relayed a month | 76.6 GiB | 766 GiB | 7.5 TiB | 74.8 TiB |
| Peak rate | 1.7 Mbit/s | 17 Mbit/s | 165 Mbit/s | 1,652 Mbit/s |
| Edge memory, process and kernel | 22 MiB | 66 MiB | 503 MiB | 4.8 GiB |
| One host and transfer, a provider with 20 TB included (EUR; at 10,000 the host is past its 1 Gbit/s port, and the plan priced was listed as unavailable when read again, the nearest giving about 107) | 8.99 | 8.99 | 8.99 | 79.75 |
| One host and transfer, a metered hyperscaler (USD) | 121.91 | 194.60 | 929.76 | 7,287.42 |
| People cut off by one restart | 12 | 120 | 1,200 | 12,000 |

Where each thing first hurts, in claimed servers (low / expected / high):

| What | First hurts at | What runs out | Kind |
| --- | --- | --- | --- |
| A metered provider's free 100 GB | 732 / 11 / 1 | the bill | model, prices read |
| nginx in front at its default 768 connections | 415 / 45 / 4 | configuration | model; whether the hosted edge uses nginx is not established |
| 100 people cut off by a restart | 833 / 83 / 9 | patience | model; the threshold is a choice |
| A spent egress budget paces everyone to 256 KiB/s (only if a budget is set; default none) | 5,560 / 84 / 1 | coded limit | code and model |
| Restart: writing every reconnect takes longer than the 10 s handshake limit, 10 ms `fsync` (1 ms: 4,167 expected) | 794 / 595 / 501 | the disk | model on measured writes |
| Restart does not recover | 1,667 to 3,333 / 1,250 to 2,500 / 1,053 to 2,105 (1,000 online recovered, 2,000 did not; one-entry member lists, no clients reconnecting) | SQLite's write lock | measured, 2 CPUs, loopback |
| The updater rolls back a good release | the same range | the updater's 120 s rule | inferred from the measured kill restarts; no update was run |
| An included 20 TB a month | 146,312 / 2,204 / 13 | the bill | model |
| A 1 Gbit/s port | 858,019 / 6,053 / 15 | hardware | model; port speed assumed |
| One CPU core at peak (four cores at about 26,900) | 237,538 / 6,719 / 17 | hardware | model on measured cost, loopback |
| The database's one writer, steady load, 10 ms `fsync` (1 ms: 74,114 expected) | 435,881 / 11,204 / 195 | the disk | model on measured cost |
| Memory of an 8 GB host | 124,152 / 11,767 / 707 | hardware | model on measured cost |
| A browser sign-in holds the write lock 0.1 s | 74,583 / 29,833 / 7,458 | a missing index | model on a measured 0.6 microseconds an account |
| 48 SSH connections on one server | 353 / 50 / 7 members on that server | coded limit | code and model |

Measured costs behind it (`evidence/02-measurements.md`, verified by a
second run): 47 to 49 KB of memory per idle server and 94 to 96 KB per
idle spliced connection; 0.9 to 2.0 CPU-seconds per GiB in 32 KiB writes
and 8.5 to 14 in 1 KiB writes; one committed write about 10 ms on the
sandbox disk, one at a time, so 20 to 31 connection set-ups a second with
two writes each; past that queue the edge answers `internal error`.

What the model does not hold: how often anything fails; contention on the
one mutex that guards the registry, which several paths hold while they
scan every connection (a reviewer timed one scan at 0.66 ms with 38,400
connections: nothing at steady load, seconds of lock time in a mass
reconnect); the four hardware limits run together as one load; a real
network card; the proxy in front; labour.

## 5. The alternatives, on the same model

S is 1,000 long-lived connections and 1 TB relayed a month; L is 10,000
and 10 TB. Build cost is an estimate in pull requests. Each row's source
file is named; prices carry their URLs there.

| Alternative | Replaces | Build | Run a month | Latency | Egress at the edge | End-to-end SSH | Run your own edge | Lock-in | Verdict |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Regional relays, as built | nothing | 0 | a small host each | shorter near a relay; not measured | moves to the relay's host | kept | kept, optional | none | Keep; add relays |
| Direct path, relay as fallback (Tailscale's DERP pattern, ICE with pion) | the splice for the direct share | 8 to 12 | relays for the rest, plus STUN | removes the detour for the direct share | falls by the direct share: vendors say about 9 in 10 with no method; the one study with a method measured 70% ± 7.1% | kept | kept only if optional; adds a UDP port | low | Not now. It shows the server's address to clients and opens a UDP socket on a server documented to open none |
| iroh | the same, plus the relay protocol | not established; Rust behind cgo, no official Go version | own relay or from 19 USD | as above | as above | kept only if SSH runs inside it | a second binary | high | No |
| QUIC, MASQUE or WebTransport between hops | the WebSocket on each hop | 5 to 8 | same hosts, a UDP port | none; survives a network change | none | kept | kept; nginx cannot be shown to proxy it | low to medium | Not now |
| Cloudflare Tunnel with Access | splice, admission, sign-in | 8 to 15 | 7 USD a seat once past 50 people: 7,000 at 1,000 people | not measured | no per-GB price found | kept only with a client-side wrapper | lost | high | No; terms clause 2.2.1(j); 1,000 tunnels an account |
| Workers and Durable Objects as the edge | everything | 25 to 40 | S: about 5 to 1,457 USD; L: about 5 to 14,574, by how much sessions idle | not measured | 0 | kept, but the provider ends the outer TLS and reads tokens | lost | very high | No |
| Spectrum in front | the front door | 1 to 2 | raw TCP is Enterprise only; price not established | origin still one host | 1 USD a GB on the plans that publish one | kept | kept | medium | Only if an attack on the host becomes real |
| Fly.io for regional relays | a hosting choice | 1 (PROXY protocol) | S: 49 to 149 USD; L: 246 to 1,246 | near anycast entry | 0.02 to 0.12 USD a GB | kept | kept | low | An option for relays; metered |
| ngrok as the path | splice; drops admission | 3 to 6 | S: 119.50 USD; L: 1,019.50 | not established | 0.09 to 0.10 USD a GB | kept | lost | high | No |
| T3 Connect style: control plane only, provider tunnel per server | the splice and the relays | 8 to 12 | first 1,000 tunnels free, then 4.50 USD each | via the provider | near zero | at risk: T3's tunnel hands the host plain HTTP, so TLS ends at the provider; Cloudfield's own edge also ends TLS, for connector requests only | lost as one binary | high | No. Regional relays give the same shape with Cloudfield's own data plane |
| Geo DNS or anycast for relays | the edge naming a relay per connection | 3 to 6 | DNS queries; an address | no gain over the server's own measurement | none | kept | optional at best | low to medium | No; the two ends can land on different relays, and long TCP connections can reset on a route change |
| Warm standby edge | rebuild after a lost host | 2 to 4, plus running replication | one more small host | none | none | kept | kept, optional | low | Step 12 |
| Several active edges | the single process | 10 or more | a networked database, more hosts | none | none | kept | at risk | low to medium | Step 15, late |
| Relays admit without the edge for a time | the 90 second rule | 2 to 3, then 5 to 8 | none | none | none | kept | kept | none | Not as designed: a device revoked at the edge could open new connections until its grant expires. Step 11 is the narrower form, for connections already open |
| Managed Postgres, Turso, LiteFS in place of `edge.db` | the store | 2 to 10 | 5 to 38 USD entry | a network call per token check | none | no effect | a database server, or two back ends | medium | No |
| SQLite with a restore drill; Litestream as an option | the backup interval | 0 to 2 | a bucket | none | none | no effect | unchanged | none | Step 2 |

Sources: `evidence/04-direct-and-quic.md`,
`evidence/05-provider-paths-and-database.md`,
`evidence/06-control-plane-only-and-many-relays.md`. Each was checked
against its sources by a second reader; the changes are in each file's
"Verification" section.

## 6. The detail

### 6.1 What the edge is today

Full account with file and line: `evidence/01-edge-as-built.md`.

- **One process on one host.** `aether-edge serve` serves a relay origin
  and a sign-in origin per address pair, behind nginx or with its own
  certificates. It holds `edge.db` (SQLite, write-ahead log, one writer),
  `edge_key` (an Ed25519 key that never changes) and, in memory only, the
  registry of every server's control connection, every splice, the
  records of connections at regional relays, the rate limiters and
  pending requests. A second process cannot serve the same servers:
  nothing shares that registry.
- **Regional relays** are `aether-edge relay` on other hosts, up to 16.
  They carry a member's SSH connection when its server chose one by its
  own measurement. Sign-in, the admission of every connection,
  revocation, claims, MCP connector requests and every control
  connection stay on the edge.
- **State and backup.** `edge.db` holds accounts, devices, claimed
  servers and owners, blocks and owed deletions, secrets as hashes.
  `aether-edge backup` copies it while the edge runs; the docs say daily.
  Losing it means every client signs in again and every server is
  claimed again; members and roles live on the servers and survive.
- **Updates.** Images are built, attested and promoted through channels;
  `stable` waits 24 hours. The updater pulls daily, checks the promotion,
  backs up, switches, then checks the version, readiness, the key and
  that claimed servers are back within 10% inside 120 s, and rolls back
  when a check fails. An update restarts the edge once.
- **During an outage** servers keep running and redial (1 s to 60 s
  backoff, with jitter). Connections through the edge drop at once and
  those at a relay within about 90 seconds; after a restart they drop as
  soon as the server is back, because the edge's first list of carried
  connections is empty. Tailnet links, `--addr` links and member SSH keys
  keep working. Sign-in and `cloudfield servers` fail.
- **Limits** are per server, device, address or account: 48 SSH
  connections and 8 connector requests a server, 16 connections a device,
  3 unclaimed servers an address, and the rate limits in
  `evidence/01-edge-as-built.md` section 6, each with what it protects.
  The only edge-wide limits are 10,000 unclaimed servers, 16 relay
  origins and 16 regional relays. Nothing limits claimed servers, control
  connections, splices, accounts, memory, or bytes per server or account.
  The egress budget is one number for the whole edge, off by default;
  once spent everyone shares 256 KiB/s until the month ends, except
  connections already at a regional relay, which stay unpaced until they
  end.

### 6.2 Where it breaks as use grows

Section 4 has the table; `evidence/03-growth-model.md` has the sections
on failure, the database, abuse and on-call work.

- **One host's failure or one bad release** takes down every relayed
  connection and every sign-in. Recovery from a bad release is the
  updater's rollback: up to 180 s, 300 s and 120 s of checks, then a
  second restart. Recovery from a lost host is a rebuild from backup with
  no measured time.
- **The database** is small (about 1 KB a person, summed from measured
  row sizes) and is not
  the limit under steady load until about 11,000 servers on a slow disk
  in the expected case (about 2,800 with 20 members a server).
  It is the limit in a restart, where every server writes twice within
  seconds.
- **Abuse.** Any GitHub account signs in; anyone enrolls a server. One
  owner of both ends can relay anything, unread and uncounted. A block
  ends no open connection without a restart, which drops everyone. With
  a budget set, one account, or a regional relay's host reporting a
  false count, can spend it and slow every member of every server for
  the rest of the month.
- **Denial of service that growth makes likely.** The edge holds at most
  10,000 unclaimed servers, 3 an address: about 3,334 IPv4 addresses or
  209 IPv6 /48s fill it, and then no new server can enroll. The
  connector endpoint `/mcp/<server id>` is public, reads up to 1 MiB of
  body before the server authenticates anything, and has no rate limit
  on requests; a reviewer infers from the code, without running it, that
  slow bodies from a few addresses could hold much of the one process's
  memory. Anyone who knows a server id can hold that server's 8
  connector slots.
- **On call.** Three alerts are described in the docs and none ships as
  a rule. There is no status page, no announcement of a restart, no
  per-tenant series, no standby. A failed certificate renewal "is
  reported nowhere" (`docs/edge.md`). The updater runs at 04:00 UTC and
  tells nobody when it fails. A fix that cannot wait still meets
  `stable`'s 24-hour rule unless an administrator overrides it. When
  GitHub is down nobody can sign in anew; connections with a device
  token still work. How often any of this happens is not established,
  so how many servers one person can run is not either; after steps 2,
  3 and 5 it is plausibly about 1,000 (inference).

### 6.3 What customers will ask

`evidence/07-customer-and-security-asks.md` has the table of 30 asks,
with what exists and where. Which customer asks at which stage is
inference from how comparable products package these features.

What the design already answers, and must keep:

- **The relay cannot read SSH.** What it can do is stated in
  `docs/edge.md`, "What an attacker can do": it reads MCP connector
  requests, which are HTTP; it sees who connects to what, when and how
  much; it can send a first `--from-edge` link to the wrong server; it
  can take an invitation's secret through the join page; and the list of
  regional relays it sends is unsigned.
- **A compromised edge cannot let itself in** on a server whose policy
  is `approved-devices`: a forged sign-in only yields a device waiting
  for a person's approval. It can still act as a member's MCP connector.
  Under `account` it reaches every member of the server. Setup makes
  the administrator choose between the two and recommends
  `approved-devices` for teams (decision 9).
- **A regional relay holds no signing key and no database.**
- **Anyone can run their own edge**, which already answers data
  residency and a dedicated edge for a customer willing to run one.
- Releases are signed and attested; secrets are stored as hashes.

What it does not do: sign-in beyond GitHub; SCIM; records of sign-ins
and connections; export to a SIEM; a status page or an uptime figure;
region pinning (regional relays choose by latency, not by law);
rotation of `edge_key`; expiry of device tokens; an organisation's view
of its members across servers; an SBOM; a stated location and
sub-processors for the hosted edge; a vulnerability reporting channel;
an incident and breach-notice procedure; a penetration test or SOC 2
report (not established).

One ask would break a strength if answered at the relay: session
recording. It belongs on the server.

### 6.4 Bearing on work in flight

- **#1418** (another session's; merged on 2026-12-03 while this was
  written): caps a server's redial wait at 15 s while it holds sessions
  at a relay, so it stops closing them itself while the edge is up. It
  does not change what a restart of the edge does: the edge's first list
  of carried connections is still empty. It bounds step 3: reconnects
  cannot be spread past the 30 s grace without closing those sessions.
- **Step 11** touches the same code and the question #1403 left open in
  its description: whether a relayed session should outlive its server's
  control connection. It should be designed by, or with, the session
  that owns regional relays.
- **Step 3** changes what a reconnect writes. The storm harness under
  `measure/` sends what the real agent sends and can serve as its test;
  a storm of 10,000 may be more than the shared CI runners can hold. A
  reviewer's two scratch programs are in `reviews/experiments/`: with
  the store held to one connection, 3,000 enrollments that change
  nothing took 0.28 s in place of 8.2 s; with a transaction added, four
  connections did better than one, hence a writer and a read pool.
- The design document the regional-relay pull requests cite is not in
  the repository; where it lives is not established.

## 7. Readings only the owner can take

All read-only, on the hosted edge's host. Each replaces a model input.

| Reading | Command or series | Settles |
| --- | --- | --- |
| Servers connected | `aether_edge_servers{state="claimed"}` on `/metrics` | Where on the scale the edge is today |
| Bytes a month | `aether_edge_egress_month_bytes`, and the `egress` table of a backup copy | The whole traffic block: bytes per server a month (model expects 7.66 GiB) |
| Connections | `aether_edge_splices`, `aether_edge_carried_connections` | Connections per member; the share on relays |
| Budget | `aether_edge_throttled`; the egress budget line of the env file | Whether one account can slow everyone today |
| Access policies in use | on a backup copy: `SELECT access_policy, count(*) FROM servers GROUP BY 1` | How many servers a compromised edge could reach; decision 9 |
| Provider, host size, transfer allowance, last bill | the provider's console; `nproc`, `free -m` | Decision 4; every cost row |
| Disk | `dd if=/dev/zero of=<scratch file> bs=4k count=200 oflag=dsync` on the data volume (the one reading that writes, to a scratch file) | Every disk row: 10 ms or 1 ms |
| Process size | `docker stats --no-stream aether-edge`; `grep VmRSS /proc/<pid>/status` | The memory model |
| Proxy | `nginx -T \| grep worker_connections` | The nginx row |
| Restarts and updates | `journalctl -u aether-edge-update`; `docker inspect -f '{{.RestartCount}}' aether-edge` | How often a restart happens; whether a rollback has |
| Time for servers to return after the last update | the updater's journal lines for the server check | The restart limit on the real host |
| Whether origins are recorded | the retiring options in the env file | Two or three writes per reconnect |
| Backups | `ls -l /var/lib/aether-edge/backups`; `systemctl list-timers` | Decision 3 |
| Offline copy of `edge_key` | compare fingerprints as in `docs/edge-retire.md`, "Rollback" | Whether a lost host is recoverable at all |
| Accounts and devices | `aether-edge accounts list`, `servers list` (line counts) | Members and devices per server |

## 8. Not established

- Every production number; section 7.
- The restart limit between 1,000 and 2,000 servers online, on more than
  2 CPUs, on a real disk, behind nginx, and with member directories
  larger than the test's.
- CPU per byte on a real network card; the cost of nginx's TLS.
- Latency through the edge, a regional relay or a direct path. Nothing
  was measured.
- The share of real client and server pairs that could connect directly.
- Whether Cloudflare's clause covers a relay product; a legal question.
- How often the edge fails or restarts, so no uptime figure.
- Demand: which customer asks for what, and when.

## 9. Found on the way

Outside this research's goal and the same on `main`; listed in the pull
request, not fixed here.

- `docs/security.md` says `govulncheck` runs on every pull request; the
  CI workflow skips it on pull requests.
- The edge image is built without an SBOM.
- A paragraph of `docs/networking.md` appears twice in a row.
- Device approval on a server is not in its audit history.
