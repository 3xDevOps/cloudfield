# Two-machine storm measurement

Measures how a product `aether-edge` binary recovers from a restart while many fake servers, and fake clients of those servers, reconnect. The edge runs on machine A; the load runs on machine B and reaches A over the private network. Results of the first session, against `origin/main` at `9e719b088148ec5cf4ccc2196d28e4219a8ae203`, are in [before.md](before.md); raw lines are in `out/before/` and `out/guardtime/`. The harness is the Go code under `measure/` behind the `edgescale` build tag (`azure.go` is the new command `lg`, `seedtpl` writes the starting database).

## What was built

- Edge under test: a second worktree of `origin/main` at `9e719b088`, `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath ./cmd/aether-edge`.
- Harness: `measure/*.go` copied into that worktree, `go build -trimpath -tags edgescale ./research/2026-12-03-edge-at-scale/measure/`, same flags. It links the store and protocol packages of the commit under test; the starting database is seeded with that commit's schema, so build the harness from the same commit as the edge when rerunning against a fixed edge.
- The edge binary is a path (`EDGE_BIN` in `/etc/edgescale.env` on A); nothing else changes between a before and an after run.

## Machines

| | A (edge) | B (load) |
| --- | --- | --- |
| Size | Standard_D2s_v4: 2 vCPUs, 7.7 GiB | Standard_D8s_v4: 8 vCPUs, 31 GiB |
| OS, kernel | Ubuntu 24.04 LTS, 7.0.0-1020-azure | same |
| Disk | Premium SSD data disk, 128 GiB, ext4, mounted for `edge.db` when the run says `data` | OS disk only |
| fsync (300 writes of 4 KiB, `measure/fsync.py`) | data disk p50 5.8 to 6.4 ms, p99 12 to 16 ms; tmpfs p50 0.0005 ms | not measured |

The D2s_v5 and D8s_v5 sizes asked for were refused (`SkuNotAvailable`, capacity restriction) in the resource group's region; the v4 sizes are the nearest that were available.

Limits set (`setup-a.sh`, `setup-b.sh`): `fs.file-max` and `fs.nr_open` 2,097,152, `net.core.somaxconn` 65,535, `net.ipv4.tcp_max_syn_backlog` 65,535 (A), `net.ipv4.ip_local_port_range` 1024 65535, `net.ipv4.tcp_tw_reuse` 1; `ulimit -n 1048576` in `edge-ctl.sh` (the edge) and `lg.sh` (the load). B's interface carries 128 secondary private addresses, assigned both in the cloud network configuration and with `ip addr add`; the load binds its connections across them.

## How the edge runs

TLS needs certificates the edge cannot get without the internet, so the edge runs as `aether-edge serve --proxy-listen <A>:8080 --trusted-proxies <subnet of B's addresses>` with the sign-in and relay origins `https://auth.example.test` and `https://relay.example.test` (never resolved) and a fake GitHub client id. Plain HTTP replaces the TLS listener, so TLS handshake cost is not measured. In this mode the edge counts its limit of 1,024 open connections per address block (`internal/edge/relay/forwarded.go`, `internal/edge/addrlimit`) on the `X-Forwarded-For` header, which `lg` sets to the source address each connection is bound to. A control channel and each client connection's data socket count, so a run holds up to `servers + 2 x clients` such connections: 128 addresses cover 131,072. The edge never contacts GitHub or any hosted edge.

Origins recorded: `edge-ctl.sh` serves a second pair (`https://auth2.example.test`, `https://relay2.example.test`) and marks the first retiring with `AETHER_EDGE_ORIGIN_PAIRS` and `AETHER_EDGE_RETIRING_PAIRS` (docs/edge.md, "Retiring an address pair"); the servers dial the retiring pair's relay host, so every enrollment records an origin.

## What one run does

1. `edge-ctl.sh populate`: copy the seeded database (built once per size by `edge-ctl.sh seed N`: N accounts, each owning one claimed server with a device token; tokens and server keys are derived from the index, so B needs no copy) to tmpfs on A and start the edge on it.
2. `lg` starts N fake servers (100 per second), each doing what the real agent does after `ready`: the owner report and a directory of `-members` entries (the real agent's messages). Then, 60 per second, `-clients-per-server` clients per server (4.8 means 4 or 5 alternating) connect through the real admission path (device token, `UseDevice` writes, reach record). This population runs on tmpfs on purpose, so the starting state is not itself the measurement.
3. After 62 s quiet (the agent's backoff resets after 60 s), A kills the edge (SIGKILL, or SIGTERM for `-mode term`), copies the database and its signing key to the disk under test (`-disk data` or `tmpfs`) and starts the edge again. `lg` takes time zero when the new edge answers `/healthz`.
4. For 300 s `lg` counts servers with a control channel and clients connected. Servers redial with the agent's backoff; clients redial after 1 s plus a random part that doubles to 30 s while connects fail. The real client does not redial: this is a stand-in for a person or agent rerunning ssh, and its parameters are an assumption.
5. One JSON line (`kind` `run`) per run with servers, members, clients per server, disk, origins recorded, restart kind, seconds to 90% and 100% of servers (or `not within limit`) and to all clients, enrollments refused (handshakes the edge answered with a status or close), control channels closed by the edge after the restart, client connects that failed by status, peak RSS, CPU seconds and peak descriptors of the edge (from `/proc` on A), the fsync time of the disk before the run, the edge's `/metrics`, whether the updater's rule (90% back within 120 s) would pass, and the CPU of B.
6. The edge is killed when its resident size passes 5.5 GiB (`RSS_GUARD_KB`), so a storm that never ends cannot take A down; the record says so (`edge_killed_by_rss_guard`, and `seconds_to_rss_guard_kill` from the second session on).

## Rerun

From a machine that can reach both: provision A and B in one network, copy `edge-ctl.sh`, `watch.sh`, `fsync.py`, the `aether-edge` under test and `edgescale` to `/opt/edgescale` on A, run `setup-a.sh <A private address> <subnet>` there, then `setup-b.sh <first secondary address> 128` on B with `edgescale`, `lg.sh` and `matrix.sh` in `/opt/edgescale`. B needs an ssh key authorized on A. Then on B:

```sh
EDGE_ADDR=<A private address> SRC_BASE=<first secondary address> EDGE_LABEL=<commit> OUT=$HOME/out/after sh /opt/edgescale/matrix.sh
python3 -I table.py out/after
```

`matrix.sh` runs the cells of [before.md](before.md), each twice (the drain cell once). A cell takes 3 to 25 minutes; the whole matrix took about 4.5 hours.

## Not done, or different

- No TLS, as above; the proxy mode's per-address counting stands in for the listener's.
- `edge.db` for the measured restart is copied from tmpfs to the disk under test after the first edge is killed; the populating edge never ran on the disk under test.
- Client redial behaviour is an assumption (step 4).
- The guard time is recorded only in the three reruns in `out/guardtime/`; the matrix runs were taken before it was added, so for them only "killed" is known. After a kill, CPU and descriptor counts are blank or partial.
- The edge's logs were not kept; counts of the main error kinds are in each record.
- Addresses, host names and ids are removed from the committed output (`<private-address>`, `<user>`).
