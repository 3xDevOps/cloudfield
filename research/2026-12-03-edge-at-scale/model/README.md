# Edge growth and cost model

A calculator for the load, cost and failure numbers of the Cloudfield edge
(`docs/edge.md`) at a given number of servers. It needs Python 3 and nothing
else. It measures nothing: every number it prints follows from
`assumptions.json`.

| File | What it is |
| --- | --- |
| `assumptions.json` | Every input: value, unit, meaning, source |
| `model.py` | The model. Reads the inputs, prints Markdown tables |
| `paste_output.py` | Runs the model and pastes its output into `../evidence/03-growth-model.md` |
| `output/` | The output of each run pasted there |
| `sources-prices.md` | Vendor prices as read on 2026-12-03, with URL and quote |
| `sources-traffic.md` | Traffic figures: this repository's measurements and published ones |

## Run it

```sh
cd research/2026-12-03-edge-at-scale/model
python3 model.py --check                 # self-test: 40 hand-computed values
python3 model.py                         # the expected scenario
python3 model.py --scenario high         # or low
python3 model.py --hurts                 # where each resource first hurts, all scenarios
python3 model.py my-assumptions.json     # another inputs file
```

For demand inputs `low` is light use. For capacity inputs `low` is the
favourable end of the measured range and `high` the unfavourable end, so
`low` and `high` are corner bounds, not a likely range.

## Change a number

For one run, override an input by name. The override holds in every
scenario, also in the side-by-side table:

```sh
python3 model.py --set members_per_server=40
python3 model.py --set share_ssh_bytes_on_regional_relays=0.5 --set regional_relay_hosts=3
python3 model.py --scenario high --set mem_bytes_per_spliced_conn=150000
```

For good, edit `assumptions.json`:

- An input under `inputs` has either `value`, or `low`, `expected` and
  `high`. `--scenario` picks among the three; an input with `value` is the
  same in every scenario.
- `scales_servers.value` is the list of server counts the tables have
  columns for.
- `hosting_provider.value` names the preset under `providers` that hosts
  the edge. It is `not established` until the owner says; the model then
  lists every preset.
- A preset under `providers` has the monthly price of one host
  (`vm_month`), the outbound transfer it includes (`included_gb`, and
  `included_scope`: `host`, `pooled` or `account`) and the price tiers past
  it (`tiers`: GB in the tier or `null` for the rest, then the price per
  GB). `status: "not established"` prints as that.
- Inputs whose name starts with `threshold_` are the limits the last table
  solves for: host RAM, cores, open files, port speed.

Update `source` when you change a value. After a change, refresh the
write-up:

```sh
python3 model.py --check && python3 paste_output.py
```

## Placeholders

Inputs with `"placeholder": true` are numbers nobody has measured. The
model prints their names above the tables and marks the rows that depend
on them with (P). Each input's `confidence` says measured, extrapolated,
estimate, from code, assumption or choice.

## What the model does

All in `compute()` in `model.py`.

- **People.** Members = servers x members per server. Devices = members x
  devices per member. Control connections = servers x share online.
- **Connections.** Per server at peak: active members x devices in use x
  connections per device, plus one per device that is on and runs the sync
  daemon. The result is cut at 48, the coded limit per server.
- **Bytes.** Per activity: members x hours (or operations) per month x
  bytes per hour (or per operation). Regional relays take their share of
  SSH bytes; connector calls always stay on the edge.
- **Peak rates.** The month's mean times `peak_to_mean_ratio`.
- **Memory.** Process RSS plus kernel socket memory: per control
  connection, per idle spliced connection, and per streaming one for the
  share of splices moving bulk data.
- **CPU.** Interactive bytes at the 1 KiB-write cost, bulk bytes (git,
  file transfer) at the 32 KiB-write cost, plus set-ups.
- **Cost.** Per preset: one host for the edge and one per regional relay,
  plus outbound transfer past the allowance. It prices the transfer; it
  does not size the fleet. Where the CPU or memory row says one host is not
  enough, the cost row is too low by the extra hosts.
- **edge.db.** One writer; each committed write takes `fsync_seconds` plus
  `sqlite_write_overhead_seconds`, one at a time. Committed writes per
  event: 2 per SSH connection opened, 14 per `cloudfield login`, 1 per API
  call, and 2 per reconnect of a claimed server (`TransferOwner` and
  `ReplaceDirectory`; `EnrollServer` commits nothing), 3 when the edge
  records origins (`edge_records_origins`). Each browser sign-in holds
  the writer 0.6 µs per account for its scan.
- **Restart.** Demand: when servers dial again, simulated from the agent's
  backoff (`internal/edge/agent/agent.go:192-223`) for 20,000 servers with
  a fixed seed. Supply, computed: enrollments per second, the smaller of
  the CPU and the disk. A failed edge host drops every connection;
  recovery is the restart, the enrollments and the clients' set-ups,
  assuming nothing piles up. Measured beside it: the restart that
  recovered (`storm_recovered_online_servers`, 1,000 online) and the one
  that did not (`storm_failed_online_servers`, 2,000), on 2 CPUs. Where
  the computed rows say more, the measurement wins.
- **Measured ranges.** A threshold given as a pair (recovered, failed)
  prints as a range of servers claimed: the first count recovered, the
  second did not, and between was not measured.
- **Thresholds.** For each resource, the server count at which it reaches
  its threshold, found by bisection on the model itself, at
  `fsync_seconds` and again at `fsync_alt_seconds`.
