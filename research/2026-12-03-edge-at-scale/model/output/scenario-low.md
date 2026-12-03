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
