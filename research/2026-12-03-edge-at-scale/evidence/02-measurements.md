# 02. What the edge costs per unit of load, measured

Measured on 2026-12-03 in this sandbox, at commit `6f177c29b`. Everything
ran on loopback; nothing outside this machine was contacted and no sign-in
ran. The harness is `research/2026-12-03-edge-at-scale/measure/` (called
`measure/` below); `measure/README.md` says how to rerun it with one command
(`sh research/2026-12-03-edge-at-scale/measure/run-all.sh`). Raw output is
`measure/out/*.jsonl`; `measure/out/summary.txt` is `summarize.py` over it
(min / median / max over runs), `measure/out/storm-summary.txt` is
`stormsummary.py`.

A number below written `a / b / c` is min / median / max over 3 runs. "KB"
is 1,000 bytes; "MiB" and "GiB" are binary.

## 0. The machine, the harness, and what they cannot show

| Fact | Value | Source |
| --- | --- | --- |
| CPUs (`nproc`) | 8, AMD EPYC 9V45, a shared virtual machine | `nproc`; `/proc/cpuinfo` |
| Go | go1.27.0 linux/amd64 | `go version` |
| Kernel | 6.18.63-aether | every `env` record in `measure/out/*.jsonl` |
| Memory | 8.6 GiB, 2 GiB swap | `free -m` |
| Open-file limit | 524,288 (soft = hard) | `nofile` record, `measure/out/idle.jsonl` |
| Disk under `/tmp` | ext4 on a virtual disk; one `fsync` of a 4 KiB write takes 7 ms when the machine is quiet, 10 to 20 ms mean and 34 to 137 ms p99 during these runs | `disk_fsync` records in `measure/out/db.jsonl`, `db-quiet.jsonl` |
| `/dev/shm` | tmpfs: `fsync` costs nothing. Used to take the disk out of a measurement | - |
| TCP buffers | `tcp_rmem` 4096 131072 33554432; `tcp_wmem` 4096 16384 4194304 | `/proc/sys/net/ipv4/` |

**CPU steal.** The hypervisor took 12 % to 42 % of this machine's CPU time
during the runs (`measure/out/steal.txt`, from the `/proc/stat` line in each
record; the first batch has no such line). Other collectors shared the
machine. A second pass made "one run at a time" (`after.sh`, names ending
`-quiet`) was not quieter: it saw 25 % to 35 % steal and gave slower numbers
than the first. So every CPU and rate number here is a range, and the
two passes are both shown. Memory numbers do not depend on this.

**What the harness is.** `edgescale edge` is a child process that builds the
edge exactly as `aether-edge serve` does: `edge.New`, `relay.New`,
`svc.Handler()` (measure/child.go, mirroring cmd/aether-edge/main.go:139-203).
Fake servers and clients speak the wire protocol of `internal/edge/proto`
(measure/fake.go). No sshd and no SSH run; relayed bytes are zeros.
Check against the unmodified binary: `aether-edge serve --dev-listen` held
49.4 KB of RSS per idle server at 10,000 servers (`measure/out/real.jsonl`),
the harness child 47.6 KB.

**How the limits were avoided.**

- Unclaimed limit (3 unclaimed servers per address,
  internal/edge/proto/limits.go:26) and claim limits: every fake server is
  written to `edge.db` as already claimed, each owned by its own account,
  with the store's own `SignIn` and `RecordClaim` through a second handle
  (measure/fake.go:57-97). No server is unclaimed and no claim crosses the
  wire. No sign-in page is called, so no sign-in rate limit applies.
- Per-address connection limit (1,024 open connections per address,
  internal/edge/addrlimit/addrlimit.go:16): it applies only on the edge's
  own TLS listener (cmd/aether-edge/main.go:198, `rl.Listener`). The harness
  dials from 200 loopback source addresses (measure/fake.go:117-128), which
  also gets past the 28,000 ephemeral ports of one address.
- Per-device limit (16 connections, limits.go:25) and per-server limit (48
  SSH connections, limits.go:12): each fake client has its own device and
  its own server.

**What this sandbox cannot show.**

- A real network. Loopback has no NIC, no interrupts, no checksum or
  segmentation work, 64 KiB MTU and no loss. CPU per byte on loopback
  **understates** the cost on a real NIC and overstates throughput.
- TLS at a proxy. nginx is not installed. The TLS numbers are the edge
  ending TLS itself (Go `crypto/tls`, self-signed ECDSA P-256), which is
  the `--listen` mode, not the packaged nginx mode.
- Kernel socket memory per connection is an **estimate** from
  `/proc/net/sockstat` and `/proc/meminfo` before and after (section 2).
- A production disk. `fsync` here is 7 to 20 ms. Every write-rate number
  scales with that.
- Real agents and real sshd. Reconnect timing is copied from
  internal/edge/agent/agent.go:208 (`wait = minBackoff + rand.N(backoff)`,
  doubling to 60 s) and the drain wait from agent/session.go:42, not run
  from the real agent. The fake server also leaves out the owner report
  and directory push the real agent sends after every `ready`, two
  database transactions per reconnect (section 5); the Verification
  section adds them back for some storm runs.
- Steady CPU of idle servers (a ping each way every 20 s,
  limits.go:54): **not established**; no run isolated it.

## 1. Memory per idle enrolled server

Command: `edgescale idle -steps 1000,5000,10000,20000 -runs 3 -data-root
/dev/shm` (measure/batch-cpu.sh), edge `GOMAXPROCS` 5, plain HTTP. Read 25 s
after the last enrollment. "RSS" is `VmRSS` from `/proc/self/status` of the
edge child; "heap", "stack", "Go Sys" are `runtime.MemStats` (`HeapAlloc`
after a forced GC, `StackInuse`, `Sys`). Raw: `measure/out/idle.jsonl`,
`idle-40k.jsonl`, `idle-alone.jsonl`.

| Servers | Edge RSS, MiB | Goroutines | RSS per server, KB |
| --- | --- | --- | --- |
| 0 | 17.3 / 17.4 / 17.5 | 9 | - |
| 1,000 | 75.3 / 76.1 / 76.2 | 2,009 | 61.7 (median) |
| 5,000 | 247 / 249 / 251 | 10,009 | 48.6 |
| 10,000 | 467 / 471 / 479 | 20,009 | 47.6 |
| 20,000 | 908 / 914 / 920 | 40,009 | 46.7 / 47.0 / 47.3 |
| 40,000 (1 run) | 1,818 | 80,010 | 47.2 |

Per server at 20,000, all from the same runs: heap after GC 16.9 KB, heap
in use 22.3 KB, goroutine stacks 20.6 KB, Go `Sys` 47.9 KB, exactly 2
goroutines, 1 socket (1.008 file descriptors measured at 10,000). RSS per
server did not change from 5,000 to 40,000, so the cost is linear in this
range.

**File descriptors.** One per idle server at the edge. The packaged unit
sets `LimitNOFILE=1048576` (packaging/systemd/aether-edge.service:61). This
sandbox allowed 524,288 and the largest run used 40,000. Behind nginx each
connection also takes two nginx descriptors and one `worker_connections`
slot twice; docs/edge.md:1845-1848 says to raise `worker_connections` above
768. nginx memory per connection: **not established**.

**Kernel memory, estimate.** In `idle-alone` run 1, going from 0 to 10,000
servers added 20,000 TCP sockets (both ends are on this machine) and 87.5 MB
of `Slab`: about 4.4 KB per socket, so about 4.4 KB per idle server on the
edge's side. TCP buffer pages (`sockstat` `mem`) did not grow.

**Seeding cost, a finding.** Writing 20,000 accounts with `SignIn` took
106 s and 40,000 took 541 s on tmpfs (`seeded` records). `SignIn` scans the
whole accounts table: see section 5.

## 2. Memory per open spliced connection

Command: `edgescale splice -conns 1000 -runs 3` and `-conns 4000 -runs 1`
(measure/batch-cpu.sh). Each connection is one client stream spliced to one
server data socket; 1,000 servers were enrolled first and are subtracted.
"Streaming": every connection sends 32 KiB writes as fast as it can for
10 s (5 s at 4,000), read while it runs. Raw: `measure/out/splice.jsonl`,
`splice-4000.jsonl`, `splice-alone.jsonl`.

| Per connection | Idle | Streaming flat out |
| --- | --- | --- |
| Edge RSS, 1,000 connections | 94.1 / 94.2 / 96.0 KB | 230 / 232 / 238 KB |
| Edge RSS, 4,000 connections (1 run) | 95.1 KB | 118 KB |
| Heap after GC | 99.5 KB | 103 to 105 KB |
| Goroutine stacks | 28.9 KB | 29.2 KB |
| Goroutines | 3 | 3 |
| File descriptors | 2 | 2 |

The idle cost is mostly the two 32 KiB copy buffers a splice allocates up
front (internal/edge/relay/splice.go:18, :47): 65.5 KB of the 99.5 KB heap
(inference from the code; the heap profile was not taken). The streaming
figure at 1,000 connections is garbage not yet collected plus buffers; at
4,000 connections each got less traffic and the rise was smaller.

**Kernel memory, estimate.** In `splice-alone` run 1, 1,000 idle spliced
connections added 4,000 sockets (two at the edge, two at the peers) and
18.0 MB of `Slab`: about 4.5 KB per socket, about 9 KB per connection on
the edge's side. While streaming flat out, TCP buffer pages rose from 221
to 111,629 (435 MiB, 456 MB; 460 MiB, 483 MB in run 2), so about 456 to
483 KB per connection over all four sockets and, as an estimate, half of
that, about 230 to 240 KB, at the edge. This is a worst case: every buffer is full because the sender never
pauses. An interactive terminal holds close to the idle figure.

## 3. CPU per byte relayed

Command: `edgescale cpu -procs 1 -cpus 0 -conns 1,8,64 -gib 8 -runs 3`
(plain) and `-tls -gib 4`; the edge child is pinned to CPU 0 with
`GOMAXPROCS=1`, the load generator runs on CPUs 1 to 5. CPU is the edge
child's `getrusage` user + system, after minus before. Client to server
direction unless noted. Raw: `measure/out/cpu-*.jsonl`.

| Case (one core) | CPU-s per GiB, first pass | CPU-s per GiB, second pass | MiB/s on the core |
| --- | --- | --- | --- |
| Plain, 32 KiB writes, 1 connection | 1.91 / 2.06 / 2.77 | 1.44 / 1.44 / 1.94 | 430 to 643 |
| Plain, 32 KiB writes, 8 connections | 0.95 / 1.14 / 1.18 | 1.28 / 1.49 / 1.68 | 506 to 842 |
| Plain, 32 KiB writes, 64 connections | 0.92 / 0.96 / 1.02 | 0.89 / 1.11 / 1.43 | 626 to 1,009 |
| Plain, 32 KiB, server to client, 8 connections | 0.74 / 0.77 / 0.89 | - | about 1,250 |
| Plain, **1 KiB writes**, 8 connections | 8.5 / 9.0 / 11.1 | 12.1 / 13.3 / 14.2 | 64 to 108 |
| TLS in the edge, 32 KiB, 8 connections | 1.77 / 1.93 / 1.96 | 2.69 / 2.78 / 3.09 | 307 to 562 |
| TLS in the edge, 32 KiB, 1 and 64 connections | 1.70 and 1.89 (medians) | - | about 500 to 550 |

- About 60 % of the plain cost is system time (socket reads and writes),
  40 % user (websocket framing and masking): second pass, 8 connections,
  0.67 user + 0.82 system.
- Cost follows the number of messages more than the number of bytes. 1 KiB
  writes cost 9 to 13 CPU-s per GiB, which is 9 to 13 microseconds per
  relayed message; 32 KiB writes cost 30 to 50 microseconds per message.
  Terminal traffic is small messages, so a model of interactive load
  should count messages.
- With all CPUs (edge `GOMAXPROCS` 5, CPUs shared with the load generator),
  plain: 0.70 to 1.08 CPU-s per GiB and 1.0 to 2.9 GiB/s
  (`cpu-plain-multi.jsonl`); TLS, 8 connections: 2.02 CPU-s per GiB,
  1,131 MiB/s (`cpu-tls-multi.jsonl`). More cores carry more.

**Where TLS ends.** Either a reverse proxy ends TLS and the edge serves
plain HTTP on `--proxy-listen` (the packaged unit expects nginx;
docs/edge.md:924-928, :962-995), or the edge ends TLS itself on `--listen`
with its own certificates (docs/edge.md:996-1011;
cmd/aether-edge/main.go:193-198). Behind nginx the edge's own cost is the
plain row and nginx adds its own TLS and copy cost, which was **not
measured**. The TLS rows are the `--listen` mode.

**Loopback.** These numbers leave out all NIC work. Treat the plain figure
as a floor: on a real NIC the CPU per GiB is higher and the per-core
throughput lower. By how much: **not established**.

## 4. Connection set-up, with the database in the loop

Command: `edgescale setup -n 3000 -conc 1,8,32 -runs 3` (tmpfs, one core)
and `-n 300` with `edge.db` on ext4. One set-up is: client dials
`/v1/connect/<server>` with its device token, the edge authenticates,
sends `open` to the server, the server dials its data socket, the edge
splices; then the client closes. Raw: `measure/out/setup-*.jsonl`.

What one set-up does to `edge.db` (from the code): `UseDevice` twice, each
an `UPDATE` of the device's last-used time
(internal/edge/relay/connect.go:140, :359; internal/edge/store/devices.go:242-243),
two access reads, and one `RecordReach` that changes nothing after the
first time (internal/edge/service/relay.go:43-48). So two committed writes
per connection.

| Case | Set-ups per s | Edge CPU per set-up, ms | Latency |
| --- | --- | --- | --- |
| tmpfs, one core, 1 at a time | 317 / 358 / 361; second pass 130 / 148 / 157 | 1.9; second pass 4.3 | p50 1.4 ms; second pass 3.2 ms |
| tmpfs, one core, 8 at once | 502 (median); second pass 318 / 322 / 397 | 1.8; second pass 2.2 / 2.7 / 2.8 | p50 9 to 13 ms, p99 52 to 152 ms |
| tmpfs, one core, 32 at once | 592 (median); second pass 348 / 418 / 472 | 1.65; second pass 2.1 / 2.3 / 2.8 | p99 141 to 394 ms |
| tmpfs, one core, 8 at once, 2,000 idle splices open | 529 | 1.8 | no visible cost from the open connections |
| tmpfs, one core, TLS in the edge, 8 at once | 251; second pass 154 / 161 / 224 | 3.6; second pass 4.0 / 5.5 / 5.7 | p50 25 to 36 ms |
| **ext4**, edge on 2 CPUs, 1 at a time | 22.7 / 27.9 / 28.7 (first pass 23.8) | 14.0 / 15.4 / 15.7 | p50 28 ms, p99 156 to 338 ms |
| **ext4**, 8 at once | 25.6 / 27.9 / 31.4 (first pass 26.5) | 19.5 / 23.5 / 25.0 | p50 61 ms, p90 0.8 s, p99 2.5 to 3.8 s |
| **ext4**, 32 at once | 21.7 / 29.3 / 30.2 (first pass about 20) | 20.6 / 21.3 / 29.5 | p50 0.2 to 0.4 s, p99 4.8 to 7.4 s; 6 to 19 of 300 fail |

- **On a real disk the set-up rate is the disk's, not the CPU's**: about
  25 per second here whatever the concurrency, which is two `fsync`s of
  10 to 20 ms each, one at a time. SQLite takes one writer at a time and
  commits were not grouped (section 5).
- Past that rate, set-ups queue on the write lock. At 32 at once some
  waited out the 5 s `busy_timeout`
  (internal/edge/store/edgestore.go:99-100) and failed with HTTP 500; the
  edge logged `edgestore: use device: database is locked (5) (SQLITE_BUSY)`
  69 times over both passes (`measure/out/setup-ext4.busy-count.txt`,
  counted from the edge children's logs, which are not kept).
- Edge CPU per set-up was 14 to 30 ms on ext4 against 1.7 to 2.8 ms on
  tmpfs, for the same work. A CPU profile of the ext4 case
  (`measure/out/setup-ext4-profiled.pprof-cum.txt`) shows 17 % in SQLite
  parsing statements (`prepareV2`; statements are prepared on every call),
  16 % in the Go scheduler and 15 % in system calls. Why the same work
  costs more CPU when each request sleeps on the disk: **not established**
  (inference: cold caches and scheduler wake-ups on a shared, stolen-from
  machine).

## 5. The database

### Which events write

From the code; 01-edge-as-built.md has the full table.

| Event | Writes to `edge.db` | Evidence |
| --- | --- | --- |
| Server enrolls (every reconnect) | 1 read (`ServerBlocked`), 1 `UPDATE servers` (`EnrollServer`), 1 read (`PendingDeletions`); then, for a claimed server with an owner, the real agent's owner report and directory push make 2 more transactions: `TransferOwner` and `ReplaceDirectory` (at most once per 5 s per server) | internal/edge/service/access.go:142-149; internal/edge/store/servers.go:68-82, :159-181, :218-256; relay/control.go:417, :475-486, :565-576, :682-701; agent/session.go:373, :386, :411-427, :603-617 |
| Client connects | 2 `UPDATE devices` (`UseDevice`), reads, `RecordReach` (a row only the first time) | relay/connect.go:140, :359; store/devices.go:242; service/relay.go:43-48 |
| Signed-in page | 1 `UPDATE` (`UseSession`) | internal/edge/service/web.go:146 |
| Browser sign-in | `SignIn` + `CreateSession`; `SignIn` includes a scan of all accounts | internal/edge/store/accounts.go:34-38 |
| Ping, pong, relayed bytes | none | - |

The enrollment `UPDATE` sets name, access policy and, only while the edge
records origins, the origin, build and time
(store/servers.go:81-83; service/access.go:200-205). The edge records
origins only with a retiring or retired pair configured
(cmd/aether-edge/main.go:143; service/service.go:315, :353). Without it,
`EnrollServer` writes the values the row already has and SQLite commits
nothing: **measured** in the Verification section, 0 WAL frames for 100
calls, against 1.21 frames per call with origin recording. But that is
not the whole reconnect. The real agent, after every `ready`, reports its
owner again and pushes its directory (agent/session.go:373, :386,
:426, :613-614), and the edge stores both: `TransferOwner` committed 1 WAL
frame per call even with the same owner and `ReplaceDirectory` 3 to 4
frames (Verification). So a real reconnect of a claimed server with an
owner is 1 statement and 2 transactions, **2 committed `fsync`ed writes
without origin recording and 3 with it**. The harness's fake server sends
neither message, so sections 6 and 7 leave both transactions out. Whether
the hosted edge records origins now: **not established** here.

### Cost of the hot writes

Command: `edgescale db -rows 10000 -ops 1000 -runs 3 -sustain 10s` (first
pass) and `-rows 2000 -ops 500 -sustain 5s` (second), `edge.db` on ext4,
opened with the store's own `Open`. Pragmas read back from that handle:
`journal_mode=wal`, `synchronous=2` (FULL), `busy_timeout=5000`,
`page_size=4096`, `wal_autocheckpoint=1000`. Raw: `measure/out/db.jsonl`,
`db-quiet.jsonl`.

| Operation, one caller | ms per call (mean) | Calls per s | p50 / p99, ms |
| --- | --- | --- | --- |
| `fsync` of this disk alone | 10.2; second pass 19.6 | - | 8.4 / 34; 10.9 / 137 |
| `UseDevice` (write) | 16.6 / 20.6 / 20.9; second pass 12.4 / 14.4 / 14.6 | 48 to 81 | 10 to 14 / 42 to 209 |
| `EnrollServer`, row changes (write) | 12.9 / 19.1 / 25.0; second pass 11.6 / 12.8 / 14.0 | 40 to 86 | 9 to 13 / 40 to 284 |
| `UseSession` (write) | 23.0 / 35.5 / 46.8; second pass 13.7 / 15.0 / 15.6 | 21 to 73 | 11 to 16 / 55 to 425 |
| `SignIn`, existing account, 10,000 accounts (write) | 19.5 / 22.9 / 24.8 | 40 to 51 | 15 to 16 / 136 to 165 |
| `ReplaceDirectory`, 5 members (write) | 13.6 / 14.3 / 14.6 | 69 to 79 | 9.3 to 10.6 / 44 to 113 |
| `ServerAccess` (read) | 0.16 at 10,000 rows; 0.08 at 2,000 | 5,550 to 13,660 | 0.05 to 0.09 / 0.4 to 3.2 |
| `AccountAccess` (read) | 0.41 at 10,000 rows; 0.24 at 2,000 | 2,280 to 4,520 | 0.14 to 0.20 / 2.3 to 4.0 |
| `ServerBlocked` (read) | 0.007 to 0.034 | 30,000 to 140,000 | 0.006 to 0.011 |
| `RecordReach`, pair exists (no change) | 0.010 to 0.026 | 39,000 to 100,000 | 0.007 to 0.013 |

- **Every write that changes a row costs one `fsync`**: about 10 ms p50
  here. Writes per second on this disk: 45 to 85.
- **Eight callers do not go faster than one**: `UseDevice` 55 to 82 writes
  per second, `EnrollServer` 28 to 85, and in the first pass 3 to 6 calls
  per 10 s run failed with `SQLITE_BUSY`. Commits are not grouped; the
  write rate of the whole edge is one `fsync` at a time.
- A smoke run on the quiet machine (300 rows) gave 7.2 to 7.9 ms per write
  against a 7.17 ms `fsync`: the write itself is almost all `fsync`. (That
  run's output was not kept; the kept runs show the same ratio.)

### Sign-in scans the accounts table

`SignIn` runs `UPDATE accounts SET login = '' WHERE provider = ? AND
lower(login) = lower(?) AND subject <> ?` (store/accounts.go:35-37); no
index covers `lower(login)` (store/edgestore.go:157-168 has only
`UNIQUE (public_id)` and `UNIQUE (provider, subject)`). SQLite's plan is
`SEARCH accounts USING INDEX sqlite_autoindex_accounts_2 (provider=?)`,
or `SCAN accounts` after `ANALYZE` (`measure/plan.py`,
`measure/out/verify/signin-plan.txt`; Python's SQLite 3.45.1, not the
edge's build): every account has provider `github`, so either plan visits
every row. It runs inside `SignIn`'s transaction, which `_txlock=immediate`
(store/edgestore.go:100) begins with the write lock. It runs once per
completed browser GitHub sign-in (`startSession`,
service/oauth.go:187, the only caller), not on device-token use. Command: `edgescale signin -accounts
1000,10000,100000,1000000 -data-root /dev/shm` (tmpfs, so no `fsync`). Raw:
`measure/out/signin.jsonl`.

| Accounts in `edge.db` | ms per `SignIn` of an existing account (mean, 3 runs) | p50, ms |
| --- | --- | --- |
| 1,000 | 1.1 / 1.5 / 1.9 | 0.6 to 1.3 |
| 10,000 | 4.7 / 9.3 / 11.3 | 3.8 to 4.3 |
| 100,000 | 59 / 59 / 75 | 48 to 52 |
| 1,000,000 | 558 / 569 / 629 | 512 to 543 |

About 0.55 microseconds per account per sign-in, and it runs inside the
write transaction, so every other write waits behind it. At 1,000,000
accounts the edge can do fewer than 2 sign-ins per second and no other
write meanwhile.

### Bytes per row

10,000 rows of each kind inserted with the store's own methods, then
`PRAGMA wal_checkpoint(TRUNCATE)`; "file" is the growth of `edge.db`
divided by the rows, "dbstat" is SQLite's own count per table and index.
Raw: `rows` and `total` records in `measure/out/db.jsonl`.

| Row | Bytes of file per row | Of which (dbstat) |
| --- | --- | --- |
| Account | 184 | table 113.5, two indexes 45.5 + 25.0 |
| Claimed server | 185 | table 136.8, indexes 36.9 + 11.5 |
| Device (token) | 369 | table 228.6, indexes 82.3 + 46.3 + 11.5 |
| Browser session | 277 | table 132.3, indexes 81.5 + 45.1 + 18.0 |
| `account_reach` pair | 53 | table 53.2 |
| Member directory of 5 entries, per server | 645 | entries 331.8, two indexes 188.4 + 124.9 |

The whole file with 10,000 accounts, servers, devices, sessions and reach
pairs plus 2,000 directories was 12.1 MB. One person with one account, one
device, one server, one session and one reach pair is about 1.07 KB; a
million such people is about 1.1 GB (extrapolated).

### Backup

`edgestore.Backup` (internal/edge/store/backup.go:156), which
`aether-edge backup` calls, on the 12.1 MB file while a second goroutine
kept writing: 0.47 / 0.54 / 0.64 s. The writer's p50 was 12.0 to 13.5 ms
during the backup and 11.9 ms before it: **the backup did not block
writes**. At this rate (19 to 26 MB/s on this disk) 1 GB would take 38 to
53 s: extrapolated, not measured.

## 6. Reconnect storm after an edge restart

Command: `edgescale storm -procs 2 -cpus 6,7 -n N -mode kill|drain`
(measure/storms.sh, storms2.sh). N fake servers enroll (ramped, not
measured), stay up 62 s so the agent's backoff is at its start, then the
edge is stopped (`kill`: SIGKILL, no warning; `drain`: SIGTERM, the edge
sends `drain` and servers wait 3 to 8 s, internal/edge/relay/relay.go:152-153),
stays down 2 s and starts again on the same port. Servers redial with the
agent's backoff: 1 s plus a random part that doubles up to 60 s
(internal/edge/proto/limits.go:56-57; internal/edge/agent/agent.go:208), and
give up a handshake after 10 s (agent/agent.go:74). The edge child has CPUs
6 and 7 to itself (`GOMAXPROCS=2`). Time is from the moment the new edge
listens. A run stops after 3 minutes. Raw: `measure/out/storm-*.jsonl`,
`storm-summary.txt`, `*.logsummary.txt`.

| `edge.db` on | Servers | Mode | Result per run: seconds until all are back | Edge CPU-s | Peak RSS, MiB |
| --- | --- | --- | --- | --- | --- |
| tmpfs | 1,000 | kill | 4.7, 6.4, 8.1 | 4.0 to 7.0 | 71 to 92 |
| tmpfs | 2,000 | kill | 32, 54, 116 | 33 to 114 | 397 to 683 |
| tmpfs | 3,000 | kill | 24, 170, **not back: 1,217 of 3,000 after 3 min** | 27, 181, 193 | 434, 1,111, 1,587 |
| tmpfs | 3,000 | drain | **not back: 1,019 of 3,000 after 3 min** | 190 | 1,900 |
| tmpfs | 5,000 | kill | **not back: 1,242 of 5,000 after 3 min** | 214 | 2,374 |
| tmpfs, edge records origins | 3,000 | kill | **not back: 336 of 3,000 after 3 min** | 181 | 2,143 |
| ext4 | 300 | kill | 3.8, 4.7 | 2.6 to 4.6 | 33 to 66 |
| ext4 | 1,000 | kill | 5.7, 7.3 | 6.2 to 8.2 | 170 to 192 |
| ext4 | 1,000 | drain | 5.3, 7.7 | 5.6 to 8.6 | 67 to 131 |
| ext4, edge records origins | 300 | kill | 11.4, 12.6 | 4.3 to 7.1 | 68 to 76 |
| ext4, edge records origins | 1,000 | kill | 45.8 (1 run) | 31 | 223 |

The first attempt, in the batches, had no time limit and was killed by
hand: 10,000 servers on tmpfs with the edge on 5 shared CPUs enrolled 988
and refused 89,664 handshakes in about 6 minutes, and the edge reached
4.3 GB of RSS, 45,779 file descriptors and 2,057 threads; 3,000 servers on
ext4 came back the first time in about 3.5 minutes and after a drain
restart only 460 were back after 4 minutes
(`measure/out/storm-*.batch.logsummary.txt`; the RSS, descriptor and thread
counts were read from `/proc` by hand and are not in a kept file).

**The edge does not recover from a restart once enough servers come back
at once. With the fake servers above, which leave out the real agent's
owner report and directory push, the edge on 2 CPUs recovered every time
at 1,000 and 2,000 servers and failed 2 of 5 kill restarts at 3,000. With
those two messages added (Verification), 1,000 servers recovered in 11 to
26 s on tmpfs and 100 to 106 s on this disk, and 2,000 did not recover in
3 runs out of 3.** It is not only the disk: it happens on tmpfs. The disk
makes it worse. In a run that does
not recover, the first minute enrolls about 1,000 servers and every later
minute a few dozen at most, while the edge keeps more than one CPU busy
and grows by gigabytes (`enrolled at each minute` in `storm-summary.txt`;
per-minute counts in the `logsummary` files).

What the edge was doing, from the goroutine dump at the end of the
5,000-server run (`measure/out/storm-tmpfs-kill-5000.logsummary.txt`):
13,533 goroutines, 10,500 of them in `relay.(*Relay).enroll` →
`service.ServerConnected` → the store, and of those 9,516 waiting on a
mutex inside SQLite (`_pthreadMutexEnter`) and 10,027 in SQLite's
shared-memory lock (`_unixShmLock`). The refusals it logged were
`edgestore: read block of server: context deadline exceeded` (12,387) and
`edgestore: enroll server: context deadline exceeded` (4,929): the 10 s
handshake deadline (internal/edge/relay/relay.go:128; control.go:164).

Inference from that dump and the code: there were twice as many goroutines
in `enroll` as servers, so a handshake that has timed out may still be
held inside SQLite when its server dials again, and each retry adds
another. Whether the driver's context cancellation ends SQLite's
busy-wait early, or it waits out the 5 s `busy_timeout`, is **not
established**. The verifier's dump of a failed 3,000-server run
(`measure/out/verify/v-storm-tmpfs-kill-3000-b.logsummary.txt`) had 2,327
goroutines in `enroll`, 2,266 of them in `sqlite3BtreeBeginTrans` under
`EnrollServer`: waiting for the one write lock, which that autocommit
`UPDATE` takes even when it changes nothing.
The store opens its database with `sql.Open` and sets no connection limit
(internal/edge/store/edgestore.go:101; no `SetMaxOpenConns` under
`internal/edge`), so every waiting handshake holds its own SQLite
connection: 23,396 file descriptors for 5,000 servers. The agent's backoff
tops out at 60 s, which is not long enough for the pile to clear. The
exact lock they contend on, and a fix, were **not established**; nothing
was changed.

**CPU burned.** A restart of 1,000 servers that recovers cost 4.0 to 8.6
CPU-seconds, counted from the new edge's start (4 to 9 ms per server; 9 to
15 ms per server at 300; against 0.5 to 1.3 ms for an enrollment in
section 7's steady runs). One that does not recover burned 181 to 214
CPU-seconds in 3 minutes and was still going.

**Computed, not measured.** At the enrollment rates of section 7, if
nothing piled up, 10,000 servers would be back in 5 to 14 s on one core
with no disk write (10,000 / 740 to 1,830 per s), and in about 2 to 7
minutes when every enrollment is a disk write (10,000 / 23 to 85 per s),
which is longer than the 10 s handshake deadline and so cannot go
smoothly. A real reconnect adds 2 committed transactions (section 5), so
on this disk 10,000 servers need at least 20,000 `fsync`ed writes, about
4 to 7 minutes at 45 to 85 writes per second, even with no pile-up. The
measured storms show the smooth case does not hold past about 1,000
servers here.

## 7. Enrollment rate

Command: `edgescale enroll -n 5000 -conc 256 -runs 3` (256 handshakes in
flight; the challenge, signed hello, ready exchange with the store in the
loop). Raw: `measure/out/enroll-*.jsonl`.

| Case | Enrollments per s | Edge CPU per enrollment, ms |
| --- | --- | --- |
| tmpfs, one core, plain | 1,166 / 1,463 / 1,826; second pass 740 / 888 / 1,290 | 0.53 / 0.65 / 0.84; second pass 0.73 / 1.04 / 1.30 |
| tmpfs, one core, TLS in the edge | 610 / 831 / 841; second pass 500 / 501 / 510 | 1.11 / 1.15 / 1.57; second pass 1.83 / 1.84 / 1.86 |
| ext4, 2 CPUs, 1,000 servers, edge does not record origins | 473 / 654 / 821; second pass 217 / 295 / 385 | 1.4 to 10.7 |
| ext4, 2 CPUs, 300 servers, 16 in flight, **edge records origins** | 22.7 (1 run; the second failed with `SQLITE_BUSY`) | 40.8 |
| tmpfs, 2 CPUs, 5,000 servers, **edge records origins** | 265 (1 run; in the second a handshake passed its 10 s deadline) | 4.5 |

When the edge records origins every enrollment is a disk write and the
rate is the disk's. These runs leave out the owner report and directory
push a real agent sends after `ready` (section 5); with them, every real
reconnect is at least 2 disk writes, recording or not.

## 8. Regional relay

Command: `edgescale relay -conns 1000 -runs 3` (memory) and `-procs 1 -cpus
0 -cpuconns 1,8,64 -gib 8` (CPU). The relay is `internal/edge/regional`
alone, with passes the harness signs as the edge would; it has no database.
Raw: `measure/out/regional-*.jsonl`.

| Regional relay | Value |
| --- | --- |
| RSS per connection, idle | 77.1 / 77.9 / 82.6 KB (after GC 80.9 / 81.7 / 82.8) |
| RSS per connection, streaming flat out | 206 / 219 / 221 KB |
| Heap after GC per connection | 99.7 KB idle |
| Goroutines per connection | 3 |
| CPU-s per GiB, plain, one core, 1 / 8 / 64 connections | 1.74 / 1.02 / 1.09 (medians); second pass, 8 connections: 1.52 / 1.52 / 1.60 |
| MiB/s on one core, plain | 517 / 934 / 900 (medians); second pass 570 to 602 |
| CPU-s per GiB, TLS in the relay, 8 connections | 2.11 / 2.35 / 2.41; 413 to 469 MiB/s |

A regional relay costs the same per connection and per byte as the edge's
own splice, within the spread. Its copy uses the same 32 KiB buffers
(internal/edge/regional/regional.go:44, :338).

## Numbers for the model

Confidence: **measured** = run here, raw output kept; **extrapolated** =
computed from a measured number; **not established** = no number.
Every CPU and rate number is from a shared virtual machine with 12 % to
42 % steal, on loopback.

| Name | Value | Unit | How measured | Confidence |
| --- | --- | --- | --- | --- |
| Edge RSS with no servers | 17.4 | MiB | `idle`, `/proc/self/status` | measured |
| Edge RSS per idle enrolled server | 47 to 49 (5,000 to 40,000 servers); 62 at 1,000 | KB | `idle`, `real`; RSS at N minus RSS at 0, over N | measured |
| Go heap per idle server, after GC | 16.9 | KB | `idle`, `runtime.MemStats.HeapAlloc` | measured |
| Goroutines per idle server | 2 | count | `idle` | measured |
| File descriptors per idle server at the edge | 1 | count | `idle` | measured |
| Kernel memory per idle server at the edge | 4.4 | KB | `Slab` delta over sockets, `idle-alone` | estimate |
| Edge RSS at 100,000 idle servers | 4.7 GB (4.4 GiB) | - | 47.2 KB × 100,000 + base | extrapolated |
| Edge RSS per open spliced connection, idle | 94 to 96 | KB | `splice` | measured |
| Edge RSS per spliced connection, streaming flat out | 118 to 238 | KB | `splice` | measured |
| Goroutines / descriptors per spliced connection | 3 / 2 | count | `splice` | measured |
| Kernel memory per spliced connection at the edge, idle | 9 | KB | `Slab` delta, `splice-alone` | estimate |
| Kernel memory per spliced connection at the edge, streaming flat out | 230 to 240 | KB | `sockstat` TCP `mem` delta, halved | estimate, worst case |
| CPU to relay 1 GiB, plain, 32 KiB writes, 8 or more connections | 0.9 to 2.0 | CPU-s/GiB | `cpu`, one core | measured (loopback floor) |
| CPU to relay 1 GiB, plain, 1 KiB writes | 8.5 to 14 | CPU-s/GiB | `cpu`, one core | measured (loopback floor) |
| CPU per relayed message, small messages | 9 to 13 | microseconds | from the 1 KiB row | extrapolated |
| One core, plain throughput, 32 KiB writes | 500 to 1,000 | MiB/s | `cpu` | measured (loopback ceiling) |
| CPU to relay 1 GiB with TLS in the edge (`--listen` mode) | 1.7 to 3.1 | CPU-s/GiB | `cpu -tls` | measured (loopback floor) |
| One core, TLS in the edge | 300 to 560 | MiB/s | `cpu -tls` | measured (loopback ceiling) |
| CPU per GiB on a real NIC; nginx TLS cost in proxy mode | - | - | - | not established |
| CPU per connection set-up, no disk wait | 1.65 to 4.3 (3.6 to 5.7 with TLS in the edge) | ms | `setup`, tmpfs, one core | measured |
| Set-ups per second on one core, no disk wait | 130 to 590 (150 to 250 with TLS) | per s | `setup`, tmpfs | measured |
| Set-ups per second with `edge.db` on this disk | 20 to 31, at any concurrency | per s | `setup`, ext4 | measured (disk-bound: 2 `fsync`s each) |
| Set-up latency on this disk at 8 in flight | p50 61 ms, p99 2.5 to 3.8 s | - | `setup`, ext4 | measured |
| Database writes per connection set-up | 2 | writes | code, relay/connect.go:140, :359 | from code |
| Database writes per reconnect of a claimed server with an owner (real agent) | 1 statement + 2 transactions; committed to disk: 2 without origin recording, 3 with | writes | code (section 5) and `writes` WAL frame counts (Verification) | from code; disk part measured per call |
| One committed write on this disk | 10 p50, 12 to 21 mean | ms | `db` | measured (this disk's `fsync`) |
| Writes per second, whole edge, this disk | 45 to 85, the same with 1 or 8 callers | per s | `db` | measured |
| Writes per second on a production disk | 1 / (`fsync` time of that disk) | per s | - | extrapolated; the disk's `fsync` is not established |
| `SignIn` cost per existing account in the table | 0.55 | microseconds per account per sign-in | `signin`, 1,000 to 1,000,000 accounts | measured |
| Bytes of `edge.db` per account / server / device / session / reach pair | 184 / 185 / 369 / 277 / 53 | bytes | `db`, 10,000 rows each | measured |
| Bytes of `edge.db` per server's directory of 5 members | 645 | bytes | `db` | measured |
| `edge.db` per person (one of each row) | 1.07 | KB | sum of the rows | extrapolated |
| Backup of a 12.1 MB `edge.db` | 0.47 to 0.64 | s | `db`, `edgestore.Backup` | measured |
| Backup blocks writes | no (writer p50 12.0 to 13.5 ms during, 11.9 ms before) | - | `db` | measured |
| Backup of a 1 GB `edge.db` | 38 to 53 | s | 19 to 26 MB/s | extrapolated |
| Enrollments per second per core, no disk write | 740 to 1,830 (500 to 840 with TLS in the edge) | per s | `enroll`, tmpfs | measured |
| CPU per enrollment, steady | 0.5 to 1.3 (1.1 to 1.9 with TLS) | ms | `enroll`, tmpfs | measured |
| Enrollments per second when every enrollment writes (edge records origins), this disk | 23 | per s | `enroll -record`, ext4, 1 run | measured, one run |
| Restart, 1,000 servers, 2 CPUs, fake servers without owner report and directory: all back in | 3.4 to 8.1 | s | `storm`, 10 runs (7 first pass, 3 verifier), tmpfs and ext4 | measured |
| Restart, 2,000 servers, 2 CPUs, no disk, same fake servers: all back in | 7.7 to 116 | s | `storm`, 5 runs (3 + 2 verifier) | measured |
| Restart, 3,000 servers, 2 CPUs, no disk, same fake servers | 24, 124 or 170 s, or not back after 3 min (2 of 5 kill runs did not recover; the 1 drain run did not either) | - | `storm`, 6 runs (4 + 2 verifier) | measured |
| Restart, 5,000 servers, 2 CPUs, no disk, same fake servers | not back: 1,242 enrolled after 3 min, edge at 2.3 GiB and growing | - | `storm`, 1 run | measured |
| Restart, 1,000 servers, edge records origins, this disk | 46 | s | `storm -record`, 1 run | measured, one run |
| Restart, 1,000 servers, 2 CPUs, servers send the real agent's owner report and directory | 11 and 26 (tmpfs); 100 and 106, p90 61 to 62 (this disk) | s | `storm -agent-msgs`, 4 runs (Verification) | measured |
| Restart, 2,000 servers, 2 CPUs, servers send the real agent's owner report and directory | not back after 3 min in 3 of 3 runs (tmpfs: 1,952 and 1,839 back, p90 160 and 177 s; this disk: 709 back) | - | `storm -agent-msgs`, 3 runs (Verification) | measured |
| CPU per server for a restart that recovers | 4 to 9 at 1,000 servers; 9 to 15 at 300 | ms | `storm`, edge CPU from its start | measured |
| Largest fleet that recovers from a restart on a production host | - | - | - | not established (here, 2 CPUs, real agent messages: 1,000 recovers, 2,000 does not) |
| Steady CPU per idle server (pings) | - | - | - | not established |
| Regional relay RSS per connection, idle / streaming | 77 to 83 / 206 to 221 | KB | `relay` | measured |
| Regional relay CPU per GiB, plain, 8 or more connections | 0.96 to 1.6 | CPU-s/GiB | `relay`, one core | measured (loopback floor) |
| Regional relay CPU per GiB, TLS in the relay | 2.1 to 2.4 | CPU-s/GiB | `relay -tls` | measured (loopback floor) |

## Verification

By a second reader who did not write this file or the harness, on
2026-12-03, same machine (`nproc` 8; load average 2 to 17 during the
runs; other collectors shared it). Scripts:
`measure/verify-quick.sh`, `verify-storms.sh`, `verify-storms2.sh`,
`verify-spot.sh`, `verify-logcounts.sh`, `fsync.py`, `plan.py`; the
`writes` command (`measure/verify.go`) and the `-agent-msgs` storm flag
(`measure/fake.go`, `storm.go`) were added for this. Binary:
`/tmp/edgescale-verify/edgescale`. Raw output: `measure/out/verify/`.

### The harness

- Backoff: `runServer` (measure/fake.go) is `Run` of
  internal/edge/agent/agent.go:192-223 line for line: `wait = min +
  rand.N(backoff)`, drain hint only lengthens it, backoff doubles to
  max - min, resets after a session of 60 s or more. Handshake deadline
  10 s on both sides (agent.go:74; relay.go:128). Since the servers had
  been up 62 s, all redial within 1 to 2 s of the stop, as real agents
  that had been up for a minute or more would.
- CPU: the edge child runs under `taskset -c 6,7` with `GOMAXPROCS=2`,
  the load generator under `taskset -c 1-5` (storms.sh). In the verifier
  runs the generator used at most about 1.3 of its 5 CPUs on average
  (`driver_cpu_seconds` in the `v-storm-*.jsonl` records, over the whole
  process life). The edge in a run that did not recover used 1.06 to
  1.07 CPU-s per second of its 2 (191 to 194 CPU-s in 180 s).
  **Inference:** the edge is held by lock contention, not by CPU count;
  whether more cores would help is **not established**.
- Database: the edge child opens `edge.db` with the store's own `Open`
  (DSN at internal/edge/store/edgestore.go:99-100: `busy_timeout(5000)`,
  WAL, `_txlock=immediate`, no `synchronous` pragma, so SQLite's default
  FULL; no `SetMaxOpenConns` anywhere under internal/edge). Storm runs
  marked tmpfs put it on `/dev/shm`.
- **What the harness left out.** After `ready` a real agent reports its
  owner (`reconcileOwner`, agent/session.go:373, :426) and pushes its
  directory (`pushDirectory`, session.go:386, :603-617; `sent` starts nil
  each session, so it always sends once). The edge stores the first with
  `TransferOwner` in the control reader (relay/control.go:475-476,
  :565-568, :581-584) and the second with `ReplaceDirectory`
  (control.go:473, :682-701; at most once per 5 s per server). A directory
  that fails to store within 10 s **closes the control channel**
  (control.go:693-695), so the server reconnects again. The fake server
  sent neither until `-agent-msgs`, which sends `OwnerTransferred` with
  the owner and a `Directory` of one member entry, the owner. The bias of
  the first-pass storms is therefore **optimistic**.

### Writes of one re-enrollment, measured

`edgescale writes -n 100` (`measure/out/verify/verify-writes.jsonl`): 100
seeded claimed servers, one call each, WAL truncated before each phase
and its frames counted after.

| Store call | WAL frames per call | ms per call, ext4 (`/tmp`) | ms per call, tmpfs |
| --- | --- | --- | --- |
| `ServerBlocked` (read) | 0 | 0.07 | 0.03 |
| `EnrollServer`, same values, no origin recording | 0 | 0.04 | 0.02 |
| `EnrollServer`, origin recording | 1.21 | 15.5 (p50 10.1) | 0.13 |
| `PendingDeletions` (read) | 0 | 0.05 | 0.06 |
| `TransferOwner`, same owner | 1 | 13.1 (p50 10.9) | 0.27 |
| `ReplaceDirectory`, 1 entry, first | 3.03 | 20.6 (p50 10.9) | 0.23 |
| `ReplaceDirectory`, same entry again | 4.12 | 26.6 (p50 14.5) | 0.44 |

Both earlier readings were part right. "No disk write without origin
recording" holds for the `EnrollServer` statement alone. "3 writes per
re-enrollment" (03-growth-model.md, from 01-edge-as-built.md) holds as a
count of statements and transactions: 1 statement + 2 transactions, of
which **2 commit to disk without origin recording and 3 with it**.

### fsync of this disk

`python3 -I measure/fsync.py /tmp /dev/shm`, 300 fsyncs of a 4 KiB
write, twice (`measure/out/verify/fsync.jsonl`): `/tmp` mean 12.4 and
13.6 ms, p50 9.4 ms, p99 59 ms; `/dev/shm` mean 0.01 ms or less. This
matches the file's 7 to 20 ms. Whether it is representative of a
production disk is **not established**: a local NVMe with a volatile
cache or a cloud block volume can differ by 10x either way, and no such
disk was measured.

### Restart storms rerun

Edge on CPUs 6-7, `GOMAXPROCS` 2, limit 3 minutes, one restart per
invocation (`measure/out/verify/storm-summary.txt`,
`storm-logcounts.txt`, `*.logsummary.txt`).

| Servers | `edge.db` | Fake server | First pass: all back in, s | Verifier: all back in, s (p90) |
| --- | --- | --- | --- | --- |
| 1,000 | tmpfs | as built | 4.7, 6.4, 8.1 | 5.6 (2.8), 3.4 (3.3) |
| 1,000 | ext4 | as built | 5.7, 7.3 | 7.9 (3.5) |
| 2,000 | tmpfs | as built | 32, 54, 116 | 22.3 (15.6), 7.7 (7.0) |
| 3,000 | tmpfs | as built | 24, 170, not back (1,217) | 124 (82.7), not back (1,061 after 3 min) |
| 1,000 | tmpfs | `-agent-msgs` | - | 11.0 (10.0), 26.3 (19.4) |
| 1,000 | ext4 | `-agent-msgs` | - | 106 (61.8), 100 (60.7) |
| 2,000 | tmpfs | `-agent-msgs` | - | not back: 1,952 and 1,839 after 3 min (p90 160, 177) |
| 2,000 | ext4 | `-agent-msgs` | - | not back: 709 after 3 min; the first enrollment at 40 a second already took 208 s |

With `-agent-msgs` the edge logs showed the feedback loop: on ext4 at
1,000 servers, 775 to 809 "directory not stored; closing the control
channel", 894 to 919 owner reports not recorded, 1,711 to 2,164
enrollments refused with `SQLITE_BUSY`; at 2,000 on tmpfs, 670 to 1,051
channel closes and 8,076 to 23,699 enrollment deadlines. The as-built
runs had none of the first three.

The rerun of the as-built storm agrees with the first pass in kind and is
noisy in degree: 2,000 servers came back in 8 to 22 s against 32 to 116 s,
and 3,000 again recovered once and failed once.

### Claim A, the honest statement

- **Proven to recover here** (2 CPUs, loopback): 1,000 servers, in 10 of
  10 as-built runs (3.4 to 8.1 s) and 4 of 4 runs with the real agent's
  messages (11 to 26 s on tmpfs, 100 to 106 s on this disk).
- **Proven not to recover within 3 minutes here:** 2,000 servers with the
  real agent's messages (3 of 3 runs, tmpfs and ext4); 3,000 as built in
  3 of 6 runs (2 kill, 1 drain); 5,000 as built (1 run).
- **Depends on the disk:** how slowly it recovers. With the real
  messages, 1,000 servers took 11 to 26 s on tmpfs and 100 to 106 s on
  this disk; each real reconnect is 2 `fsync`ed commits at about 10 ms.
- **Does not depend on the disk alone:** the collapse; it happens on
  tmpfs, with the edge waiting on SQLite's write lock (dump above).
- **Depends on CPU count:** not established; the failing edge used about
  1 of its 2 CPUs.
- **Inference:** the "two handshakes per server stuck inside SQLite"
  reading of the 5,000-server dump, and the mechanism that a timed-out
  handshake stays queued: the code sets no connection cap and a 5 s
  busy timeout; whether a cancelled statement leaves SQLite's busy wait
  before 5 s is not established.

The words that may be repeated: "On 2 CPUs on loopback, an edge restart
with servers that behave like the real agent recovered at 1,000 servers
(11 to 26 s on tmpfs, 100 to 106 s on a disk with 10 ms fsync) and did
not recover within 3 minutes at 2,000 (3 runs of 3). It is lock
contention in SQLite, not only the disk."

**The updater's rule.** scripts/edge-update.sh:89-90: tolerance `10%`
(rounded up, :528-530), wait `120` s; :360-373: after the edge serves the
right fingerprint, it polls `claimed_servers` every 5 s and reverts if
fewer than servers minus tolerance are back by the deadline. So a release
needs 90 % of claimed servers back within 120 s. On this machine that
fails for a good release: at 2,000 servers with the real messages (p90
160 and 177 s, and 709 of 2,000 back on ext4), and at 3,000 as built in
4 of 6 runs (p90 138 s in one that recovered, plus 3 that did not). At
1,000 servers it passes (p90 at most 62 s). A rollback restarts the edge
again, so it starts a second storm: inference from the script, not run.

### Claim B

Stands, with its scope stated. Query and plan in section 5 above. Rerun
at 100,000 accounts on tmpfs (`measure/out/verify/signin.jsonl`): 68.3
and 59.5 ms per sign-in, p50 52.8 and 49.2 ms, against 59 / 59 / 75 ms in
the first pass: 0.59 to 0.68 microseconds per account, inside the write
lock, once per completed browser GitHub sign-in (not per device-token
use). The 0.55 figure is the slope from 100,000 to 1,000,000 accounts
((569 - 59) / 900,000 = 0.57); it may be repeated as "about 0.6
microseconds per account per browser sign-in, holding the write lock".

### Spot checks

| Claim | First pass | Verifier | Raw |
| --- | --- | --- | --- |
| RSS per idle server, 5,000 servers | 48.6 KB | 50.0 KB (50.4 after GC); 2 goroutines, 1.018 fds, heap after GC 17.0 KB | `v-idle-5000.jsonl` |
| Plain, 32 KiB writes, 8 connections, one core | 0.95 to 1.68 CPU-s per GiB | 2.02 (0.98 user + 1.04 system), 493 MiB/s, load average 6.6 to 11 | `v-cpu-plain-1core.jsonl` |
| Set-up rate on ext4 is the disk's | 20 to 31 a second at 1, 8 and 32 in flight | Follows: each set-up is 2 `UseDevice` updates of `last_used_at` with a nanosecond time, so always a real commit (store/devices.go:242-264; relay/connect.go:140, :359); 2 x 12 to 20 ms per commit is 25 to 40 a second, the same at any concurrency, while tmpfs with the same harness did 130 to 590 | code, `fsync.jsonl`, section 4 |
| `SQLITE_BUSY` gives HTTP 500 | yes | Product path: `Authenticate` error, not a refusal, falls to `refusal`'s default, which logs `relay: connection failed` and answers 500 `internal error` (relay/connect.go:82-100, :140-157). The client sees "internal error", not the `SQLITE_BUSY` text | code |

### Claims changed

| Where | Old | New |
| --- | --- | --- |
| Section 0, real agents | backoff copied, not run | adds: the fake server left out the owner report and directory push |
| Section 2, streaming kernel memory | 435 MB, 460 MB; about 440 KB, about 220 KB at the edge | 435 MiB (456 MB), 460 MiB (483 MB); 456 to 483 KB, about 230 to 240 KB |
| Section 5, writes per enrollment | 1 `UPDATE`; "inference: no disk write without origin recording" | 1 statement + 2 transactions; 2 disk commits without origin recording, 3 with; measured |
| Section 5, sign-in | no index covers `lower(login)` | adds the plan, the write lock, and the one caller |
| Section 5, backup of 1 GB | 40 to 55 s | 38 to 53 s (1,000 / 26 to 1,000 / 19) |
| Section 6, headline | limit between 1,000 and 3,000 on 2 CPUs; "it is not the disk" | as-built 1,000 and 2,000 always recover, 3,000 fails 2 of 5; with real agent messages 1,000 recovers, 2,000 fails 3 of 3; "not only the disk" |
| Section 6, the dump | timed-out handshake "is still held" | "may still be held"; busy-wait exit not established; verifier's dump added |
| Section 6, computed | 2 to 7 minutes when every enrollment writes | adds: at least 2 writes per real reconnect, about 4 to 7 minutes for 10,000 on this disk |
| Model: RSS at 100,000 servers | 4.7 GiB | 4.7 GB (4.4 GiB): 47.2 KB x 100,000 = 4.72e9 bytes |
| Model: kernel memory streaming | 220 KB | 230 to 240 KB |
| Model: set-up CPU, no disk wait | 1.7 to 2.8 ms | 1.65 to 4.3 ms (the second pass at 1 in flight was 4.3); TLS 3.6 to 5.7 |
| Model: set-ups per second, no disk wait | 320 to 590 | 130 to 590 (second pass at 1 in flight: 130 to 157) |
| Model: writes per enrollment | 1, disk part inferred | per real reconnect: 1 statement + 2 transactions, 2 or 3 to disk |
| Model: plain CPU per GiB, 32 KiB | 0.9 to 1.7 | 0.9 to 2.0 |
| Model: restart rows | 1,000: 4.7 to 8.1 (7 runs); 2,000: 32 to 116; 3,000: "2 of 4 runs did not recover", drain counted among kill runs; 5,000: 2.4 GiB | 1,000: 3.4 to 8.1 (10 runs); 2,000: 7.7 to 116 (5 runs); 3,000: 2 of 5 kill runs and the 1 drain run failed; 5,000: 2.3 GiB (2,374 MiB); two new rows for real agent messages |
| Model: largest fleet that recovers | between 1,000 and 3,000 | here, with real agent messages: 1,000 yes, 2,000 no |

### Still unverified

- The steal figures (12 % to 42 %) in section 0, the TLS rows, the
  regional relay rows, splice memory, bytes per row and the backup: not
  rerun. Their arithmetic was checked where the inputs are in the text.
- A real agent binary and sshd in the storm: `-agent-msgs` copies the
  two messages, not the rest of a session (notices, heartbeats, regional
  measurements).
- A directory larger than one entry: up to 1,000 rows
  (01-edge-as-built.md); a bigger directory makes each `ReplaceDirectory`
  longer and the storm worse (inference).
- Drain restarts with real agent messages, more than 2 CPUs, a production
  disk, nginx in front: not run.
