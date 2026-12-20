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
