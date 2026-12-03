# Edge restart storm, before the fix, on two cloud machines

Edge under test: `aether-edge` built from `origin/main` at `9e719b088148ec5cf4ccc2196d28e4219a8ae203`, linux/amd64, static. It does not include `f34f8bb62` (the first step 3 change) or anything after `9e719b088`. Rerun the same matrix against the fixed binary with the same harness (see [README.md](README.md)).

Each row is one run: servers enrolled and, where on, clients connected; 62 s of quiet; SIGKILL (`term` for the drain row) of the edge; the same database restarted on the disk named; watched for up to 300 s from the new edge answering `/healthz`. Origins were not recorded except where "Origins recorded" says yes. Machine A (edge) is 2 vCPUs and 8 GiB; the edge is killed by the harness when its resident size passes 5.5 GiB (column "Killed at RSS guard"), which protects the machine; after that kill no further server or client can return, so "Servers back at end" is 0 there. "To 90%" and "To 100%" count servers holding a control channel again, seconds from the edge listening. The updater's rule is the 90% of servers back within 120 s that `scripts/edge-update.sh` checks. Raw lines: `out/before/*.jsonl`.

| Servers | Members | Clients/server | edge.db | Origins recorded | Restart | Run | To 90% (s) | To 100% (s) | Servers back at end | To all clients (s) | Clients back at end | Enrollments refused | Control closed by edge | Client connect failures | Peak RSS (MiB) | Killed at RSS guard | CPU (s) | fsync p50 (ms) | Updater rule | Load machine CPU mean / peak |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1000 | 5 | off | data | no | kill | 1 | 17.6 | 27.2 | 1000 | - | - | 417 | 166 | 0 | 230 | no | 10.02 | 6.1 | pass | 1% / 4% |
| 1000 | 5 | off | data | no | kill | 2 | 17.3 | 27.0 | 1000 | - | - | 380 | 164 | 0 | 228 | no | 9.83 | 6.4 | pass | 1% / 4% |
| 2000 | 5 | off | data | no | kill | 1 | 42.4 | 73.1 | 2000 | - | - | 2639 | 709 | 0 | 458 | no | 31.00 | 6.2 | pass | 1% / 6% |
| 2000 | 5 | off | data | no | kill | 2 | 38.9 | 67.6 | 2000 | - | - | 2500 | 706 | 0 | 452 | no | 29.79 | 5.8 | pass | 1% / 7% |
| 5000 | 5 | off | data | no | kill | 1 | 260.0 | not within limit | 4993 | - | - | 3660 | 2058 | 0 | 3230 | no | 204.13 | 5.9 | fail | 2% / 16% |
| 5000 | 5 | off | data | no | kill | 2 | 261.5 | not within limit | 4996 | - | - | 3460 | 2052 | 0 | 3139 | no | 202.62 | 5.8 | fail | 2% / 14% |
| 10000 | 5 | off | data | no | kill | 1 | not within limit | not within limit | 0 | - | - | 0 | 143 | 0 | 5652 | yes |  | 5.8 | fail | 2% / 22% |
| 10000 | 5 | off | data | no | kill | 2 | not within limit | not within limit | 0 | - | - | 0 | 227 | 0 | 5666 | yes |  | 6.1 | fail | 2% / 28% |
| 1000 | 5 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 138 | not within limit | 53 of 4800 | 3096 | 524 | 56394 | 1773 | no | 262.50 | 5.8 | fail | 2% / 14% |
| 1000 | 5 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 251 | not within limit | 165 of 4800 | 2809 | 627 | 57481 | 1674 | no | 259.71 | 6.3 | fail | 2% / 12% |
| 2000 | 5 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 4 | 31 | 174424 | 5664 | yes |  | 5.9 | fail | 3% / 22% |
| 2000 | 5 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 1 | 18 | 169467 | 5634 | yes |  | 6.1 | fail | 3% / 25% |
| 5000 | 5 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 5 | 0 | 493763 | 5674 | yes |  | 5.9 | fail | 5% / 49% |
| 5000 | 5 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 0 | 5 | 490574 | 5782 | yes |  | 5.8 | fail | 6% / 48% |
| 10000 | 5 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 48000 | 0 | 0 | 1019283 | 5757 | yes |  | 5.9 | fail | 10% / 54% |
| 10000 | 5 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 48000 | 0 | 0 | 996718 | 5921 | yes |  | 6.0 | fail | 11% / 58% |
| 2000 | 50 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 0 | 19 | 168780 | 5637 | yes |  | 6.1 | fail | 3% / 22% |
| 2000 | 50 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 0 | 85 | 174926 | 5682 | yes |  | 5.8 | fail | 3% / 22% |
| 5000 | 50 | 4.8 | data | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 0 | 16 | 494145 | 5789 | yes |  | 5.8 | fail | 6% / 48% |
| 5000 | 50 | 4.8 | data | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 0 | 9 | 496735 | 5789 | yes |  | 6.0 | fail | 6% / 55% |
| 2000 | 5 | 4.8 | data | no | term | 1 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 2 | 45 | 176334 | 5725 | yes |  | 6.3 | fail | 3% / 21% |
| 2000 | 5 | 4.8 | data | yes | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 0 | 5 | 175358 | 5650 | yes |  | 6.0 | fail | 3% / 23% |
| 2000 | 5 | 4.8 | data | yes | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 0 | 11 | 177993 | 5643 | yes |  | 5.9 | fail | 4% / 27% |
| 2000 | 5 | 4.8 | tmpfs | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 0 | 12 | 176338 | 5672 | yes |  | 0.0 | fail | 3% / 24% |
| 2000 | 5 | 4.8 | tmpfs | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 9600 | 1 | 20 | 176194 | 5673 | yes |  | 0.0 | fail | 3% / 25% |
| 5000 | 5 | 4.8 | tmpfs | no | kill | 1 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 0 | 3 | 494933 | 5652 | yes |  | 0.0 | fail | 6% / 48% |
| 5000 | 5 | 4.8 | tmpfs | no | kill | 2 | not within limit | not within limit | 0 | not within limit | 0 of 24000 | 0 | 3 | 493668 | 5712 | yes |  | 0.0 | fail | 6% / 58% |

`edge.db` fsync (300 writes of 4 KiB, before each run): data disk p50 5.8 to 6.4 ms, p99 12 to 16 ms; tmpfs p50 0.0005 ms.

Edge CPU is the CPU-seconds of the restarted edge, blank where the guard killed it before it could be read. Load machine CPU is machine B's whole-machine busy fraction, mean over the watch and the highest one-second sample; it stayed far below saturation (at most 11% mean, 58% in a second in the matrix), so B was not the bottleneck.

When the guard fired, from three reruns of cells that hit it (`out/guardtime/`, same harness plus the kill time; seconds from the edge listening):

| Servers | Clients/server | Seconds to guard kill | Peak RSS (MiB) | Handshakes completed | Client connect failures |
| --- | --- | --- | --- | --- | --- |
| 10,000 | off | 103 | 5,645 | 452 | 0 |
| 2,000 | 4.8 | 75 | 5,662 | 13 | 174,033 |
| 5,000 | 4.8 | 27 | 5,862 | 0 | 496,237 |

## Reading

1. Without clients, edge.db on the data disk, 5 members: 1,000 servers are all back in 27 s and 2,000 in 68 to 73 s (the updater's rule passes); at 5,000 only 90% came back, at 260 s, and 4,993 and 4,996 of 5,000 at 300 s (the rule fails); at 10,000 none came back and the edge grew past 5.5 GiB in about 100 s.
2. With 4.8 clients per server redialing, recovery fails from 1,000 servers: at 300 s 138 and 251 servers and 53 and 165 of 4,800 clients were back; at 2,000, 5,000 and 10,000 the edge passed 5.5 GiB within 27 to 75 s and nothing came back, with 170,000 to over a million failed client connects, almost all `connection refused` after the guard killed the edge (the clients keep redialing); before the kill the failures were timeouts, `EOF` and HTTP 500 `internal error` (for example 16,225 timeouts, 6,475 `EOF` and 8,782 HTTP 500 at 2,000 servers).
3. The disk is not the cause: edge.db on tmpfs fails the same way at 2,000 and 5,000 with clients; 50 members instead of 5, origins recorded, and a drain restart at 2,000 with clients changed nothing visible, since all of them already fail.
4. After a guard kill the table shows a memory blow-up, not a 300 s plateau. Whether the edge would settle on a machine with more memory, or whether the clients' redial rate (a stand-in, see README) is what drives the growth, these runs do not say.
5. The clients-off failure at 5,000 and 10,000 is the pile of handshakes already seen in `evidence/02-measurements.md` section 6 (at 5,000: 3,458 enrollments refused with a store error, 1,929 control channels closed because the directory could not be stored, 31,378 handshake timeouts; at 10,000: 44,427 handshake timeouts and 69,985 `connection refused` once the edge was dead); the counts are in each record's `edge_metrics` and `failures_by_reason`.
