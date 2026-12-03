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
