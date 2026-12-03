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
