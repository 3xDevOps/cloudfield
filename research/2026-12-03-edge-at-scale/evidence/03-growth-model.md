# 03. Growth and cost model

Read 2026-12-03 at commit `6f177c29b`. Sandbox: `nproc` = 8. Nothing here
was measured on the hosted edge or on anyone's server.

The model is in `research/2026-12-03-edge-at-scale/model/`:
`assumptions.json` (every input with its source and confidence), `model.py`
(Python 3, standard library), `README.md` (how to run it and change a
number). Every table inside a `model:` comment block is the model's own
output, pasted by `model/paste_output.py`; none is typed by hand.
`python3 model.py --check` runs 40 hand-computed cases.

**State of the inputs.** The capacity inputs come from
`evidence/02-measurements.md` ("Numbers for the model", as corrected by its
"Verification" section). Five inputs remain placeholders nobody measured;
rows that use them carry (P): edge memory per connector request and per
relay-carried connection, CPU per connector call and per idle control
connection, and the edge's restart time. Every traffic and population
input is an assumption.

**Writes of one re-enrollment, verified.** A real reconnect of a claimed
server with an owner is 1 statement and 2 transactions: 2 committed
(`fsync`ed) writes, 3 when the edge records origins. `EnrollServer` alone
writes the values the row already has and commits nothing; the agent then
reports its owner (`TransferOwner`, 1 WAL frame) and pushes its directory
(`ReplaceDirectory`, 3 to 4 frames), each its own transaction
(`02-measurements.md` section 5 and Verification, "Writes of one
re-enrollment, measured"). Whether the hosted edge records origins is not
established; the model's switch `edge_records_origins` is 0.

**Restart: computed and measured, side by side.** The model computes how
fast the edge enrolls from the writes above (supply) against when servers
dial again (demand), assuming nothing piles up. The verifier measured
restarts on 2 CPUs on loopback with servers that send what the real agent
sends: the edge recovered with 1,000 servers redialling (11 to 26 s on
tmpfs, 100 to 106 s on a disk with about 10 ms `fsync`) and did not
recover within 3 minutes with 2,000 (3 runs of 3). It is lock contention
in SQLite, not only the disk. Between 1,000 and 2,000 nothing was
measured, and whether more CPUs help is not established. Where the
computed rows and the measurement disagree, the measurement wins.

**The disk is an input.** Every committed write costs one `fsync`, one at
a time (`02-measurements.md` section 5). The sandbox disk's `fsync` is
about 10 ms (p50 8.4 to 10.9 ms; mean 10.2 to 19.6 ms under load; the
verifier's rerun p50 9.4 ms, mean 12.4 and 13.6 ms). A
production disk's is not established. Every threshold is shown at 10 ms and
at 1 ms.

## Summary

| Finding | Basis |
| --- | --- |
| Traffic per member decides cost and is the least known input. The scenarios give 59.1 MiB, 1.5 GiB and 49.8 GiB per member a month. `low` to `high` is every input at its light end against every input at its heavy end at once, a corner-to-corner bound, not a likely range | model, "The three scenarios side by side"; every traffic input is an assumption |
| Outbound transfer is the first cost that grows. Expected: past AWS's and Azure's free 100 GB at 11 servers, a 3 to 5 TB allowance at 331 to 592 servers, Hetzner's 20 TB in the EU at 2,204 | model, threshold table; prices in `model/sources-prices.md` |
| The provider is a 90x cost difference at 10,000 servers: 79.75 EUR at `hetzner_eu` against 7,287.42 USD at `aws_ec2` (expected, one host) | model, cost table |
| Under steady load the single SQLite writer is the first hardware-like limit, and its speed is the disk's. At a 10 ms `fsync` the steady peak load fills the writer at 11,204 servers expected (195 high); at 1 ms, 74,114 (1,356 high). CPU passes one core at 6,719 and memory the host at 11,767 | model; `02-measurements.md` sections 4 and 5 |
| A restart breaks long before steady load does. On 2 CPUs the edge recovered with 1,000 servers redialling and did not recover within 3 minutes with 2,000, on tmpfs as on disk: 1,250 to 2,500 servers claimed, expected, before the writer, CPU or memory fill. The updater's 90%-in-120-s check passed at 1,000 and failed at 2,000, so past that a good release is rolled back. Computed at 2 committed writes per reconnect, the 10 ms disk enrolls 47.6 a second and writing every reconnect passes the 10 s deadline from 595 servers (4,167 at 1 ms); the computed updater check fails only from 7,606 (53,241 at 1 ms), which the measurement contradicts. Whether more CPUs help is not established | `internal/edge/agent/agent.go:192-223`; `scripts/edge-update.sh:89-90, 360-373`; `02-measurements.md` section 6 and Verification; model, "Restart: demand against supply" |
| After a restart, clients opening their connections again cost 2 committed writes each: 7,680 writes and 81 s at 1,000 servers on a 10 ms disk (12 s at 1 ms) | `02-measurements.md` section 4; model |
| The egress budget is off by default. Only if an operator sets one and it is spent do all connections share 256 KiB/s until the month ends; then expected mean demand is above that pace from 84 servers, and at 10,000 the pace carries 0.8% of it | `cmd/aether-edge/options.go:99`; `docs/edge.md:1962-1969`; `internal/edge/relay/relay.go:141` |
| The 48 connections per server bind on team size, not fleet size: at 50 members on one server (expected), 7 (high), 353 (low) | `internal/edge/proto/limits.go:12`; model |
| One host's failure drops every connection of every server. The edge has no standby | `evidence/01-edge-as-built.md` section 8; `docs/edge.md:632-643` |
| Which provider hosts the project's edge, its host size, its disk, and its real traffic: not established | "Readings only the owner can take" below |

## Where it first hurts

One table, generated by `python3 model.py --hurts`. Each cell is the number
of claimed servers at which the resource first crosses its threshold, per
scenario. For capacity inputs `low` takes the favourable end of the
measured range and `high` the unfavourable end, so `low` is the latest a
resource can hurt and `high` the earliest. The "Binding" column says what
runs out: hardware, a coded limit, configuration, the disk, the provider's
bill, or a person.

<!-- model: --hurts -->
Servers claimed at which each resource first crosses its threshold. Columns low / expected / high are the three scenarios at fsync 10 ms; the next column is the same three at fsync 1 ms, shown where it differs. A measured row gives a range: the restart recovered at the first count and did not at the second; between was not measured.

| Resource | Hurts when | Binding | low | expected | high | at fsync 1 ms | Confidence |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Edge memory, process and kernel | 5.6 GiB usable of 8.0 GiB RAM | hardware | 124,152 | 11,767 | 707 | same | measured; kernel part estimate; streaming share assumption |
| Edge CPU | 1 core busy at peak | hardware | 237,538 | 6,719 | 17 | same | measured on loopback (a floor) |
| Edge CPU | all 4 cores busy at peak | hardware | 950,150 | 26,874 | 68 | same | measured on loopback (a floor) |
| Peak bit rate | 1,000 Mbit/s port | hardware | 858,019 | 6,053 | 15 | same | port speed assumed |
| Sockets of the edge process | 1,048,576 open files | coded limit (systemd unit) | 1,131,883 | 123,454 | 10,972 | same | from code; 2 per splice measured |
| nginx in front, left at its default | 768 worker_connections | configuration | 415 | 45 | 4 | same | from docs; whether nginx fronts the hosted edge not established |
| SSH set-ups at peak | the set-up rate the disk and CPU allow, 47.6/s at fsync 10 ms | disk | 714,286 | 14,286 | 251 | 5,000,000 / 100,000 / 896 | measured (2 commits each) |
| edge.db writer, steady peak | the one writer busy all the time (queues and 5 s timeouts before that) | disk | 435,881 | 11,204 | 195 | 1,683,501 / 74,114 / 1,356 | measured; 2 commits per reconnect, measured per call |
| Sign-in scan of the accounts table | one browser sign-in holds the write lock 0.1 s | coded (no index) | 74,583 | 29,833 | 7,458 | 82,083 / 32,833 / 8,208 | measured |
| Restart, computed: 2 commits per reconnect | writing every online server's reconnect takes over the 10 s handshake and directory deadline | disk | 794 | 595 | 501 | 5,556 / 4,167 / 3,509 | computed from measured writes, assuming nothing piles up; the measured row wins |
| Restart, measured on 2 CPUs | recovered at 1,000 servers online, not within 3 min at 2,000; between not measured | SQLite write lock (contention, not only the disk) | 1,667 to 3,333 | 1,250 to 2,500 | 1,053 to 2,105 | same | measured on loopback; whether more CPUs help not established |
| Updater check after a switch, computed | 90% of servers back takes over 120 s, so a good release rolls back | coded limit (updater) | 10,141 | 7,606 | 6,405 | 70,988 / 53,241 / 44,834 | computed; restart time placeholder; the measured row wins |
| Updater check after a switch, measured on 2 CPUs | passed at 1,000 servers online, failed at 2,000 | coded limit (updater) | 1,667 to 3,333 | 1,250 to 2,500 | 1,053 to 2,105 | same | measured on loopback; whether more CPUs help not established |
| People cut off by one restart | 100 people mid-work, so a restart needs a window and an announcement | a person (operator) | 833 | 83 | 9 | same | assumption on activity; threshold a choice |
| Pace of a spent egress budget, only if one is set (default none) | mean demand above 256 KiB/s shared by everyone | coded limit, once an operator sets a budget | 5,560 | 84 | first server | same | from code; traffic assumption |
| Outbound transfer included at `hetzner_eu` | 20,000 GB, each host | the provider's bill | 146,312 | 2,204 | 13 | same | price read 2026-12-03; traffic assumption |
| Outbound transfer included at `digitalocean` | 5,000 GB, each host, pooled | the provider's bill | 39,275 | 592 | 4 | same | price read 2026-12-03; traffic assumption |
| Outbound transfer included at `aws_ec2` | 100 GB, the whole account | the provider's bill | 732 | 11 | first server | same | price read 2026-12-03; traffic assumption |

On team size, not fleet size: the 48 SSH connections per server (coded, internal/edge/proto/limits.go:12) bind at 353 / 50 / 7 members on one server (low / expected / high); expected demand is 0.96 connections per member at peak.
<!-- /model -->

How to read it:

- **Rows that need no further measurement to be believed:** the coded
  limits (sockets, the 48 per server, the updater's 120 s), the provider
  allowances (prices read 2026-12-03), and the nginx default. Where each is
  crossed still moves with the traffic and population assumptions.
- **Disk rows** (set-ups, writer, the computed restart and updater rows)
  move 3.5x to 7x between a 10 ms and a 1 ms `fsync`. The hosted edge's disk
  decides them; its `fsync` time is one reading away.
- **Restart rows, computed against measured.** A measured row gives a
  range: on 2 CPUs the edge recovered with 1,000 servers online and did not
  with 2,000; the cell turns that into servers claimed through the share
  online (1,250 to 2,500 expected); between the two nothing was measured.
  It does not move with `fsync`: 2,000 failed on tmpfs too. The computed
  restart row (595 expected at 10 ms) agrees in kind: at 1,000 servers on
  the 10 ms disk the measured edge did pile up (`SQLITE_BUSY` refusals,
  directories not stored, channels closed) and took 100 to 106 s, but it
  recovered. At 1 ms the computed row says 4,167, past the measured
  failure at 2,500: there the computed row is wrong. The computed updater
  row (7,606 at 10 ms, 53,241 at 1 ms) is wrong at both: the measured
  check failed at 2,000 servers online. The measurement wins; the computed
  rows leave out the lock contention that the measurement found.
- **CPU and memory** are measured per unit, on loopback. A real NIC costs
  more CPU per byte; by how much is not established
  (`02-measurements.md` section 3). The interactive CPU uses the 1 KiB-write
  figure for every non-bulk byte, which is the expensive end: some
  dashboard responses are hundreds of KB (`model/sources-traffic.md` A1).
- **The person row** is a choice of threshold, not a measurement: past
  about 100 people cut off per restart, a restart wants a window and an
  announcement, and nothing in the product sends one.

## What crosses the edge

Read in the code and docs, so the traffic inputs name real paths.

| Activity | Path | Evidence |
| --- | --- | --- |
| Terminal, `cloudfield ssh`, attach | One spliced SSH connection each: every CLI command dials its own (`cli.Dial`). The edge copies ciphertext between two WebSockets | `cmd/aether/attach.go:43`, `ssh.go:101`, `terminal.go:64`, `logs.go:53`, `wait.go:102`; `internal/edge/relay/splice.go:24-71` |
| Dashboard through `cloudfield gui` | Over SSH through the edge. The gateway holds one lazily dialed connection per linked server; every API call, event stream and terminal tab is a channel on it | `internal/localgw/backend.go:21-23, 127-131`; `docs/local-gateway.md:194-196`; `docs/edge.md:733-739` ("The edge serves no dashboard") |
| Agent transcript | Streamed to the dashboard on that same connection. The model's own API traffic goes from the session to the model vendor, not through the edge | `docs/local-gateway.md` (`GET /ws/acp/<run_id>`); `internal/acphost/project.go:17-18` |
| Git | `cloudfield link` sets `core.sshCommand` to `cloudfield edge-ssh`, so each `git push aether` is a new spliced SSH connection | `docs/edge.md:448-451` |
| Sync daemon | A persistent SSH client per linked clone: follows the server's event stream, mirrors session branches, pushes on a 15 s poll, keepalive every 30 s | `internal/syncd/syncd.go:1-6, 33-35` |
| File transfer | Dashboard uploads and downloads (up to 64 MiB a call), scp, editors over `cloudfield ssh-config`: all SSH | `docs/local-gateway.md` "Design"; `cmd/aether/ssh.go:20-27` |
| MCP connector | HTTPS from ChatGPT or Claude. TLS ends at the edge, which proxies each request to the server; body at most 1 MiB; never through a regional relay | `docs/edge.md:858-872, 1515-1516`; `internal/edge/proto/api.go:117` |
| Control connection | One WebSocket per online server; a ping each way every 20 s | `internal/edge/proto/limits.go:54` |
| Regional relays | Carry member SSH connections only, when client, server and relay allow. Sign-in, admission, revocation, claims and connectors stay on the edge | `docs/edge.md:1512-1522` |

Every relayed byte arrives at the edge once and leaves once, so the bytes
the edge counts (`docs/edge.md:1964`, "in both directions") are also its
outbound bytes, before TLS and TCP framing.

## The assumptions, judged

A second reader went through `assumptions.json` and `model.py` whole and
opened every cited file:line. All repository citations in the inputs say
what they claim (spot-checked: `internal/edge/proto/control.go:18`,
`limits.go:12, 16, 25`, `relay/relay.go:128, 141, 152-153`,
`store/edgestore.go:99-101`, `relay/splice.go:18`,
`packaging/systemd/aether-edge.service:61`, `scripts/edge-update.sh:90`,
`docs/edge.md:1845-1848`, `client/dial.go:101-116`,
`syncd/syncd.go:33-36`). The verdict per group:

| Group | Values defensible? | Source real? | Changed |
| --- | --- | --- | --- |
| Members per server 2 / 5 / 20 | A guess, honestly labelled. A mean hides the large teams on which the 48-per-server limit binds | The cap cited is real: `MaxDirectoryEntries = 1000` (`proto/control.go:18`) | Meaning says it is a mean |
| Devices per member 1.2 / 1.5 / 2.5 | Plausible (laptop, desktop, phone shell); no data | No limit in code, as cited | No |
| Share active at peak 0.1 / 0.3 / 0.6 | 0.3 at the busiest second is high for a fleet spread over time zones, fair for one region. No data | Assumption | No |
| SSH connections per active device 1 / 2 / 5 | Defensible once the code is read: the dashboard multiplexes over **one** connection per linked server, and each CLI command and git operation dials its own. 2 means the dashboard plus one attached terminal | The old source cited only the docs; the code is `internal/localgw/backend.go:21-23, 127-131` and `cli.Dial` in each command | Source now cites the code |
| Sync daemon share | The daemon runs per linked clone, not per device; a device with several clones holds several connections, which the input under-counts | `internal/syncd/syncd.go:1-6` | Meaning says so |
| Set-ups per active member-hour 2 / 10 / 60 | A guess; one set-up per CLI command or git operation is from code | `client/dial.go:101-116` | No |
| Traffic per activity | Each range is a guess around a few repository measurements. Taken together, low to high spans 1.2 GiB to 9.7 TiB a month at 10 servers (8,000x): about 10x from members per server and 860x per member (59.1 MiB to 49.8 GiB). That width is not a sign the structure is wrong; bytes linear in members and activities is the right shape. It is the product of six independent 3x to 10x guesses all set to one end at once. The honest statement is "per member, between about 60 MiB and 50 GiB a month; unmeasured", and one production reading (bytes per claimed server) settles it | Assumptions, with the repository measurements in `model/sources-traffic.md` A1 | Per-member row added; scenarios now called corner bounds |
| Peak over mean 3 / 6 / 15 | One constant at every scale overstates the peak of a large fleet (more smoothing) and understates a small one (one clone is a burst) | Assumption | Meaning says so |
| Capacity (memory, CPU, set-ups, enrollments, writes, row size) | Were placeholders | Placeholders | All replaced from `02-measurements.md`; see below |
| Writes per SSH connection | "3 writes" counted statements. Two reach the disk; the `INSERT account_reach ... ON CONFLICT DO NOTHING` changes nothing after a pair's first connection (0.010 to 0.026 ms, no `fsync`, `02-measurements.md` section 5) | `relay/connect.go:140, 151, 359` | 3 → 2 committed writes |
| Writes per enrollment | Both earlier readings were part right: 3 from the code counted statements and transactions; 0 from the measurement held for `EnrollServer` alone, because the harness's fake servers sent no owner report and no directory. Verified: 1 statement + 2 transactions, 2 committed to disk, 3 with origins recorded | 01 section 3; 02 section 5 and Verification | Two readings → one: 2 (3 with origins) |
| Writes per `cloudfield login` | 13 missed the collecting request's second transaction and the signed-in page | 01 section 3 and its Citation check item 5 | 13 → 14 |
| Coded limits and operations constants | Correct | Real | Backoff source now names `agent.go:192, 199-200, 208, 223` and the drain hint `session.go:36-45` |
| Provider presets | Each checked against `model/sources-prices.md`; all match. Two fixes: Azure's first paid tier is 10,235 GB, not 10,240 (API tier starts 100 and 10,335 GB); Vultr's pooling rests on the same 2022 blog post the preset leaves out for its 2 TB (no effect with one host). No number looked wrong enough to fetch again | `model/sources-prices.md` | Azure tier, Vultr source note |

Claims in the old write-up that did not hold:

- **"4,800 writes a second at 10,000 servers" during a restart** was
  demand, not what the database can do, and the write-up did not say so.
  It assumed every server redials evenly inside 5 s. The agent's real
  backoff, with the edge down 5 s (placeholder), puts up to 3,080
  enrollments in one second at 10,000 servers expected; that is 6,160
  writes a second at 2 per reconnect, against a supply of about 95 a
  second on a 10 ms disk. The new restart section separates the two.
- **"Mean demand passes the 256 KiB/s pace at 84 servers"** is right
  arithmetic, but the pace exists only when an operator sets
  `--egress-budget` (default 0, none) and the month's count reaches it
  (`docs/edge.md:1962-1969`). The old text also called it "a stop"; the
  docs say "Nothing is cut off": it is a slowdown to 256 KiB/s shared.
- **"48 SSH connections per server bind at 50 members"** is right for the
  expected inputs (0.96 connections per member at peak, 48 / 0.96 = 50).
- **The model's linearity** hid the two serial points. The single SQLite
  writer is now an explicit term (each committed write takes `fsync` +
  0.5 ms, one at a time), and the measured restart collapse is an explicit
  row. The registry mutex (`relay/relay.go:188`) still has no term: the
  one measurement of it, 8 set-ups at once with 2,000 idle splices open,
  showed no cost (`02-measurements.md` section 4); at larger counts it is
  not established.
- **"Steady-state writes are not a near-term limit"** rested on a
  placeholder of 2,000 writes a second. The measured disk allows about 95.

## The inputs that move the result

Full list with units, sources and confidence: `model/assumptions.json`.

| Input | low / expected / high | Source, confidence |
| --- | --- | --- |
| Members per server | 2 / 5 / 20 | Assumption. The code allows 1000 directory entries (`internal/edge/proto/control.go:18`) |
| Share of members active at peak | 0.1 / 0.3 / 0.6 | Assumption |
| SSH connections per active device | 1 / 2 / 5 | Assumption on the mix; one per gateway and one per CLI command, from code |
| Terminal bytes per hour | 0.5 / 5 / 50 MiB | Assumption. Typing alone is about 42 KB/h (inference, `model/sources-traffic.md` B) |
| Dashboard bytes per hour | 3 / 10 / 60 MiB | Assumption built from the repository's synthetic dashboard measurements (`model/sources-traffic.md` A1) |
| Agent transcript bytes per hour | 1 / 5 / 40 MiB | Assumption |
| Whole-repository transfer | 40 MB / 151.84 MB / 1 GB | Expected measured (this repository's pack); low and high published |
| Peak over mean | 3 / 6 / 15 | Assumption |
| Edge RSS per idle server | 46.7 / 48.6 / 61.7 KB, plus 4.4 KB kernel | Measured, kernel an estimate (`02-measurements.md` section 1) |
| Edge RSS per spliced connection | 94 to 96 KB idle plus 9 KB kernel; 118 to 238 KB streaming plus 230 / 235 / 240 KB kernel | Measured, kernel an estimate (section 2; kernel corrected in Verification) |
| Share of splices streaming at peak | 0.02 / 0.05 / 0.2 | Assumption |
| CPU per GiB, interactive (1 KiB writes) | 8.5 / 11 / 14.2 CPU-s | Measured, loopback floor (section 3) |
| CPU per GiB, bulk (32 KiB writes) | 0.89 / 1.2 / 2.02 CPU-s | Measured, loopback floor (section 3; 2.02 the verifier's spot check) |
| CPU per set-up | 1.65 / 2.8 / 23.5 ms | Measured (section 4): 1.65 to 4.3 ms with no disk wait, 130 to 590 set-ups a second per core; high is the ext4 figure |
| Enrollments per core, no disk write | 1,826 / 1,000 / 740 per s | Measured on one core (section 7); times 4 cores is an extrapolation the restart runs do not support |
| `fsync` | 10 ms, and every threshold again at 1 ms | Measured on the sandbox disk (section 5); 1 ms is the task's comparison point |
| Committed writes per set-up | 2 | Code and measurement agree (sections 4, 5) |
| Committed writes per re-enrollment | 2; 3 with origins recorded | Code, and WAL frames measured per call (section 5, Verification) |
| Restart, measured | recovered at 1,000 servers online, not within 3 min at 2,000 | Measured on 2 CPUs, loopback, real agent messages (Verification); between and more CPUs not established |
| Sign-in scan | 0.6 µs per account, holding the write lock, per browser sign-in | Measured (section 5, Verification) |
| Share carried by regional relays | 0 | Whether the hosted edge lists a relay is not established |
| Egress budget | 0 (none) | The default (`cmd/aether-edge/options.go:99`) |

No traffic input is a measurement of a real Cloudfield member. The owner
can replace the whole traffic block with one reading: bytes per claimed
server per month. The scenarios predict 0.12 GiB (low), 7.66 GiB
(expected) and 997 GiB (high).

Prices were read from each vendor's own page on 2026-12-03
(`model/sources-prices.md` has URL and quote for each). Google Cloud's
pricing pages did not fetch; its preset is "not established". Hetzner's
figures are EUR without VAT; the model converts no currency.

## Output: expected scenario

<!-- model: -->
## Model output: scenario `expected`

Inputs: `assumptions.json`. Overrides: none.

Rows marked (P) rest on placeholder numbers nobody has measured: `cpu_seconds_per_connector_call`, `cpu_seconds_per_control_conn_hour`, `mem_bytes_per_carried_conn`, `mem_bytes_per_connector_request`, `restart_seconds`.
Disk rows use fsync 10 ms (the sandbox disk).

### Population and connections at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Members | 50 | 500 | 5,000 | 50,000 |
| Devices | 75 | 750 | 7,500 | 75,000 |
| Control connections (servers online) | 8 | 80 | 800 | 8,000 |
| Members active at peak | 12 | 120 | 1,200 | 12,000 |
| SSH connections wanted per server | 4.8 | 4.8 | 4.8 | 4.8 |
| SSH connections per server after the limit of 48 | 4.8 | 4.8 | 4.8 | 4.8 |
| SSH connections at peak, all servers | 38 | 384 | 3,840 | 38,400 |
| of them spliced by the edge | 38 | 384 | 3,840 | 38,400 |
| of them carried by regional relays | 0 | 0 | 0 | 0 |
| SSH set-ups per second | 0.0333 | 0.333 | 3.33 | 33.3 |
| Connector calls per second | 0.0342 | 0.342 | 3.42 | 34.2 |
| Connector calls in progress per server (limit 8) | 0.00856 | 0.00856 | 0.00856 | 0.00856 |

### Bytes relayed per month, by activity

| Activity | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| terminal | 7.3 GiB | 73.2 GiB | 732.4 GiB | 7.2 TiB |
| dashboard | 29.3 GiB | 293.0 GiB | 2.9 TiB | 28.6 TiB |
| agent transcript | 9.8 GiB | 97.7 GiB | 976.6 GiB | 9.5 TiB |
| git | 18.9 GiB | 189.1 GiB | 1.8 TiB | 18.5 TiB |
| sync daemon | 1.5 GiB | 14.6 GiB | 146.5 GiB | 1.4 TiB |
| file transfer | 9.8 GiB | 97.7 GiB | 976.6 GiB | 9.5 TiB |
| connector | 117.2 MiB | 1.1 GiB | 11.4 GiB | 114.4 GiB |
| **All relayed** (what `aether_edge_egress_month_bytes` counts) | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| Relayed per member | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| Relayed by the edge's host | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| of it bulk (git, file transfer) | 28.7 GiB | 286.8 GiB | 2.8 TiB | 28.0 TiB |
| Relayed by regional relays | 0 B | 0 B | 0 B | 0 B |
| Control connection keepalives (not counted by the edge) | 228.3 MiB | 2.2 GiB | 22.3 GiB | 222.9 GiB |
| Sent by the edge's host as a provider meters it | 84.5 GiB | 845.3 GiB | 8.3 TiB | 82.5 TiB |
| Mean relayed rate | 30.6 KiB/s | 305.6 KiB/s | 3.0 MiB/s | 29.8 MiB/s |
| Peak rate at the edge's host | 1.65 Mbit/s | 16.52 Mbit/s | 165.21 Mbit/s | 1,652.11 Mbit/s |

### Edge host resources at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Memory of the edge process (P: connector, carried) | 21.5 MiB | 58.2 MiB | 425.5 MiB | 4.0 GiB |
| Kernel socket memory (estimate) | 795.6 KiB | 7.8 MiB | 77.7 MiB | 777.0 MiB |
| Memory, both | 22.3 MiB | 66.0 MiB | 503.2 MiB | 4.8 GiB |
| CPU cores, interactive bytes (1 KiB-write figure) | 0.0012 | 0.012 | 0.12 | 1.2 |
| CPU cores, bulk bytes (32 KiB-write figure) | 7.85e-05 | 0.000785 | 0.00785 | 0.0785 |
| CPU cores, all (P: connector, control pings) | 0.00149 | 0.0149 | 0.149 | 1.49 |
| Sockets held by the edge process | 85 | 849 | 8,494 | 84,937 |
| Connections at an nginx in front | 170 | 1,699 | 16,987 | 169,874 |

### edge.db at fsync 10 ms

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| SSH set-ups per second at peak | 0.0333 | 0.333 | 3.33 | 33.3 |
| Set-ups per second the disk allows (2 commits each) | 47.6 | 47.6 | 47.6 | 47.6 |
| Set-ups per second the CPU allows | 1,429 | 1,429 | 1,429 | 1,429 |
| Committed writes per second at peak, steady state | 0.102 | 0.865 | 8.5 | 84.9 |
| Writer time wanted at peak, share of the one writer | 0.1% | 0.9% | 8.9% | 89.2% |
| Accounts scanned per browser sign-in | 50 | 500 | 5,000 | 50,000 |
| Write-lock hold of one browser sign-in | 10.5 ms | 10.8 ms | 13.5 ms | 40.5 ms |
| Size | 46.7 KiB | 467.0 KiB | 4.6 MiB | 45.6 MiB |

### Restart: demand against supply

Demand is when servers dial again, from the agent's real backoff. Supply is what the edge enrolls per second, computed at 2 committed writes per reconnect, assuming nothing piles up. Measured on 2 CPUs: the edge recovered with 1,000 servers online and not within 3 minutes with 2,000; where the computed rows say more, the measurement wins.

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Servers that redial | 8 | 80 | 800 | 8,000 |
| Enrollments wanted per second at peak, clean stop (demand) | 3.08 | 30.8 | 308 | 3,080 |
| Enrollments wanted per second at peak, crash (demand, P) | 2.16 | 21.6 | 216 | 2,162 |
| Writes wanted per second, clean stop (demand) | 6.16 | 61.6 | 616 | 6,160 |
| Directory rows wanted per second, clean stop (demand) | 15.4 | 154 | 1,540 | 15,400 |
| Enrollments per second the edge can do, computed (supply) | 47.6 | 47.6 | 47.6 | 47.6 |
| Time to enroll all, computed (deadline 10 s per handshake and per directory store) | 0 s | 2 s | 17 s | 3 min |
| Recovers, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |
| Writes as clients open their connections again | 77 | 768 | 7,680 | 76,800 |
| Time for those set-ups at the set-up supply | 1 s | 8 s | 81 s | 13 min |

### Monthly cost per provider preset (hosts plus outbound transfer)

Hosts: 1 edge and 0 regional relays.

| Preset | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `hetzner_eu` (EUR; CX33, 4 vCPU / 8 GB, EU) | 8.99 (0.00 transfer) | 8.99 (0.00 transfer) | 8.99 (0.00 transfer) | 79.75 (70.76 transfer) |
| `hetzner_us` (EUR; CPX31, 4 vCPU / 8 GB, US) | 62.99 (0.00 transfer) | 62.99 (0.00 transfer) | 69.07 (6.08 transfer) | 150.75 (87.76 transfer) |
| `digitalocean` (USD; Basic Droplet, 4 vCPU / 8 GiB) | 48.00 (0.00 transfer) | 48.00 (0.00 transfer) | 82.53 (34.53 transfer) | 843.28 (795.28 transfer) |
| `aws_ec2` (USD; t3.xlarge, 4 vCPU / 16 GiB, us-east-1 (no 4 vCPU / 8 GiB t3 size)) | 121.91 (0.00 transfer) | 194.60 (72.69 transfer) | 929.76 (807.85 transfer) | 7,287.42 (7,165.51 transfer) |
| `azure` (USD; Standard_F4s_v2, 4 vCPU / 8 GiB, eastus) | 123.37 (0.00 transfer) | 193.63 (70.26 transfer) | 904.30 (780.93 transfer) | 7,176.15 (7,052.78 transfer) |
| `google_cloud` (USD; e2-standard-4, 4 vCPU / 16 GB (price not established)) | not established | not established | not established | not established |
| `fly_io` (USD; performance-2x, 2 CPU / 4 GB, iad or ewr (a 4 CPU / 8 GB price is not established)) | 67.82 (1.82 transfer) | 84.15 (18.15 transfer) | 247.52 (181.52 transfer) | 1,881.23 (1,815.23 transfer) |
| `ovh_vps` ("$" (currency code, tax and commitment not stated); VPS-2, 4 vCores / 8 GB, 1 Gbps port) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) |
| `vultr` (USD (the plans API names no currency); vc2-4c-8gb, 4 vCPU / 8 GB) | 40.00 (0.00 transfer) | 40.00 (0.00 transfer) | 89.80 (49.80 transfer) | 906.66 (866.66 transfer) |
| `cloudflare_spectrum` (USD; no VM: Pro plan with the Spectrum SSH add-on (another collector details Cloudflare)) | 110.76 (85.76 transfer) | 927.62 (902.62 transfer) | 9,096.15 (9,071.15 transfer) | 90,781.54 (90,756.54 transfer) |

### One host fails, or one release is bad

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Edge host: connections dropped | 46 | 465 | 4,647 | 46,468 |
| Edge host: people cut off mid-work | 12 | 120 | 1,200 | 12,000 |
| Edge host: people who cannot connect or sign in until it is back | 50 | 500 | 5,000 | 50,000 |
| One regional relay host: connections dropped | 0 | 0 | 0 | 0 |
| One regional relay host: people cut off mid-work | 0 | 0 | 0 | 0 |
| Connections ended per month by planned restarts | 186 | 1,856 | 18,560 | 185,600 |
| Recovery, planned restart, computed if nothing piles up (P) | 16 s | 23 s | 107 s | 16 min |
| Recovery, process crash, computed if nothing piles up (P) | 27 s | 34 s | 107 s | 16 min |
| Recovery, host lost and rebuilt from backup, computed | 1.0 h | 1.0 h | 1.1 h | 1.3 h |
| Time for 90% of servers to be back after an update, computed (P); the updater allows 120 s | 8 s | 8 s | 20 s | 3 min |
| Updater check passes, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |

### Where each resource crosses its threshold

| Resource | Threshold | Crossed at, fsync 10 ms (servers) | Crossed at, fsync 1 ms (servers) |
| --- | --- | --- | --- |
| Edge memory, process and kernel | 5.6 GiB usable of 8.0 GiB RAM | 11,767 | 11,767 |
| Edge CPU | 1 core busy at peak | 6,719 | 6,719 |
| Edge CPU | all 4 cores busy at peak | 26,874 | 26,874 |
| Peak bit rate | 1,000 Mbit/s port | 6,053 | 6,053 |
| Sockets of the edge process | 1,048,576 open files | 123,454 | 123,454 |
| nginx in front, left at its default | 768 worker_connections | 45 | 45 |
| SSH set-ups at peak | the set-up rate the disk and CPU allow, 47.6/s at fsync 10 ms | 14,286 | 100,000 |
| edge.db writer, steady peak | the one writer busy all the time (queues and 5 s timeouts before that) | 11,204 | 74,114 |
| Sign-in scan of the accounts table | one browser sign-in holds the write lock 0.1 s | 29,833 | 32,833 |
| Restart, computed: 2 commits per reconnect | writing every online server's reconnect takes over the 10 s handshake and directory deadline | 595 | 4,167 |
| Restart, measured on 2 CPUs | recovered at 1,000 servers online, not within 3 min at 2,000; between not measured | 1,250 to 2,500 | 1,250 to 2,500 |
| Updater check after a switch, computed | 90% of servers back takes over 120 s, so a good release rolls back | 7,606 | 53,241 |
| Updater check after a switch, measured on 2 CPUs | passed at 1,000 servers online, failed at 2,000 | 1,250 to 2,500 | 1,250 to 2,500 |
| People cut off by one restart | 100 people mid-work, so a restart needs a window and an announcement | 83 | 83 |
| Pace of a spent egress budget, only if one is set (default none) | mean demand above 256 KiB/s shared by everyone | 84 | 84 |
| Outbound transfer included at `hetzner_eu` | 20,000 GB, each host | 2,204 | 2,204 |
| Outbound transfer included at `hetzner_us` | 3,000 GB, each host | 331 | 331 |
| Outbound transfer included at `digitalocean` | 5,000 GB, each host, pooled | 592 | 592 |
| Outbound transfer included at `aws_ec2` | 100 GB, the whole account | 11 | 11 |
| Outbound transfer included at `azure` | 100 GB, the whole account | 11 | 11 |
| Outbound transfer included at `fly_io` | 0 GB, the whole account | first server | first server |
| Outbound transfer included at `vultr` | 4,096 GB, each host, pooled | 451 | 451 |
| Outbound transfer included at `cloudflare_spectrum` | 5 GB, the whole account | first server | first server |

Hosting provider: not established. Every preset's allowance is listed.

Limits that do not move with the number of servers:

| Coded limit | Value | Demand in this scenario | Binds at |
| --- | --- | --- | --- |
| SSH connections per server | 48 | 4.8 at peak | 50 members on one server |
| Connections per device | 16 | 2.4 on an active device | a device holding more than 16 |
| Connector requests in progress per server | 8 | 0.00856 at peak | 8 at once; the next waits up to 15 s, then 503 |
| Pace once an egress budget is set and spent (default: no budget) | 256 KiB/s, all together | mean 30.6 KiB/s at 10 servers, 29.8 MiB/s at 10,000 | carries 0.8% of mean demand at 10,000 servers |

### The three scenarios side by side

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `low`: relayed per month | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| `low`: relayed per member per month | 59.1 MiB | 59.1 MiB | 59.1 MiB | 59.1 MiB |
| `low`: SSH connections at peak | 2 | 16 | 163 | 1,632 |
| `low`: edge memory, process and kernel | 17.9 MiB | 22.0 MiB | 63.4 MiB | 477.9 MiB |
| `low`: edge CPU cores at peak | 4.21e-05 | 0.000421 | 0.00421 | 0.0421 |
| `low`: edge.db writer time wanted at peak | 0.0% | 0.0% | 0.2% | 2.2% |
| `low`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 8.99 |
| `low`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 48.00 | 48.00 |
| `low`: monthly cost at `aws_ec2` (USD) | 121.91 | 121.91 | 125.21 | 235.94 |
| `expected`: relayed per month | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| `expected`: relayed per member per month | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| `expected`: SSH connections at peak | 38 | 384 | 3,840 | 38,400 |
| `expected`: edge memory, process and kernel | 22.3 MiB | 66.0 MiB | 503.2 MiB | 4.8 GiB |
| `expected`: edge CPU cores at peak | 0.00149 | 0.0149 | 0.149 | 1.49 |
| `expected`: edge.db writer time wanted at peak | 0.1% | 0.9% | 8.9% | 89.2% |
| `expected`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 79.75 |
| `expected`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 82.53 | 843.28 |
| `expected`: monthly cost at `aws_ec2` (USD) | 121.91 | 194.60 | 929.76 | 7,287.42 |
| `high`: relayed per month | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| `high`: relayed per member per month | 49.8 GiB | 49.8 GiB | 49.8 GiB | 49.8 GiB |
| `high`: SSH connections at peak | 456 | 4,560 | 45,600 | 456,000 |
| `high`: edge memory, process and kernel | 98.2 MiB | 825.8 MiB | 7.9 GiB | 79.0 GiB |
| `high`: edge CPU cores at peak | 0.592 | 5.92 | 59.2 | 592 |
| `high`: edge.db writer time wanted at peak | 5.1% | 51.3% | 513.2% | 5162.2% |
| `high`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 138.80 | 1,487.13 | 14,970.39 |
| `high`: monthly cost at `digitalocean` (USD) | 137.53 | 1,393.25 | 13,950.52 | 139,523.18 |
| `high`: monthly cost at `aws_ec2` (USD) | 1,438.03 | 11,421.09 | 78,915.12 | 753,078.21 |
<!-- /model -->

## Output: high scenario

<!-- model: --scenario high -->
## Model output: scenario `high`

Inputs: `assumptions.json`. Overrides: none.

Rows marked (P) rest on placeholder numbers nobody has measured: `cpu_seconds_per_connector_call`, `cpu_seconds_per_control_conn_hour`, `mem_bytes_per_carried_conn`, `mem_bytes_per_connector_request`, `restart_seconds`.
Disk rows use fsync 10 ms (the sandbox disk).

### Population and connections at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Members | 200 | 2,000 | 20,000 | 200,000 |
| Devices | 500 | 5,000 | 50,000 | 500,000 |
| Control connections (servers online) | 10 | 95 | 950 | 9,500 |
| Members active at peak | 114 | 1,140 | 11,400 | 114,000 |
| SSH connections wanted per server | 135.0 | 135.0 | 135.0 | 135.0 |
| SSH connections per server after the limit of 48 | 48.0 | 48.0 | 48.0 | 48.0 |
| SSH connections at peak, all servers | 456 | 4,560 | 45,600 | 456,000 |
| of them spliced by the edge | 456 | 4,560 | 45,600 | 456,000 |
| of them carried by regional relays | 0 | 0 | 0 | 0 |
| SSH set-ups per second | 1.9 | 19 | 190 | 1,900 |
| Connector calls per second | 3.42 | 34.2 | 342 | 3,422 |
| Connector calls in progress per server (limit 8) | 1.8 | 1.8 | 1.8 | 1.8 |

### Bytes relayed per month, by activity

| Activity | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| terminal | 1.1 TiB | 11.4 TiB | 114.4 TiB | 1,144.4 TiB |
| dashboard | 2.3 TiB | 22.9 TiB | 228.9 TiB | 2,288.8 TiB |
| agent transcript | 2.3 TiB | 22.9 TiB | 228.9 TiB | 2,288.8 TiB |
| git | 2.8 TiB | 27.7 TiB | 277.3 TiB | 2,772.7 TiB |
| sync daemon | 244.1 GiB | 2.4 TiB | 23.8 TiB | 238.4 TiB |
| file transfer | 1,000.0 GiB | 9.8 TiB | 97.7 TiB | 976.6 TiB |
| connector | 22.9 GiB | 228.9 GiB | 2.2 TiB | 22.4 TiB |
| **All relayed** (what `aether_edge_egress_month_bytes` counts) | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| Relayed per member | 49.8 GiB | 49.8 GiB | 49.8 GiB | 49.8 GiB |
| Relayed by the edge's host | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| of it bulk (git, file transfer) | 3.7 TiB | 37.5 TiB | 374.9 TiB | 3,749.2 TiB |
| Relayed by regional relays | 0 B | 0 B | 0 B | 0 B |
| Control connection keepalives (not counted by the edge) | 677.8 MiB | 6.6 GiB | 66.2 GiB | 661.9 GiB |
| Sent by the edge's host as a provider meters it | 13.6 TiB | 136.3 TiB | 1,362.6 TiB | 13,625.5 TiB |
| Mean relayed rate | 3.9 MiB/s | 38.8 MiB/s | 388.0 MiB/s | 3.8 GiB/s |
| Peak rate at the edge's host | 683.53 Mbit/s | 6,835.25 Mbit/s | 68,352.55 Mbit/s | 683,525.49 Mbit/s |

### Edge host resources at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Memory of the edge process (P: connector, carried) | 74.2 MiB | 585.4 MiB | 5.6 GiB | 55.5 GiB |
| Kernel socket memory (estimate) | 24.0 MiB | 240.4 MiB | 2.3 GiB | 23.5 GiB |
| Memory, both | 98.2 MiB | 825.8 MiB | 7.9 GiB | 79.0 GiB |
| CPU cores, interactive bytes (1 KiB-write figure) | 0.496 | 4.96 | 49.6 | 496 |
| CPU cores, bulk bytes (32 KiB-write figure) | 0.0442 | 0.442 | 4.42 | 44.2 |
| CPU cores, all (P: connector, control pings) | 0.592 | 5.92 | 59.2 | 592 |
| Sockets held by the edge process | 956 | 9,557 | 95,572 | 955,720 |
| Connections at an nginx in front | 1,911 | 19,114 | 191,144 | 1,911,441 |

### edge.db at fsync 10 ms

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| SSH set-ups per second at peak | 1.9 | 19 | 190 | 1,900 |
| Set-ups per second the disk allows (2 commits each) | 47.6 | 47.6 | 47.6 | 47.6 |
| Set-ups per second the CPU allows | 170 | 170 | 170 | 170 |
| Committed writes per second at peak, steady state | 4.9 | 48.9 | 488 | 4,884 |
| Writer time wanted at peak, share of the one writer | 5.1% | 51.3% | 513.2% | 5162.2% |
| Accounts scanned per browser sign-in | 200 | 2,000 | 20,000 | 200,000 |
| Write-lock hold of one browser sign-in | 10.6 ms | 11.7 ms | 22.5 ms | 130.5 ms |
| Size | 253.5 KiB | 2.5 MiB | 24.8 MiB | 247.5 MiB |

### Restart: demand against supply

Demand is when servers dial again, from the agent's real backoff. Supply is what the edge enrolls per second, computed at 2 committed writes per reconnect, assuming nothing piles up. Measured on 2 CPUs: the edge recovered with 1,000 servers online and not within 3 minutes with 2,000; where the computed rows say more, the measurement wins.

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Servers that redial | 10 | 95 | 950 | 9,500 |
| Enrollments wanted per second at peak, clean stop (demand) | 3.66 | 36.6 | 366 | 3,658 |
| Enrollments wanted per second at peak, crash (demand, P) | 2.57 | 25.7 | 257 | 2,568 |
| Writes wanted per second, clean stop (demand) | 7.32 | 73.2 | 732 | 7,315 |
| Directory rows wanted per second, clean stop (demand) | 73.2 | 732 | 7,315 | 73,150 |
| Enrollments per second the edge can do, computed (supply) | 47.6 | 47.6 | 47.6 | 47.6 |
| Time to enroll all, computed (deadline 10 s per handshake and per directory store) | 0 s | 2 s | 20 s | 3 min |
| Recovers, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |
| Writes as clients open their connections again | 912 | 9,120 | 91,200 | 912,000 |
| Time for those set-ups at the set-up supply | 10 s | 96 s | 16 min | 2.7 h |

### Monthly cost per provider preset (hosts plus outbound transfer)

Hosts: 1 edge and 0 regional relays.

| Preset | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `hetzner_eu` (EUR; CX33, 4 vCPU / 8 GB, EU) | 8.99 (0.00 transfer) | 138.80 (129.81 transfer) | 1,487.13 (1,478.14 transfer) | 14,970.39 (14,961.40 transfer) |
| `hetzner_us` (EUR; CPX31, 4 vCPU / 8 GB, US) | 74.97 (11.98 transfer) | 209.80 (146.81 transfer) | 1,558.13 (1,495.14 transfer) | 15,041.39 (14,978.40 transfer) |
| `digitalocean` (USD; Basic Droplet, 4 vCPU / 8 GiB) | 137.53 (89.53 transfer) | 1,393.25 (1,345.25 transfer) | 13,950.52 (13,902.52 transfer) | 139,523.18 (139,475.18 transfer) |
| `aws_ec2` (USD; t3.xlarge, 4 vCPU / 16 GiB, us-east-1 (no 4 vCPU / 8 GiB t3 size)) | 1,438.03 (1,316.12 transfer) | 11,421.09 (11,299.18 transfer) | 78,915.12 (78,793.21 transfer) | 753,078.21 (752,956.30 transfer) |
| `azure` (USD; Standard_F4s_v2, 4 vCPU / 8 GiB, eastus) | 1,399.47 (1,276.10 transfer) | 11,309.83 (11,186.46 transfer) | 78,803.76 (78,680.39 transfer) | 752,966.85 (752,843.48 transfer) |
| `google_cloud` (USD; e2-standard-4, 4 vCPU / 16 GB (price not established)) | not established | not established | not established | not established |
| `fly_io` (USD; performance-2x, 2 CPU / 4 GB, iad or ewr (a 4 CPU / 8 GB price is not established)) | 365.63 (299.63 transfer) | 3,062.28 (2,996.28 transfer) | 30,028.80 (29,962.80 transfer) | 299,694.04 (299,628.04 transfer) |
| `ovh_vps` ("$" (currency code, tax and commitment not stated); VPS-2, 4 vCores / 8 GB, 1 Gbps port) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) |
| `vultr` (USD (the plans API names no currency); vc2-4c-8gb, 4 vCPU / 8 GB) | 148.85 (108.85 transfer) | 1,497.18 (1,457.18 transfer) | 14,980.44 (14,940.44 transfer) | 149,813.06 (149,773.06 transfer) |
| `cloudflare_spectrum` (USD; no VM: Pro plan with the Spectrum SSH add-on (another collector details Cloudflare)) | 15,001.40 (14,976.40 transfer) | 149,834.02 (149,809.02 transfer) | 1,498,160.20 (1,498,135.20 transfer) | 14,981,422.04 (14,981,397.04 transfer) |

### One host fails, or one release is bad

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Edge host: connections dropped | 483 | 4,826 | 48,261 | 482,610 |
| Edge host: people cut off mid-work | 114 | 1,140 | 11,400 | 114,000 |
| Edge host: people who cannot connect or sign in until it is back | 200 | 2,000 | 20,000 | 200,000 |
| One regional relay host: connections dropped | 0 | 0 | 0 | 0 |
| One regional relay host: people cut off mid-work | 0 | 0 | 0 | 0 |
| Connections ended per month by planned restarts | 13,965 | 139,650 | 1,396,500 | 13,965,000 |
| Recovery, planned restart, computed if nothing piles up (P) | 50 s | 2 min | 17 min | 2.7 h |
| Recovery, process crash, computed if nothing piles up (P) | 61 s | 2 min | 17 min | 2.7 h |
| Recovery, host lost and rebuilt from backup, computed | 4.0 h | 4.1 h | 4.3 h | 6.8 h |
| Time for 90% of servers to be back after an update, computed (P); the updater allows 120 s | 8 s | 8 s | 23 s | 3 min |
| Updater check passes, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |

### Where each resource crosses its threshold

| Resource | Threshold | Crossed at, fsync 10 ms (servers) | Crossed at, fsync 1 ms (servers) |
| --- | --- | --- | --- |
| Edge memory, process and kernel | 5.6 GiB usable of 8.0 GiB RAM | 707 | 707 |
| Edge CPU | 1 core busy at peak | 17 | 17 |
| Edge CPU | all 4 cores busy at peak | 68 | 68 |
| Peak bit rate | 1,000 Mbit/s port | 15 | 15 |
| Sockets of the edge process | 1,048,576 open files | 10,972 | 10,972 |
| nginx in front, left at its default | 768 worker_connections | 4 | 4 |
| SSH set-ups at peak | the set-up rate the disk and CPU allow, 47.6/s at fsync 10 ms | 251 | 896 |
| edge.db writer, steady peak | the one writer busy all the time (queues and 5 s timeouts before that) | 195 | 1,356 |
| Sign-in scan of the accounts table | one browser sign-in holds the write lock 0.1 s | 7,458 | 8,208 |
| Restart, computed: 2 commits per reconnect | writing every online server's reconnect takes over the 10 s handshake and directory deadline | 501 | 3,509 |
| Restart, measured on 2 CPUs | recovered at 1,000 servers online, not within 3 min at 2,000; between not measured | 1,053 to 2,105 | 1,053 to 2,105 |
| Updater check after a switch, computed | 90% of servers back takes over 120 s, so a good release rolls back | 6,405 | 44,834 |
| Updater check after a switch, measured on 2 CPUs | passed at 1,000 servers online, failed at 2,000 | 1,053 to 2,105 | 1,053 to 2,105 |
| People cut off by one restart | 100 people mid-work, so a restart needs a window and an announcement | 9 | 9 |
| Pace of a spent egress budget, only if one is set (default none) | mean demand above 256 KiB/s shared by everyone | first server | first server |
| Outbound transfer included at `hetzner_eu` | 20,000 GB, each host | 13 | 13 |
| Outbound transfer included at `hetzner_us` | 3,000 GB, each host | 2 | 2 |
| Outbound transfer included at `digitalocean` | 5,000 GB, each host, pooled | 4 | 4 |
| Outbound transfer included at `aws_ec2` | 100 GB, the whole account | first server | first server |
| Outbound transfer included at `azure` | 100 GB, the whole account | first server | first server |
| Outbound transfer included at `fly_io` | 0 GB, the whole account | first server | first server |
| Outbound transfer included at `vultr` | 4,096 GB, each host, pooled | 3 | 3 |
| Outbound transfer included at `cloudflare_spectrum` | 5 GB, the whole account | first server | first server |

Hosting provider: not established. Every preset's allowance is listed.

Limits that do not move with the number of servers:

| Coded limit | Value | Demand in this scenario | Binds at |
| --- | --- | --- | --- |
| SSH connections per server | 48 | 135.0 at peak | 7 members on one server |
| Connections per device | 16 | 6.0 on an active device | a device holding more than 16 |
| Connector requests in progress per server | 8 | 1.8 at peak | 8 at once; the next waits up to 15 s, then 503 |
| Pace once an egress budget is set and spent (default: no budget) | 256 KiB/s, all together | mean 3.9 MiB/s at 10 servers, 3.8 GiB/s at 10,000 | carries 0.0% of mean demand at 10,000 servers |

### The three scenarios side by side

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `low`: relayed per month | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| `low`: relayed per member per month | 59.1 MiB | 59.1 MiB | 59.1 MiB | 59.1 MiB |
| `low`: SSH connections at peak | 2 | 16 | 163 | 1,632 |
| `low`: edge memory, process and kernel | 17.9 MiB | 22.0 MiB | 63.4 MiB | 477.9 MiB |
| `low`: edge CPU cores at peak | 4.21e-05 | 0.000421 | 0.00421 | 0.0421 |
| `low`: edge.db writer time wanted at peak | 0.0% | 0.0% | 0.2% | 2.2% |
| `low`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 8.99 |
| `low`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 48.00 | 48.00 |
| `low`: monthly cost at `aws_ec2` (USD) | 121.91 | 121.91 | 125.21 | 235.94 |
| `expected`: relayed per month | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| `expected`: relayed per member per month | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| `expected`: SSH connections at peak | 38 | 384 | 3,840 | 38,400 |
| `expected`: edge memory, process and kernel | 22.3 MiB | 66.0 MiB | 503.2 MiB | 4.8 GiB |
| `expected`: edge CPU cores at peak | 0.00149 | 0.0149 | 0.149 | 1.49 |
| `expected`: edge.db writer time wanted at peak | 0.1% | 0.9% | 8.9% | 89.2% |
| `expected`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 79.75 |
| `expected`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 82.53 | 843.28 |
| `expected`: monthly cost at `aws_ec2` (USD) | 121.91 | 194.60 | 929.76 | 7,287.42 |
| `high`: relayed per month | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| `high`: relayed per member per month | 49.8 GiB | 49.8 GiB | 49.8 GiB | 49.8 GiB |
| `high`: SSH connections at peak | 456 | 4,560 | 45,600 | 456,000 |
| `high`: edge memory, process and kernel | 98.2 MiB | 825.8 MiB | 7.9 GiB | 79.0 GiB |
| `high`: edge CPU cores at peak | 0.592 | 5.92 | 59.2 | 592 |
| `high`: edge.db writer time wanted at peak | 5.1% | 51.3% | 513.2% | 5162.2% |
| `high`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 138.80 | 1,487.13 | 14,970.39 |
| `high`: monthly cost at `digitalocean` (USD) | 137.53 | 1,393.25 | 13,950.52 | 139,523.18 |
| `high`: monthly cost at `aws_ec2` (USD) | 1,438.03 | 11,421.09 | 78,915.12 | 753,078.21 |
<!-- /model -->

## Output: low scenario

<!-- model: --scenario low -->
## Model output: scenario `low`

Inputs: `assumptions.json`. Overrides: none.

Rows marked (P) rest on placeholder numbers nobody has measured: `cpu_seconds_per_connector_call`, `cpu_seconds_per_control_conn_hour`, `mem_bytes_per_carried_conn`, `mem_bytes_per_connector_request`, `restart_seconds`.
Disk rows use fsync 10 ms (the sandbox disk).

### Population and connections at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Members | 20 | 200 | 2,000 | 20,000 |
| Devices | 24 | 240 | 2,400 | 24,000 |
| Control connections (servers online) | 6 | 60 | 600 | 6,000 |
| Members active at peak | 1 | 12 | 120 | 1,200 |
| SSH connections wanted per server | 0.3 | 0.3 | 0.3 | 0.3 |
| SSH connections per server after the limit of 48 | 0.3 | 0.3 | 0.3 | 0.3 |
| SSH connections at peak, all servers | 2 | 16 | 163 | 1,632 |
| of them spliced by the edge | 2 | 16 | 163 | 1,632 |
| of them carried by regional relays | 0 | 0 | 0 | 0 |
| SSH set-ups per second | 0.000667 | 0.00667 | 0.0667 | 0.667 |
| Connector calls per second | 0 | 0 | 0 | 0 |
| Connector calls in progress per server (limit 8) | 0 | 0 | 0 | 0 |

### Bytes relayed per month, by activity

| Activity | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| terminal | 50.0 MiB | 500.0 MiB | 4.9 GiB | 48.8 GiB |
| dashboard | 600.0 MiB | 5.9 GiB | 58.6 GiB | 585.9 GiB |
| agent transcript | 100.0 MiB | 1,000.0 MiB | 9.8 GiB | 97.7 GiB |
| git | 420.5 MiB | 4.1 GiB | 41.1 GiB | 410.7 GiB |
| sync daemon | 12.0 MiB | 120.0 MiB | 1.2 GiB | 11.7 GiB |
| file transfer | 0 B | 0 B | 0 B | 0 B |
| connector | 0 B | 0 B | 0 B | 0 B |
| **All relayed** (what `aether_edge_egress_month_bytes` counts) | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| Relayed per member | 59.1 MiB | 59.1 MiB | 59.1 MiB | 59.1 MiB |
| Relayed by the edge's host | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| of it bulk (git, file transfer) | 420.5 MiB | 4.1 GiB | 41.1 GiB | 410.7 GiB |
| Relayed by regional relays | 0 B | 0 B | 0 B | 0 B |
| Control connection keepalives (not counted by the edge) | 85.6 MiB | 856.1 MiB | 8.4 GiB | 83.6 GiB |
| Sent by the edge's host as a provider meters it | 1.3 GiB | 12.7 GiB | 127.3 GiB | 1.2 TiB |
| Mean relayed rate | 471 B/s | 4.6 KiB/s | 46.0 KiB/s | 460.4 KiB/s |
| Peak rate at the edge's host | 0.01 Mbit/s | 0.12 Mbit/s | 1.17 Mbit/s | 11.65 Mbit/s |

### Edge host resources at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Memory of the edge process (P: connector, carried) | 17.8 MiB | 21.5 MiB | 58.8 MiB | 431.8 MiB |
| Kernel socket memory (estimate) | 47.2 KiB | 471.7 KiB | 4.6 MiB | 46.1 MiB |
| Memory, both | 17.9 MiB | 22.0 MiB | 63.4 MiB | 477.9 MiB |
| CPU cores, interactive bytes (1 KiB-write figure) | 7.22e-06 | 7.22e-05 | 0.000722 | 0.00722 |
| CPU cores, bulk bytes (32 KiB-write figure) | 4.17e-07 | 4.17e-06 | 4.17e-05 | 0.000417 |
| CPU cores, all (P: connector, control pings) | 4.21e-05 | 0.000421 | 0.00421 | 0.0421 |
| Sockets held by the edge process | 9 | 93 | 926 | 9,264 |
| Connections at an nginx in front | 19 | 185 | 1,853 | 18,528 |

### edge.db at fsync 10 ms

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| SSH set-ups per second at peak | 0.000667 | 0.00667 | 0.0667 | 0.667 |
| Set-ups per second the disk allows (2 commits each) | 47.6 | 47.6 | 47.6 | 47.6 |
| Set-ups per second the CPU allows | 2,353 | 2,353 | 2,353 | 2,353 |
| Committed writes per second at peak, steady state | 0.0188 | 0.0378 | 0.228 | 2.13 |
| Writer time wanted at peak, share of the one writer | 0.0% | 0.0% | 0.2% | 2.2% |
| Accounts scanned per browser sign-in | 20 | 200 | 2,000 | 20,000 |
| Write-lock hold of one browser sign-in | 10.5 ms | 10.6 ms | 11.7 ms | 22.5 ms |
| Size | 17.6 KiB | 176.0 KiB | 1.7 MiB | 17.2 MiB |

### Restart: demand against supply

Demand is when servers dial again, from the agent's real backoff. Supply is what the edge enrolls per second, computed at 2 committed writes per reconnect, assuming nothing piles up. Measured on 2 CPUs: the edge recovered with 1,000 servers online and not within 3 minutes with 2,000; where the computed rows say more, the measurement wins.

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Servers that redial | 6 | 60 | 600 | 6,000 |
| Enrollments wanted per second at peak, clean stop (demand) | 2.31 | 23.1 | 231 | 2,310 |
| Enrollments wanted per second at peak, crash (demand, P) | 1.62 | 16.2 | 162 | 1,622 |
| Writes wanted per second, clean stop (demand) | 4.62 | 46.2 | 462 | 4,620 |
| Directory rows wanted per second, clean stop (demand) | 4.62 | 46.2 | 462 | 4,620 |
| Enrollments per second the edge can do, computed (supply) | 47.6 | 47.6 | 47.6 | 47.6 |
| Time to enroll all, computed (deadline 10 s per handshake and per directory store) | 0 s | 1 s | 13 s | 2 min |
| Recovers, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |
| Writes as clients open their connections again | 3 | 33 | 326 | 3,264 |
| Time for those set-ups at the set-up supply | 0 s | 0 s | 3 s | 34 s |

### Monthly cost per provider preset (hosts plus outbound transfer)

Hosts: 1 edge and 0 regional relays.

| Preset | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `hetzner_eu` (EUR; CX33, 4 vCPU / 8 GB, EU) | 8.99 (0.00 transfer) | 8.99 (0.00 transfer) | 8.99 (0.00 transfer) | 8.99 (0.00 transfer) |
| `hetzner_us` (EUR; CPX31, 4 vCPU / 8 GB, US) | 62.99 (0.00 transfer) | 62.99 (0.00 transfer) | 62.99 (0.00 transfer) | 62.99 (0.00 transfer) |
| `digitalocean` (USD; Basic Droplet, 4 vCPU / 8 GiB) | 48.00 (0.00 transfer) | 48.00 (0.00 transfer) | 48.00 (0.00 transfer) | 48.00 (0.00 transfer) |
| `aws_ec2` (USD; t3.xlarge, 4 vCPU / 16 GiB, us-east-1 (no 4 vCPU / 8 GiB t3 size)) | 121.91 (0.00 transfer) | 121.91 (0.00 transfer) | 125.21 (3.30 transfer) | 235.94 (114.03 transfer) |
| `azure` (USD; Standard_F4s_v2, 4 vCPU / 8 GiB, eastus) | 123.37 (0.00 transfer) | 123.37 (0.00 transfer) | 126.56 (3.19 transfer) | 233.59 (110.22 transfer) |
| `google_cloud` (USD; e2-standard-4, 4 vCPU / 16 GB (price not established)) | not established | not established | not established | not established |
| `fly_io` (USD; performance-2x, 2 CPU / 4 GB, iad or ewr (a 4 CPU / 8 GB price is not established)) | 66.03 (0.03 transfer) | 66.27 (0.27 transfer) | 68.73 (2.73 transfer) | 93.34 (27.34 transfer) |
| `ovh_vps` ("$" (currency code, tax and commitment not stated); VPS-2, 4 vCores / 8 GB, 1 Gbps port) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) | 8.50 (0.00 transfer) |
| `vultr` (USD (the plans API names no currency); vc2-4c-8gb, 4 vCPU / 8 GB) | 40.00 (0.00 transfer) | 40.00 (0.00 transfer) | 40.00 (0.00 transfer) | 40.00 (0.00 transfer) |
| `cloudflare_spectrum` (USD; no VM: Pro plan with the Spectrum SSH add-on (another collector details Cloudflare)) | 25.00 (0.00 transfer) | 33.67 (8.67 transfer) | 156.69 (131.69 transfer) | 1,386.95 (1,361.95 transfer) |

### One host fails, or one release is bad

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Edge host: connections dropped | 8 | 76 | 763 | 7,632 |
| Edge host: people cut off mid-work | 1 | 12 | 120 | 1,200 |
| Edge host: people who cannot connect or sign in until it is back | 20 | 200 | 2,000 | 20,000 |
| One regional relay host: connections dropped | 0 | 0 | 0 | 0 |
| One regional relay host: people cut off mid-work | 0 | 0 | 0 | 0 |
| Connections ended per month by planned restarts | 8 | 76 | 763 | 7,632 |
| Recovery, planned restart, computed if nothing piles up (P) | 12 s | 12 s | 23 s | 3 min |
| Recovery, process crash, computed if nothing piles up (P) | 23 s | 24 s | 27 s | 3 min |
| Recovery, host lost and rebuilt from backup, computed | 32 min | 32 min | 32 min | 35 min |
| Time for 90% of servers to be back after an update, computed (P); the updater allows 120 s | 8 s | 8 s | 16 s | 118 s |
| Updater check passes, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |

### Where each resource crosses its threshold

| Resource | Threshold | Crossed at, fsync 10 ms (servers) | Crossed at, fsync 1 ms (servers) |
| --- | --- | --- | --- |
| Edge memory, process and kernel | 5.6 GiB usable of 8.0 GiB RAM | 124,152 | 124,152 |
| Edge CPU | 1 core busy at peak | 237,538 | 237,538 |
| Edge CPU | all 4 cores busy at peak | 950,150 | 950,150 |
| Peak bit rate | 1,000 Mbit/s port | 858,019 | 858,019 |
| Sockets of the edge process | 1,048,576 open files | 1,131,883 | 1,131,883 |
| nginx in front, left at its default | 768 worker_connections | 415 | 415 |
| SSH set-ups at peak | the set-up rate the disk and CPU allow, 47.6/s at fsync 10 ms | 714,286 | 5,000,000 |
| edge.db writer, steady peak | the one writer busy all the time (queues and 5 s timeouts before that) | 435,881 | 1,683,501 |
| Sign-in scan of the accounts table | one browser sign-in holds the write lock 0.1 s | 74,583 | 82,083 |
| Restart, computed: 2 commits per reconnect | writing every online server's reconnect takes over the 10 s handshake and directory deadline | 794 | 5,556 |
| Restart, measured on 2 CPUs | recovered at 1,000 servers online, not within 3 min at 2,000; between not measured | 1,667 to 3,333 | 1,667 to 3,333 |
| Updater check after a switch, computed | 90% of servers back takes over 120 s, so a good release rolls back | 10,141 | 70,988 |
| Updater check after a switch, measured on 2 CPUs | passed at 1,000 servers online, failed at 2,000 | 1,667 to 3,333 | 1,667 to 3,333 |
| People cut off by one restart | 100 people mid-work, so a restart needs a window and an announcement | 833 | 833 |
| Pace of a spent egress budget, only if one is set (default none) | mean demand above 256 KiB/s shared by everyone | 5,560 | 5,560 |
| Outbound transfer included at `hetzner_eu` | 20,000 GB, each host | 146,312 | 146,312 |
| Outbound transfer included at `hetzner_us` | 3,000 GB, each host | 21,947 | 21,947 |
| Outbound transfer included at `digitalocean` | 5,000 GB, each host, pooled | 39,275 | 39,275 |
| Outbound transfer included at `aws_ec2` | 100 GB, the whole account | 732 | 732 |
| Outbound transfer included at `azure` | 100 GB, the whole account | 732 | 732 |
| Outbound transfer included at `fly_io` | 0 GB, the whole account | first server | first server |
| Outbound transfer included at `vultr` | 4,096 GB, each host, pooled | 29,965 | 29,965 |
| Outbound transfer included at `cloudflare_spectrum` | 5 GB, the whole account | 37 | 37 |

Hosting provider: not established. Every preset's allowance is listed.

Limits that do not move with the number of servers:

| Coded limit | Value | Demand in this scenario | Binds at |
| --- | --- | --- | --- |
| SSH connections per server | 48 | 0.3 at peak | 353 members on one server |
| Connections per device | 16 | 1.1 on an active device | a device holding more than 16 |
| Connector requests in progress per server | 8 | 0 at peak | 8 at once; the next waits up to 15 s, then 503 |
| Pace once an egress budget is set and spent (default: no budget) | 256 KiB/s, all together | mean 471 B/s at 10 servers, 460.4 KiB/s at 10,000 | carries 55.6% of mean demand at 10,000 servers |

### The three scenarios side by side

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `low`: relayed per month | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| `low`: relayed per member per month | 59.1 MiB | 59.1 MiB | 59.1 MiB | 59.1 MiB |
| `low`: SSH connections at peak | 2 | 16 | 163 | 1,632 |
| `low`: edge memory, process and kernel | 17.9 MiB | 22.0 MiB | 63.4 MiB | 477.9 MiB |
| `low`: edge CPU cores at peak | 4.21e-05 | 0.000421 | 0.00421 | 0.0421 |
| `low`: edge.db writer time wanted at peak | 0.0% | 0.0% | 0.2% | 2.2% |
| `low`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 8.99 |
| `low`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 48.00 | 48.00 |
| `low`: monthly cost at `aws_ec2` (USD) | 121.91 | 121.91 | 125.21 | 235.94 |
| `expected`: relayed per month | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| `expected`: relayed per member per month | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| `expected`: SSH connections at peak | 38 | 384 | 3,840 | 38,400 |
| `expected`: edge memory, process and kernel | 22.3 MiB | 66.0 MiB | 503.2 MiB | 4.8 GiB |
| `expected`: edge CPU cores at peak | 0.00149 | 0.0149 | 0.149 | 1.49 |
| `expected`: edge.db writer time wanted at peak | 0.1% | 0.9% | 8.9% | 89.2% |
| `expected`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 8.99 | 8.99 | 79.75 |
| `expected`: monthly cost at `digitalocean` (USD) | 48.00 | 48.00 | 82.53 | 843.28 |
| `expected`: monthly cost at `aws_ec2` (USD) | 121.91 | 194.60 | 929.76 | 7,287.42 |
| `high`: relayed per month | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| `high`: relayed per member per month | 49.8 GiB | 49.8 GiB | 49.8 GiB | 49.8 GiB |
| `high`: SSH connections at peak | 456 | 4,560 | 45,600 | 456,000 |
| `high`: edge memory, process and kernel | 98.2 MiB | 825.8 MiB | 7.9 GiB | 79.0 GiB |
| `high`: edge CPU cores at peak | 0.592 | 5.92 | 59.2 | 592 |
| `high`: edge.db writer time wanted at peak | 5.1% | 51.3% | 513.2% | 5162.2% |
| `high`: monthly cost at `hetzner_eu` (EUR) | 8.99 | 138.80 | 1,487.13 | 14,970.39 |
| `high`: monthly cost at `digitalocean` (USD) | 137.53 | 1,393.25 | 13,950.52 | 139,523.18 |
| `high`: monthly cost at `aws_ec2` (USD) | 1,438.03 | 11,421.09 | 78,915.12 | 753,078.21 |
<!-- /model -->

## Output: expected scenario, half the SSH traffic on regional relays

<!-- model: --set share_ssh_bytes_on_regional_relays=0.5 -->
## Model output: scenario `expected`

Inputs: `assumptions.json`. Overrides: `share_ssh_bytes_on_regional_relays=0.5`.

Rows marked (P) rest on placeholder numbers nobody has measured: `cpu_seconds_per_connector_call`, `cpu_seconds_per_control_conn_hour`, `mem_bytes_per_carried_conn`, `mem_bytes_per_connector_request`, `restart_seconds`.
Disk rows use fsync 10 ms (the sandbox disk).

### Population and connections at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Members | 50 | 500 | 5,000 | 50,000 |
| Devices | 75 | 750 | 7,500 | 75,000 |
| Control connections (servers online) | 8 | 80 | 800 | 8,000 |
| Members active at peak | 12 | 120 | 1,200 | 12,000 |
| SSH connections wanted per server | 4.8 | 4.8 | 4.8 | 4.8 |
| SSH connections per server after the limit of 48 | 4.8 | 4.8 | 4.8 | 4.8 |
| SSH connections at peak, all servers | 38 | 384 | 3,840 | 38,400 |
| of them spliced by the edge | 19 | 192 | 1,920 | 19,200 |
| of them carried by regional relays | 19 | 192 | 1,920 | 19,200 |
| SSH set-ups per second | 0.0333 | 0.333 | 3.33 | 33.3 |
| Connector calls per second | 0.0342 | 0.342 | 3.42 | 34.2 |
| Connector calls in progress per server (limit 8) | 0.00856 | 0.00856 | 0.00856 | 0.00856 |

### Bytes relayed per month, by activity

| Activity | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| terminal | 7.3 GiB | 73.2 GiB | 732.4 GiB | 7.2 TiB |
| dashboard | 29.3 GiB | 293.0 GiB | 2.9 TiB | 28.6 TiB |
| agent transcript | 9.8 GiB | 97.7 GiB | 976.6 GiB | 9.5 TiB |
| git | 18.9 GiB | 189.1 GiB | 1.8 TiB | 18.5 TiB |
| sync daemon | 1.5 GiB | 14.6 GiB | 146.5 GiB | 1.4 TiB |
| file transfer | 9.8 GiB | 97.7 GiB | 976.6 GiB | 9.5 TiB |
| connector | 117.2 MiB | 1.1 GiB | 11.4 GiB | 114.4 GiB |
| **All relayed** (what `aether_edge_egress_month_bytes` counts) | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| Relayed per member | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| Relayed by the edge's host | 38.4 GiB | 383.8 GiB | 3.7 TiB | 37.5 TiB |
| of it bulk (git, file transfer) | 14.3 GiB | 143.4 GiB | 1.4 TiB | 14.0 TiB |
| Relayed by regional relays | 38.3 GiB | 382.6 GiB | 3.7 TiB | 37.4 TiB |
| Control connection keepalives (not counted by the edge) | 228.3 MiB | 2.2 GiB | 22.3 GiB | 222.9 GiB |
| Sent by the edge's host as a provider meters it | 42.4 GiB | 424.4 GiB | 4.1 TiB | 41.4 TiB |
| Mean relayed rate | 30.6 KiB/s | 305.6 KiB/s | 3.0 MiB/s | 29.8 MiB/s |
| Peak rate at the edge's host | 0.83 Mbit/s | 8.27 Mbit/s | 82.73 Mbit/s | 827.29 Mbit/s |

### Edge host resources at peak

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Memory of the edge process (P: connector, carried) | 19.7 MiB | 40.5 MiB | 247.9 MiB | 2.3 GiB |
| Kernel socket memory (estimate) | 415.0 KiB | 4.1 MiB | 40.5 MiB | 405.3 MiB |
| Memory, both | 20.1 MiB | 44.5 MiB | 288.5 MiB | 2.7 GiB |
| CPU cores, interactive bytes (1 KiB-write figure) | 0.000603 | 0.00603 | 0.0603 | 0.603 |
| CPU cores, bulk bytes (32 KiB-write figure) | 3.93e-05 | 0.000393 | 0.00393 | 0.0393 |
| CPU cores, all (P: connector, control pings) | 0.000849 | 0.00849 | 0.0849 | 0.849 |
| Sockets held by the edge process | 47 | 465 | 4,654 | 46,537 |
| Connections at an nginx in front | 93 | 931 | 9,307 | 93,074 |

### edge.db at fsync 10 ms

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| SSH set-ups per second at peak | 0.0333 | 0.333 | 3.33 | 33.3 |
| Set-ups per second the disk allows (2 commits each) | 47.6 | 47.6 | 47.6 | 47.6 |
| Set-ups per second the CPU allows | 1,429 | 1,429 | 1,429 | 1,429 |
| Committed writes per second at peak, steady state | 0.102 | 0.865 | 8.5 | 84.9 |
| Writer time wanted at peak, share of the one writer | 0.1% | 0.9% | 8.9% | 89.2% |
| Accounts scanned per browser sign-in | 50 | 500 | 5,000 | 50,000 |
| Write-lock hold of one browser sign-in | 10.5 ms | 10.8 ms | 13.5 ms | 40.5 ms |
| Size | 46.7 KiB | 467.0 KiB | 4.6 MiB | 45.6 MiB |

### Restart: demand against supply

Demand is when servers dial again, from the agent's real backoff. Supply is what the edge enrolls per second, computed at 2 committed writes per reconnect, assuming nothing piles up. Measured on 2 CPUs: the edge recovered with 1,000 servers online and not within 3 minutes with 2,000; where the computed rows say more, the measurement wins.

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Servers that redial | 8 | 80 | 800 | 8,000 |
| Enrollments wanted per second at peak, clean stop (demand) | 3.08 | 30.8 | 308 | 3,080 |
| Enrollments wanted per second at peak, crash (demand, P) | 2.16 | 21.6 | 216 | 2,162 |
| Writes wanted per second, clean stop (demand) | 6.16 | 61.6 | 616 | 6,160 |
| Directory rows wanted per second, clean stop (demand) | 15.4 | 154 | 1,540 | 15,400 |
| Enrollments per second the edge can do, computed (supply) | 47.6 | 47.6 | 47.6 | 47.6 |
| Time to enroll all, computed (deadline 10 s per handshake and per directory store) | 0 s | 2 s | 17 s | 3 min |
| Recovers, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |
| Writes as clients open their connections again | 77 | 768 | 7,680 | 76,800 |
| Time for those set-ups at the set-up supply | 1 s | 8 s | 81 s | 13 min |

### Monthly cost per provider preset (hosts plus outbound transfer)

Hosts: 1 edge and 2 regional relays.

| Preset | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `hetzner_eu` (EUR; CX33, 4 vCPU / 8 GB, EU) | 26.97 (0.00 transfer) | 26.97 (0.00 transfer) | 26.97 (0.00 transfer) | 57.73 (30.76 transfer) |
| `hetzner_us` (EUR; CPX31, 4 vCPU / 8 GB, US) | 188.97 (0.00 transfer) | 188.97 (0.00 transfer) | 190.53 (1.56 transfer) | 270.73 (81.76 transfer) |
| `digitalocean` (USD; Basic Droplet, 4 vCPU / 8 GiB) | 144.00 (0.00 transfer) | 144.00 (0.00 transfer) | 144.00 (0.00 transfer) | 839.28 (695.28 transfer) |
| `aws_ec2` (USD; t3.xlarge, 4 vCPU / 16 GiB, us-east-1 (no 4 vCPU / 8 GiB t3 size)) | 365.73 (0.00 transfer) | 438.42 (72.69 transfer) | 1,173.58 (807.85 transfer) | 7,531.24 (7,165.51 transfer) |
| `azure` (USD; Standard_F4s_v2, 4 vCPU / 8 GiB, eastus) | 370.11 (0.00 transfer) | 440.37 (70.26 transfer) | 1,151.04 (780.93 transfer) | 7,422.89 (7,052.78 transfer) |
| `google_cloud` (USD; e2-standard-4, 4 vCPU / 16 GB (price not established)) | not established | not established | not established | not established |
| `fly_io` (USD; performance-2x, 2 CPU / 4 GB, iad or ewr (a 4 CPU / 8 GB price is not established)) | 199.82 (1.82 transfer) | 216.15 (18.15 transfer) | 379.52 (181.52 transfer) | 2,013.23 (1,815.23 transfer) |
| `ovh_vps` ("$" (currency code, tax and commitment not stated); VPS-2, 4 vCores / 8 GB, 1 Gbps port) | 25.50 (0.00 transfer) | 25.50 (0.00 transfer) | 25.50 (0.00 transfer) | 25.50 (0.00 transfer) |
| `vultr` (USD (the plans API names no currency); vc2-4c-8gb, 4 vCPU / 8 GB) | 120.00 (0.00 transfer) | 120.00 (0.00 transfer) | 120.00 (0.00 transfer) | 904.74 (784.74 transfer) |
| `cloudflare_spectrum` (USD; no VM: Pro plan with the Spectrum SSH add-on (another collector details Cloudflare)) | 160.76 (85.76 transfer) | 977.62 (902.62 transfer) | 9,146.15 (9,071.15 transfer) | 90,831.54 (90,756.54 transfer) |

### One host fails, or one release is bad

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| Edge host: connections dropped | 46 | 465 | 4,647 | 46,468 |
| Edge host: people cut off mid-work | 12 | 120 | 1,200 | 12,000 |
| Edge host: people who cannot connect or sign in until it is back | 50 | 500 | 5,000 | 50,000 |
| One regional relay host: connections dropped | 10 | 96 | 960 | 9,600 |
| One regional relay host: people cut off mid-work | 3 | 30 | 300 | 3,000 |
| Connections ended per month by planned restarts | 186 | 1,856 | 18,560 | 185,600 |
| Recovery, planned restart, computed if nothing piles up (P) | 16 s | 23 s | 107 s | 16 min |
| Recovery, process crash, computed if nothing piles up (P) | 27 s | 34 s | 107 s | 16 min |
| Recovery, host lost and rebuilt from backup, computed | 1.0 h | 1.0 h | 1.1 h | 1.3 h |
| Time for 90% of servers to be back after an update, computed (P); the updater allows 120 s | 8 s | 8 s | 20 s | 3 min |
| Updater check passes, measured on 2 CPUs (yes up to 1,000 online, no from 2,000) | yes | yes | yes | no |

### Where each resource crosses its threshold

| Resource | Threshold | Crossed at, fsync 10 ms (servers) | Crossed at, fsync 1 ms (servers) |
| --- | --- | --- | --- |
| Edge memory, process and kernel | 5.6 GiB usable of 8.0 GiB RAM | 21,091 | 21,091 |
| Edge CPU | 1 core busy at peak | 11,782 | 11,782 |
| Edge CPU | all 4 cores busy at peak | 47,128 | 47,128 |
| Peak bit rate | 1,000 Mbit/s port | 12,088 | 12,088 |
| Sockets of the edge process | 1,048,576 open files | 225,322 | 225,322 |
| nginx in front, left at its default | 768 worker_connections | 83 | 83 |
| SSH set-ups at peak | the set-up rate the disk and CPU allow, 47.6/s at fsync 10 ms | 14,286 | 100,000 |
| edge.db writer, steady peak | the one writer busy all the time (queues and 5 s timeouts before that) | 11,204 | 74,114 |
| Sign-in scan of the accounts table | one browser sign-in holds the write lock 0.1 s | 29,833 | 32,833 |
| Restart, computed: 2 commits per reconnect | writing every online server's reconnect takes over the 10 s handshake and directory deadline | 595 | 4,167 |
| Restart, measured on 2 CPUs | recovered at 1,000 servers online, not within 3 min at 2,000; between not measured | 1,250 to 2,500 | 1,250 to 2,500 |
| Updater check after a switch, computed | 90% of servers back takes over 120 s, so a good release rolls back | 7,606 | 53,241 |
| Updater check after a switch, measured on 2 CPUs | passed at 1,000 servers online, failed at 2,000 | 1,250 to 2,500 | 1,250 to 2,500 |
| People cut off by one restart | 100 people mid-work, so a restart needs a window and an announcement | 83 | 83 |
| Pace of a spent egress budget, only if one is set (default none) | mean demand above 256 KiB/s shared by everyone | 84 | 84 |
| Outbound transfer included at `hetzner_eu` | 20,000 GB, each host | 4,389 | 4,389 |
| Outbound transfer included at `hetzner_us` | 3,000 GB, each host | 658 | 658 |
| Outbound transfer included at `digitalocean` | 5,000 GB, each host, pooled | 1,775 | 1,775 |
| Outbound transfer included at `aws_ec2` | 100 GB, the whole account | 11 | 11 |
| Outbound transfer included at `azure` | 100 GB, the whole account | 11 | 11 |
| Outbound transfer included at `fly_io` | 0 GB, the whole account | first server | first server |
| Outbound transfer included at `vultr` | 4,096 GB, each host, pooled | 1,354 | 1,354 |
| Outbound transfer included at `cloudflare_spectrum` | 5 GB, the whole account | first server | first server |

Hosting provider: not established. Every preset's allowance is listed.

Limits that do not move with the number of servers:

| Coded limit | Value | Demand in this scenario | Binds at |
| --- | --- | --- | --- |
| SSH connections per server | 48 | 4.8 at peak | 50 members on one server |
| Connections per device | 16 | 2.4 on an active device | a device holding more than 16 |
| Connector requests in progress per server | 8 | 0.00856 at peak | 8 at once; the next waits up to 15 s, then 503 |
| Pace once an egress budget is set and spent (default: no budget) | 256 KiB/s, all together | mean 30.6 KiB/s at 10 servers, 29.8 MiB/s at 10,000 | carries 0.8% of mean demand at 10,000 servers |

### The three scenarios side by side

|  | 10 servers | 100 servers | 1,000 servers | 10,000 servers |
| --- | --- | --- | --- | --- |
| `low`: relayed per month | 1.2 GiB | 11.5 GiB | 115.5 GiB | 1.1 TiB |
| `low`: relayed per member per month | 59.1 MiB | 59.1 MiB | 59.1 MiB | 59.1 MiB |
| `low`: SSH connections at peak | 2 | 16 | 163 | 1,632 |
| `low`: edge memory, process and kernel | 17.8 MiB | 21.2 MiB | 55.4 MiB | 397.0 MiB |
| `low`: edge CPU cores at peak | 3.83e-05 | 0.000383 | 0.00383 | 0.0383 |
| `low`: edge.db writer time wanted at peak | 0.0% | 0.0% | 0.2% | 2.2% |
| `low`: monthly cost at `hetzner_eu` (EUR) | 26.97 | 26.97 | 26.97 | 26.97 |
| `low`: monthly cost at `digitalocean` (USD) | 144.00 | 144.00 | 144.00 | 144.00 |
| `low`: monthly cost at `aws_ec2` (USD) | 365.73 | 365.73 | 369.03 | 479.76 |
| `expected`: relayed per month | 76.6 GiB | 766.4 GiB | 7.5 TiB | 74.8 TiB |
| `expected`: relayed per member per month | 1.5 GiB | 1.5 GiB | 1.5 GiB | 1.5 GiB |
| `expected`: SSH connections at peak | 38 | 384 | 3,840 | 38,400 |
| `expected`: edge memory, process and kernel | 20.1 MiB | 44.5 MiB | 288.5 MiB | 2.7 GiB |
| `expected`: edge CPU cores at peak | 0.000849 | 0.00849 | 0.0849 | 0.849 |
| `expected`: edge.db writer time wanted at peak | 0.1% | 0.9% | 8.9% | 89.2% |
| `expected`: monthly cost at `hetzner_eu` (EUR) | 26.97 | 26.97 | 26.97 | 57.73 |
| `expected`: monthly cost at `digitalocean` (USD) | 144.00 | 144.00 | 144.00 | 839.28 |
| `expected`: monthly cost at `aws_ec2` (USD) | 365.73 | 438.42 | 1,173.58 | 7,531.24 |
| `high`: relayed per month | 9.7 TiB | 97.3 TiB | 973.2 TiB | 9,732.0 TiB |
| `high`: relayed per member per month | 49.8 GiB | 49.8 GiB | 49.8 GiB | 49.8 GiB |
| `high`: SSH connections at peak | 456 | 4,560 | 45,600 | 456,000 |
| `high`: edge memory, process and kernel | 60.1 MiB | 444.2 MiB | 4.2 GiB | 41.7 GiB |
| `high`: edge CPU cores at peak | 0.323 | 3.23 | 32.3 | 323 |
| `high`: edge.db writer time wanted at peak | 5.1% | 51.3% | 513.2% | 5162.2% |
| `high`: monthly cost at `hetzner_eu` (EUR) | 26.97 | 116.78 | 1,465.11 | 14,948.37 |
| `high`: monthly cost at `digitalocean` (USD) | 144.00 | 1,389.25 | 13,946.52 | 139,519.18 |
| `high`: monthly cost at `aws_ec2` (USD) | 1,681.85 | 11,664.91 | 79,158.94 | 753,322.03 |
<!-- /model -->

What regional relays change: the edge host's memory, CPU and port
thresholds move out by up to 2x (memory 11,767 to 21,091 servers, one core
6,719 to 11,782, the port 6,053 to 12,088). The restart, the database
writes, the control connections and the blast radius do not move: each
hand-off still costs the edge its committed writes and a record
(`evidence/01-edge-as-built.md` section 10). The budget does not move
either: relays' bytes count against the same budget
(`docs/edge.md:1971-1974`).

## Restart: demand and supply

**Demand** is when servers dial again. From the code
(`internal/edge/agent/agent.go:192-223`, `session.go:36-45`): a server
that had been connected over a minute waits 1 s plus random(1 s); after a
clean stop it waits at least 3 s plus random(5 s) (`relay/relay.go:152-153`);
a dial that finds the edge still down fails at once and doubles the
random part, up to 59 s. The model simulates 20,000 servers with that rule
and the edge down `restart_seconds` (5 s, placeholder) and takes the
busiest second. Expected, at 10,000 servers (8,000 online): 3,080
enrollments wanted in the busiest second after a clean stop, 2,162 after a
crash. Each brings its directory: 15,400 rows a second wanted.

**Supply, computed** is what the edge completes if nothing piles up. The
CPU does 740 to 1,826 enrollments a second per core when nothing is
written to disk (`02-measurements.md` section 7); the model takes 1,000
times 4 cores, 4,000 a second, which assumes it scales with cores. The
disk does one committed write per `fsync` + 0.5 ms, and a real reconnect
is 2 committed writes (`TransferOwner`, `ReplaceDirectory`), 3 when the
edge records origins (section 5 and Verification). So the disk binds:
47.6 reconnects a second at 10 ms and 333 at 1 ms; with origins recorded
31.7 and 222. The one measured enrollment run with origins recorded gave
23 a second on this disk (section 7), below the 31.7 computed, for a
reason not established.

**Measured.** On 2 CPUs on loopback, with fake servers that send the real
agent's owner report and directory (`02-measurements.md` Verification,
"Restart storms rerun" and "Claim A"):

| Servers redialling | `edge.db` on | All back in | 90% back in | Updater (90% in 120 s) |
| --- | --- | --- | --- | --- |
| 1,000 | tmpfs | 11.0 s, 26.3 s | 10.0 s, 19.4 s | passes |
| 1,000 | disk, `fsync` about 10 ms | 106 s, 100 s | 61.8 s, 60.7 s | passes |
| 2,000 | tmpfs | not back after 3 min (1,952 and 1,839 back) | 160 s, 177 s | fails |
| 2,000 | disk, `fsync` about 10 ms | not back after 3 min (709 back) | - | fails |

Between 1,000 and 2,000 nothing was measured. The collapse happens on
tmpfs, so it is lock contention in SQLite, not only the disk; the disk
makes recovery slower. The failing edge used about 1 of its 2 CPUs;
whether more CPUs help is not established. The fake server sent a
directory of one entry; a larger directory makes each `ReplaceDirectory`
longer and the storm worse (inference, `02-measurements.md` "Still
unverified").

| Expected, servers claimed | 1,000 | 10,000 |
| --- | --- | --- |
| Servers that redial | 800 | 8,000 |
| Wanted in the busiest second, clean stop | 308 | 3,080 |
| Time to enroll all, computed, 10 ms / 1 ms | 17 s / 2 s | 3 min / 24 s |
| Recovers, measured on 2 CPUs (1,000 online yes, 2,000 no) | yes | no |
| Clients reopening: committed writes, then time at 10 ms / 1 ms | 7,680; 81 s / 12 s | 76,800; 13 min / 115 s |

**Where computed and measured disagree.** Computed, writing every
reconnect passes the 10 s deadline from 476 servers online (595 claimed,
expected) at 10 ms. A handshake not done in 10 s fails
(`relay/relay.go:128`, `agent/agent.go:74`), and a directory not stored in
10 s closes the control channel (`relay/control.go:693-695`,
`relay/relay.go:130`), so the server dials again with a doubled wait. The
measurement agrees that this piles up: at 1,000 servers on the 10 ms disk
the edge logged 775 to 809 directories not stored, 894 to 919 owner
reports not recorded and 1,711 to 2,164 enrollments refused with
`SQLITE_BUSY`. It disagrees on the outcome: the edge still recovered, in
100 to 106 s. At 1 ms the computed deadline is 3,333 servers online,
yet 2,000 failed on tmpfs: the computed row is too optimistic there, by
leaving out the contention. The measurement wins. The model's recovery
times assume nothing piles up, so from about 500 servers online they are a
lower bound, and from 2,000 online the measured edge did not recover at
all.

The updater rolls a release back unless 90% of claimed servers are back
within 120 s (`scripts/edge-update.sh:89-90`, `:360-373`). Computed, that
fails from 7,606 servers at 10 ms (53,241 at 1 ms). Measured, it passed at
1,000 servers online (90% back by 62 s at most) and failed at 2,000: from
1,250 to 2,500 servers claimed, expected, a good release would be rolled
back, and the rollback is a second restart and a second storm (inference
from the script, not run).

## One host's failure, one bad release

Numbers: the "One host fails, or one release is bad" tables above.

**The edge host fails.** There is one edge process and no standby
(`evidence/01-edge-as-built.md` section 8).

- Dropped at once: every control connection, every connection the edge
  splices, every connector request in flight. Connections at regional
  relays end when their server next reaches the edge, or about 90 seconds
  in at the latest (`docs/edge.md:634-639`). At 1,000 servers expected:
  4,647 connections and 1,200 people mid-work.
- Unavailable until it is back: every new connection, `cloudfield login`,
  `cloudfield servers`, connector calls, claims (`docs/edge.md:632-643`).
  At 1,000 servers expected that is all 5,000 members, less those with
  another path (tailnet, `--addr`), a share that is not established.
- Not affected: sessions and agents on the servers keep running
  (`docs/edge.md:634`).
- Recovery from a lost host is a rebuild: new host, restore `edge.db`,
  `edge_key`, configuration and certificates (`docs/edge.md:2020-2033`).
  The model takes 30 / 60 / 240 minutes for that, an assumption; nobody
  has timed it in this repository. Then servers redial within their
  backoff, at most 60 s (`internal/edge/proto/limits.go:57`), and the
  restart above follows.
- Data lost: up to the age of the last `edge.db` copy, a day if the
  operator follows `docs/edge.md:2001`. Accounts, devices and claims made
  since are gone; those people sign in again and those servers are claimed
  again (`docs/edge.md:2012-2016`). Restoring also brings back device
  tokens revoked since (`docs/edge.md:2016-2018`). A backup of a 12.1 MB
  `edge.db` took 0.47 to 0.64 s and did not block writes
  (`02-measurements.md` section 5). Whether the hosted edge takes backups
  and has tested a restore: not established.
- If `edge_key` has no offline copy, every server refuses the new edge
  until an administrator runs `sudo cloudfield-server edge trust` on each
  (`docs/edge.md:1993-1999`): one manual step per server, so 1,000 hands-on
  recoveries at 1,000 servers.

**The edge process crashes or restarts.** Same drop, shorter. At 1,000
servers expected the model computes 107 s after a planned restart on a
10 ms disk, 27 s at 1 ms, if nothing piles up; most of it is clients
opening 3,840 connections again at 2 committed writes each. The
measurement adds the pile-up: 800 servers online is under the 1,000 that
recovered on 2 CPUs, in 100 to 106 s on a 10 ms disk before any client
reconnects. At 10,000 servers the model computes 16 min at 10 ms and
2 min at 1 ms, but 8,000 online is past the 2,000 that did not recover
within 3 minutes, so on what was measured it does not recover without
help.

**Every planned restart is an outage for connections.** An upgrade, a
changed flag, adding or removing a regional relay each restart the edge and
end every connection once (`docs/edge.md:1695-1696, 2047`). At 4 restarts a
month and 1,000 servers that is 18,560 dropped connections a month. The
updater's window is 04:00 UTC plus up to an hour (`docs/edge.md:2067`),
which is working hours in Asia and the evening in the Americas.

**One regional relay host fails.** Only the connections it carries drop.
Clients fall back through the edge on their own and print why
(`docs/edge.md:1596-1602, 1709-1712`). The edge then carries that relay's
share: size the edge for all traffic, or a relay failure becomes an edge
overload.

**One bad release.**

- The hosted edge follows `stable`; a release reaches it after a
  maintainer promotes it by hand, 24 hours after publication unless
  overridden (`docs/edge.md:2093-2094, 2264-2268`).
- The updater backs the database up, switches, and checks three things:
  the edge is ready, serves the same key, and gets its claimed servers back
  within 10% in 120 s. If one fails it rolls back
  (`docs/edge.md:2072-2080`; `scripts/edge-update.sh:90`). A rollback is a
  second restart, so a caught bad release costs two full drops.
- What those checks cannot see (inference): a release that enrolls servers
  but fails splices, leaks memory, or breaks connector calls passes all
  three. It stays until a person notices and runs
  `sudo aether-edge-update --rollback` (`docs/edge.md:2236`).
- A release that migrated `edge.db` and must be rolled back loses the
  writes made since, when the older release cannot run the new schema
  (`docs/edge.md:2055-2057, 2236-2239`).
- Every self-hosted edge on `stable` updates in the same daily window, so
  one bad stable release reaches all of them within a day. How many such
  edges exist: not established.
- There is no canary edge, no staged rollout and no way to move a share of
  servers to a new release first. All servers of an edge share the one
  process.

## The single database

Engine facts are in `evidence/01-edge-as-built.md` section 3: SQLite in WAL
mode, `synchronous=FULL`, one writer at a time, `busy_timeout` 5 s, every
transaction taking the write lock at `BEGIN`, an unbounded connection pool.
Measured on the sandbox disk (`02-measurements.md` section 5): every write
that changes a row costs one `fsync`; 1 or 8 callers both get 45 to 85
writes a second; commits are not grouped.

| Load | Committed writes | Source |
| --- | --- | --- |
| Bytes relayed | 0 per byte; 1 a minute for the whole edge | `internal/edge/relay/relay.go:137`; `relay/splice.go:177-213` |
| SSH connection opened | 2 (3 statements; one changes nothing after the first time) | `relay/connect.go:140, 151, 359`; `02-measurements.md` sections 4, 5 |
| Claimed server re-enrolls | 2 (1 statement that commits nothing, 2 transactions); 3 with origins recorded | `relay/control.go:475-476, 565-568, 682-701`; 02 section 5 and Verification |
| API call with a device token | 1 | `internal/edge/store/devices.go:261-264` |
| `cloudfield login` | 14, one of them a scan of every account | 01 section 3; `store/accounts.go:35-37` |
| Connector request | 0 (1 an hour per server while a pair is retiring) | `internal/edge/store/origins.go:89-102` |

What the model says (expected scenario):

- **Steady state is light until it is not.** 8.5 committed writes a
  second at 1,000 servers and 84.9 at 10,000, almost all from connections
  opening and API calls. On a 10 ms disk that is 8.9% and 89.2% of the one
  writer; it fills at 11,204 servers (74,114 at 1 ms). Past about half
  full, queueing shows: at 8 set-ups in flight the measured p99 was 2.5 to
  3.8 s (`02-measurements.md` section 4).
- **Set-ups are bounded by the disk.** 2 committed writes each, so 47.6 a
  second at 10 ms and 333 at 1 ms; the CPU allows 1,429 (4 cores at 2.8 ms;
  measured on one core with no disk wait, 130 to 590 a second).
  Peak demand is 33.3 a second at 10,000 servers expected, 1,900 high.
- **The accounts scan grows with people ever seen.** Each completed
  browser GitHub sign-in scans every account while it holds the write
  lock (no index on `lower(login)`), about 0.6 µs per account: 59 to 68 ms
  at 100,000 accounts (`02-measurements.md` Verification, Claim B).
  Device-token use does not scan. At 50,000 accounts (10,000 servers
  expected) one sign-in holds the lock 40.5 ms at 10 ms `fsync`; it passes
  100 ms at 29,833 servers. Nothing prunes `accounts`
  (`evidence/01-edge-as-built.md` section 6), so the count is people ever
  signed in, which the model's "accounts = members" understates.
- **Size is small.** 45.6 MiB at 10,000 servers expected, from the
  measured bytes per row (184 per account, 369 per device, 185 per server,
  129 per directory entry, 53 per reach pair). No table grows with
  traffic.
- **A directory write blocks sign-ins and connections of everyone**: the
  code says so (`internal/edge/relay/relay.go:131-136`) and limits one
  server to one directory store per 5 s. A server with 1000 members
  rewrites 1000 rows in one transaction at each reconnect.
- **One file is one host.** Two edge processes cannot share `edge.db`
  (`evidence/01-edge-as-built.md` section 1). Every connection admission
  writes to it.

## Abuse

What an abuser can do, what limits it today, and what does not. Limits are
in `internal/edge/proto/limits.go`, `internal/edge/service/service.go:301-311`
and `internal/edge/addrlimit/addrlimit.go:16`;
`evidence/01-edge-as-built.md` sections 6 and 7 list every one.

| Abuse | Limited per address, account or server | Not limited globally |
| --- | --- | --- |
| Sign-ups. Any GitHub account signs in; no organization, allow list or account age is checked (`docs/edge.md:2334-2337`) | Sign-in pages: 20 at once, then 1 per 6 s per address. Device sign-in start: 10, then 1 per 30 s per address. User-code entry: 10, then 1 a minute per account | Total accounts. Devices per account. Claimed servers per account. Rows in `accounts`, `devices`, `account_reach`. A blocked person signs in with another GitHub account (`docs/edge.md:2335-2336`). Every account added lengthens every later sign-in's scan (above) |
| Unclaimed servers. Anyone enrolls with a host key they generate; no account needed | 3 per address (12 per IPv6 /56, 48 per /48), each dropped after 30 minutes | 10,000 for the whole edge (`internal/edge/relay/relay.go:148`). An unclaimed server may enroll again after its 30 minutes. At the cap the edge refuses every new unclaimed server with `this edge already holds its limit of 10000 unclaimed servers` (`internal/edge/relay/control.go:310-312`), so whoever fills it blocks every new owner from setting up. It takes 3,334 IPv4 addresses or 209 IPv6 /48s |
| Claimed servers | A claim needs a signed-in account and the code from the server's own console; 5 claim connections, then 1 a minute, per address and per account | Total claimed servers. Each holds a control connection for as long as it likes |
| Relayed bytes as free bandwidth. One person owns the server and the client and relays anything: the edge cannot read it | 48 connections per server, 16 per device, 1024 open connections per address | **Bytes.** No limit per connection, device, account or server. No idle or lifetime limit on a splice. The only byte control is one monthly budget for the whole edge, off by default |
| Connector endpoint. `/mcp/<server id>` is public; the server authenticates, after the edge has read the body | 8 requests in progress and 16 waiting per server, each holding up to 1 MiB; token requests 60, then 1 a second, per address and server | No rate limit on the requests themselves. Anyone who knows a server id can hold that server's 8 slots (`evidence/01-edge-as-built.md` section 7, inference there) |

What free bandwidth costs, by arithmetic on the prices in
`model/sources-prices.md`:

- One abuser holding 100 Mbit/s for a month relays 100e6 / 8 x 2,629,800 s
  = 32.9 TB.
- On AWS, after the free 100 GB, that is 10,240 GB x 0.09 + 22,533 GB x
  0.085 = about 2,837 USD.
  On Hetzner EU it is 12.9 TB over the allowance, about 13 EUR. Where
  traffic is unmetered it costs port capacity only.
- With a budget set, the same abuser spends it and every member of every
  server drops to a shared 256 KiB/s until the month ends
  (`docs/edge.md:1964-1967`). One account can do that to the whole edge.
  Fairness inside the pace is per server, one 4 KiB read in turn
  (`internal/edge/relay/splice.go:94-107`), so the abuser's server gets no
  more than anyone's once paced, but the damage is done.
- A regional relay's host can also spend the budget by reporting a false
  byte count (`docs/edge.md:1554-1556`).

What the operator can do about it today: `aether-edge servers block` and
`accounts block`, on the edge's host (`docs/edge.md:2296-2337`). A block
ends no open connection; those last until they end or the edge restarts
(`docs/edge.md:2332-2333`), and a restart drops everyone.

What the operator cannot do today: see who is using the bytes. No metric
is per server or per account, and the store keeps bytes per month only
(`evidence/01-edge-as-built.md` sections 7 and 8). The abuser is found
from the proxy's access log or a packet capture, not from the edge
(inference).

How abuse scales: it does not need the fleet to grow. One abuser's bytes
equal the expected traffic of about 4,000 servers (32.9 TB, 29.9 TiB,
against 7.5 TiB per 1,000 servers). Sign-up openness times growth sets how
many such people find the edge.

## What one person on call has to do

What exists (`evidence/01-edge-as-built.md` section 8): metrics on
loopback, the journal, operator commands, and the runbooks listed below. No
alert rules, dashboard, status page or paging hook ship in the repository.
Whether the hosted edge has outside monitoring: not established.

| Event | Runbook in the docs | Missing |
| --- | --- | --- |
| Edge down or unready | Probes to set up: `/healthz` on each host name, certificate expiry (`docs/edge.md:1945-1949`) | What to do next. No standby to fail over to |
| Egress budget spent | Alert on `aether_edge_throttled` = 1; how to choose the budget (`docs/edge.md:1885, 1962-1969`) | The response. Raising the budget is a flag change, which is a restart that drops everyone. No way to find or stop the account that spent it without a block and a restart |
| Servers falling away | Alert on `aether_edge_servers{state="claimed"}` near zero (`docs/edge.md:1886-1887`) | A threshold that works at scale: "near zero" does not fire when 30% of 10,000 servers drop |
| A limit being hit | Alert on a sustained rise in one `aether_edge_refusals_total{reason}` (`docs/edge.md:1887-1890`) | Which server or account: no per-tenant series |
| Update held, broken or failed | "When an update stops", `--rollback`, `--recover` (`docs/edge.md:2192-2246`) | Being told: failures reach nobody unless the operator adds `OnFailure=` (`docs/edge.md:2132-2133`) |
| Backup, restore, lost key | "Backup and recovery" (`docs/edge.md:1985-2033`) | A schedule and rotation that ship (the docs say do it daily and rotate by hand), an off-host copy, a restore drill |
| Regional relay down or wrong key | "Checking the relays", `aether-edge relays list` (`docs/edge.md:1698-1748`) | An alert rule on `aether_edge_regional_relay_up` |
| Abuse report | `servers block`, `accounts block`, `accounts delete` (`docs/edge.md:2296-2337`) | A way to see usage per account or server; a block that ends open connections without a restart |
| Host lost | Restore steps (`docs/edge.md:2020-2033`) | A procedure with times: new host, DNS, certificates, GitHub OAuth callback, key, database. A second host |
| Capacity | "raise `worker_connections`" (`docs/edge.md:1845-1848`); egress budget arithmetic | When to move to a bigger host; memory, CPU, file descriptors, database writer load and size are not exported (`evidence/01-edge-as-built.md` section 8) |
| GitHub down | `aether_edge_github_errors_total` exists (`docs/edge.md:1891`) | What breaks: new sign-ins. Connections with a device token need no GitHub call (`internal/edge/service/access.go:40-58`) |
| Address pair retirement | `docs/edge-retire.md` "For edge operators" | Nothing found missing |

By scale, expected scenario, 10 ms `fsync`. Counts of people are the
model's; how often things break is not established, so this says what the
work is, not how many pages.

| Scale | The work |
| --- | --- |
| 10 servers (50 members) | Nothing routine. A restart drops 46 connections. The docs' three alerts and a daily backup are enough. On AWS or Azure the 100 GB allowance is already close (84.5 GiB sent) |
| 100 servers (500 members) | The first transfer bills on metered providers (72.69 USD on AWS). A restart cuts off 120 people mid-work (100 at 83 servers), so restarts want a window and an announcement; nothing in the product announces one. If a budget is set, past 84 servers a spent budget slows everyone below mean demand, so the budget and its alert need an owner. nginx at its default is past its limit (1,699 connections) |
| 1,000 servers (5,000 members) | A restart drops 4,647 connections and 1,200 people; 4 a month is 18,560 dropped connections. The model computes 107 s to recover if nothing piles up; writing 800 servers' reconnects takes 17 s, past the 10 s deadline, and the measured edge, with 1,000 servers online, did pile up and recovered in 100 to 106 s on a 10 ms disk. Abuse arrives by sign-up volume, and the operator has no per-account view. Transfer is 8.3 TiB a month: past every small included allowance except Hetzner's EU one. One person can still run it, but needs alert rules, a restore drill and a usage view that do not exist yet |
| 10,000 servers (50,000 members) | The database writer is 89.2% busy at peak on a 10 ms disk; memory 4.8 GiB of 5.6 usable; CPU 1.49 cores; the port passed at 6,053. 8,000 servers redialling is four times the 2,000 that did not recover within 3 minutes on 2 CPUs, and the updater would roll every release back. A lost host cuts off 50,000 people for the length of a rebuild. Transfer is 82.5 TiB a month: 79.75 EUR to 7,287.42 USD by provider. This is not one person on call with today's tooling: it needs a faster disk or fewer writes per connection, a restart that does not drop connections or does not stampede, per-tenant limits and metrics, and staged releases |

## Readings only the owner can take

None of these is in the repository. Each is read-only except the `fsync`
probe, which writes and deletes a 4 MB scratch file. They are for the
edge's operator on its host; this research did not and may not take them.
Metric names are from `cmd/aether-edge/metrics.go:287-400`.

| Unknown input | Reading | Model input it replaces |
| --- | --- | --- |
| Provider, host size, included transfer, port speed | The provider's console: plan name, vCPU, RAM, included traffic, price | `hosting_provider`, `threshold_host_ram_bytes`, `threshold_host_cores`, `threshold_port_bits_per_s` |
| `fsync` time of the disk under `edge.db` | On the host, against a scratch file in the data directory's file system, not `edge.db`: `dd if=/dev/zero of=<data dir>/fsync-probe bs=4k count=1000 oflag=dsync` and divide the time by 1000; then delete the probe | `fsync_seconds`; moves every disk row |
| All traffic inputs together | `aether_edge_egress_month_bytes` at a month's end (or `SELECT month, bytes FROM egress` on a backup copy) divided by `aether_edge_servers{state="claimed"}` | Bytes per claimed server per month; the scenarios predict 0.12 / 7.66 / 997 GiB. Places the hosted edge among them |
| Wire overhead | The provider's outbound traffic for a month over `aether_edge_egress_month_bytes` for the same month | `wire_overhead_factor` |
| Peak over mean | `rate(aether_edge_relayed_bytes_total[1m])`: its maximum over a month against its mean | `peak_to_mean_ratio` |
| Share online | `aether_edge_servers{state="claimed"}` over the line count of `aether-edge servers list` | `share_servers_online` |
| Unclaimed pressure | `aether_edge_servers{state="unclaimed"}` over time | How close the 10,000 cap is; whether anyone farms it |
| Connections per server at peak | Peak of `aether_edge_splices` plus `aether_edge_carried_connections`, over `aether_edge_servers{state="claimed"}`; `aether_edge_refusals_total{reason}` by reason | `ssh_conns_per_active_device`, `share_members_active_peak`, `share_devices_with_sync_daemon` (expected 4.8 per server) |
| Regional relays in use | `aether-edge relays list --json`; `aether_edge_carried_connections{relay}` over `aether_edge_splices`; `aether_edge_handoffs_total{relay}` | `share_ssh_bytes_on_regional_relays`, `regional_relay_hosts` |
| Connector load | `rate(aether_edge_connector_requests_total[1d])`; `aether_edge_mcp_waiting`; `aether_edge_refusals_total{reason="MCP connection limit"}` | `connector_calls_per_member_month` |
| Connection set-up rate | No series counts connections opened. Count `GET /v1/connect/` lines per second in the proxy's access log | `ssh_setups_per_active_member_hour` |
| Population | On a backup copy of `edge.db`: `SELECT count(*)` from `servers`, `directory_entries`, `accounts`, `devices` | `members_per_server`, `devices_per_member`; the account count also sets the sign-in scan |
| Sign-ins | `rate(aether_edge_device_logins_total[30d])` | `logins_per_device_month` |
| Egress budget | The `AETHER_EDGE_EGRESS_BUDGET` line of the Compose or env file; `aether_edge_throttled` history | `egress_budget_bytes`: whether the 256 KiB/s pace exists on the hosted edge and whether it was ever hit |
| Origin recording | Whether a retiring or retired address pair is configured (the edge's flags or env file; `docs/edge-retire.md`) | `edge_records_origins`: 2 or 3 committed writes per reconnect |
| Memory and CPU per connection in production | `docker stats --no-stream aether-edge` or `grep VmRSS /proc/<pid>/status`, with `aether_edge_splices` and `aether_edge_servers` at the same moment, twice at different loads | A check of the measured memory inputs on real traffic |
| Database size | `ls -l /var/lib/aether-edge/edge.db*` with the row counts above | A check of the `db_bytes_per_*` inputs |
| Restarts and their time | `journalctl -u aether-edge` or `docker logs aether-edge` for stop and start lines; `journalctl -u aether-edge-update` | `edge_restarts_per_month`, `restart_seconds` (placeholder) |
| How a real restart recovered | Journal lines of enrollments per second after the last restart, and how long until `aether_edge_servers{state="claimed"}` was back | `storm_recovered_online_servers`, `storm_failed_online_servers`: a production host with its own cores and disk |
| Server reconnects | Journal lines of enrollments per day over servers online | `server_reconnects_per_day` |
| Proxy in front | `docker ps`; `nginx -T \| grep worker_connections` | `threshold_proxy_connections` |
| Backups | `ls -l /var/lib/aether-edge/backups`; `systemctl list-timers`; the date of the last restore drill | `backup_interval_hours`, `host_rebuild_minutes` |
| Direct paths | Not on the edge. Servers know: tailnet members and links with `--addr` | `share_members_with_direct_path` |

`evidence/01-edge-as-built.md` ends with the same kind of list for the
as-built facts; the two overlap on purpose.

## Not established

- The five placeholders: edge memory per connector request and per
  relay-carried connection, CPU per connector call and per idle control
  connection, the edge's restart time.
- The restart between 1,000 and 2,000 servers online, whether more CPUs,
  a production disk or nginx in front move it, how a drain restart with
  the real agent's messages behaves, and a real agent binary (the
  harness copies only the owner report and a one-entry directory). The
  model's computed restart rows leave out the contention; where they
  disagree with the measurement, the measurement wins.
- Every traffic and population input is an assumption or built from
  synthetic measurements. No byte count of a real member's month exists in
  the repository.
- CPU per byte on a real NIC, and the TLS and copy cost of nginx in front.
  Measured CPU figures are loopback floors.
- Whether enrollment scales with cores: the model multiplies the one-core
  rate by 4; in the failing restart runs the edge used about 1 of its 2
  CPUs.
- The provider, host size, disk, proxy, budget, relays, backups and
  monitoring of the hosted edge.
- Google Cloud prices (pages did not fetch). AWS t4g and a 4 vCPU / 8 GiB
  AWS price. Fly.io's 4 CPU / 8 GB price. OVHcloud's currency and Public
  Cloud prices. Whether Hetzner pools included traffic across servers.
  Vultr's pooling and its extra 2 TB per account rest on a 2022 post.
- How nginx counts a proxied WebSocket against `worker_connections`.
- How often an edge host, a release or a regional relay fails. The model
  gives the size of each failure, not its frequency.
- Contention on the registry mutex (`internal/edge/relay/relay.go:188`)
  beyond 2,000 open splices; the model has no term for it.
