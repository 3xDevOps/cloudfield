# B2: heartbeat under load

Question (plan, "Heartbeat under load"): a host keeps a "control" SSH connection (heartbeats) and a
"bulk" one (images, packs). With a 4 GiB pack and a 1 GB image in transfer, is any heartbeat late by
more than a third of the 30 s grace period (10 s)?

**Verdict: TWO (separate connections) passes: max round trip 1.4 ms, nothing over 1 s or 10 s. ONE
(everything in one connection) also passed in this setup: max 71 ms, nothing over 1 s. This is one
fast private network; it does not show that ONE is safe on a slow or lossy link (not measured).**

## How measured

Scripts in `scripts/`; raw heartbeat logs and result files in `raw/`. All on two cloud machines in one
private network, <host> dialing <primary>, with a new SSH key made on <host> and admitted on <primary>
for user `cf`. No firewall rule, no `az`, `linkmon` untouched. Data files were deleted afterwards.

- Heartbeat (`hb.py`): one persistent `ssh <primary> cat`, a line every 2 s, every round trip logged
  with a timestamp. It never reconnects and waits up to 120 s, so a late answer is measured.
- Load (`run_case.py`): four streams at once as `ssh ... cat file > file`: <primary> to <host> of a
  4 GiB and a 1 GiB file, <host> to <primary> of another 4 GiB and 1 GiB file. All from
  `head -c N /dev/urandom` (incompressible). Heartbeat starts 10 s before and stops 10 s after.
- TWO: heartbeat on its own SSH connection; the four streams are channels of a second connection
  (ControlMaster). ONE: heartbeat and the four streams are channels of one connection.
  IDLE: heartbeat only, 120 s.
- Two load sizes. `two`/`one`: the four streams once (10 GiB moved, 14-22 s). `two-long`/`one-long`:
  the four streams repeated 6 times back to back (60 GiB, about 85-92 s), so the heartbeat sees
  sustained load. 3 runs each. Samples are counted only between first stream start and last stream end.
- Per-stream seconds in `result.json` of the first batch (`idle`, `one`, `two`) are wrong (a sequential
  wait inflates the faster streams); the table uses aggregate bytes over the load window.

## Results

Throughput is the sum of the streams in that direction over the load window (MB/s, 1e6 bytes).

| case | run | down MB/s | up MB/s | load s | hb n | p50 ms | p99 ms | max ms | >1 s | >10 s |
|---|---|---|---|---|---|---|---|---|---|---|
| idle | 1 | - | - | 120 | 60 | 1.1 | 236.4 | 236.4 | 0 | 0 |
| two | 1 | 388 | 388 | 14 | 7 | 0.6 | 0.8 | 0.8 | 0 | 0 |
| two | 2 | 394 | 394 | 14 | 7 | 0.7 | 1.4 | 1.4 | 0 | 0 |
| two | 3 | 385 | 385 | 14 | 7 | 0.5 | 1.3 | 1.3 | 0 | 0 |
| two-long | 1 | 378 | 378 | 85 | 43 | 0.4 | 1.1 | 1.1 | 0 | 0 |
| two-long | 2 | 372 | 372 | 87 | 44 | 0.5 | 1.2 | 1.2 | 0 | 0 |
| two-long | 3 | 377 | 377 | 85 | 43 | 0.6 | 1.2 | 1.2 | 0 | 0 |
| one | 1 | 247 | 247 | 22 | 11 | 1.2 | 40.0 | 40.0 | 0 | 0 |
| one | 2 | 256 | 256 | 21 | 11 | 1.1 | 2.4 | 2.4 | 0 | 0 |
| one | 3 | 383 | 383 | 14 | 7 | 1.7 | 3.5 | 3.5 | 0 | 0 |
| one-long | 1 | 348 | 348 | 92 | 47 | 1.3 | 32.7 | 32.7 | 0 | 0 |
| one-long | 2 | 370 | 370 | 87 | 44 | 1.3 | 71.3 | 71.3 | 0 | 0 |
| one-long | 3 | 379 | 379 | 85 | 43 | 1.4 | 17.8 | 17.8 | 0 | 0 |

p99 equals max where n is small (under 100 samples). The idle max (236 ms) is the first sample, which
includes the SSH connection setup of the heartbeat's own connection; it is not a late heartbeat.

## Reading it

- TWO against the 10 s limit: pass. Worst heartbeat over 6 loaded runs: 1.4 ms, at ~380 MB/s each way.
- ONE: heartbeats stay in single or double-digit milliseconds, worst 71 ms (about 50 times the TWO
  worst, 60 times its idle median), with the link saturated both ways. OpenSSH multiplexes channels
  with per-channel windows, and here the link was never the bottleneck, so a heartbeat never queued
  behind bulk data for long. This does not show that two connections are needed on a fast network.
- Not measured: a slow or lossy link. Where bulk data fills the pipe (a few Mbit/s, a WAN with
  bufferbloat), ONE's heartbeat shares one TCP stream and its send queue with the bulk channels, so its
  lateness is expected to grow; TWO still shares the network path but not the TCP stream and window.
  Neither claim is tested here. Deciding on two connections needs a run with the bulk direction
  rate-limited (for example `tc` on a dedicated port), which was out of scope.
- Also not measured: disk contention on <primary> beyond this load, many hosts at once, packet loss,
  and a heartbeat that is itself a real server RPC rather than `cat`.

## Slow link

Same question as above on a rate-limited, delayed link, where one connection versus two is decided.
The first-pass verdict above ("ONE passed") holds only for the fast network; the slow profiles below
change it.

### How measured

Scripts in `scripts/slow/`, raw files in `raw/slow/`. Port 22 and every existing unit were untouched.
- A second `sshd` on port 2222 on <primary>, bound to its private address (`systemd-run --unit=spike-b2-sshd`),
  same authorized key as before. All heartbeat and load traffic uses port 2222.
- `shape.sh` on both machines, on `eth0`: an `htb` root whose default class is unlimited; a filter sends
  only packets to <primary>:2222 (on <host>) and only packets from local port 2222 to <host> (on <primary>)
  into a class with `tbf` (rate limit; the queue is `netem`'s `limit`, about 100 ms of data plus the delay) and
  `netem` (delay, loss). Both directions are limited the same way, so delay and loss apply per direction
  (profile c: 1% loss each way, round trip 100 ms).
- The `linkmon` log was not affected: during the whole slow run (68 minute lines) its p50 stayed at or
  below 1.12 ms, its worst round trip was 4.0 ms and `over_1s` was 0 in every line
  (`raw/slow/linkmon-during.txt`; the fast-network lines before it read 1.2 to 1.7 ms).
- Heartbeat as before (`hb.py`, a line every 2 s, never reconnects). Load: four streams at once of
  incompressible data (`urandom`, nothing on disk), a "pack" and an "image" stream (3/4 and 1/4 of the bytes)
  in each direction, sized to last 180 s at the nominal rate per direction. IDLE 60 s; ONE and TWO twice each,
  interleaved (ONE heartbeat shares the connection with the streams, TWO has its own connection).
  Heartbeat starts 10 s before the load and stops 10 s after; samples are counted inside the load window.
- The heartbeat sends the next line only after the previous answer, so a slow answer also lowers `hb n`.

### Results

Throughput is bytes in that direction over the load window, in Mbit/s. "load s" is the real duration.

| profile | case | run | down Mbit/s | up Mbit/s | load s | hb n | p50 ms | p99 ms | max ms | >1 s | >10 s |
|---|---|---|---|---|---|---|---|---|---|---|---|
| a 100 Mbit/s, 10 ms each way | IDLE | 1 | - | - | 60 | 30 | 20.9 | 454.3 | 454.3 | 0 | 0 |
| a | ONE | 1 | 94.08 | 94.08 | 191 | 96 | 179.3 | 397.7 | 397.7 | 0 | 0 |
| a | ONE | 2 | 93.98 | 93.98 | 192 | 96 | 179.1 | 401.6 | 401.6 | 0 | 0 |
| a | TWO | 1 | 92.72 | 92.72 | 194 | 98 | 176.8 | 237.4 | 237.4 | 0 | 0 |
| a | TWO | 2 | 92.82 | 92.82 | 194 | 97 | 178.8 | 231.9 | 231.9 | 0 | 0 |
| b 20 Mbit/s, 20 ms each way | IDLE | 1 | - | - | 60 | 30 | 41.1 | 699.0 | 699.0 | 0 | 0 |
| b | ONE | 1 | 18.04 | 18.04 | 200 | 100 | 1062.6 | 1782.5 | 1782.5 | 52 | 0 |
| b | ONE | 2 | 18.02 | 18.02 | 200 | 100 | 1041.4 | 1737.3 | 1737.3 | 52 | 0 |
| b | TWO | 1 | 17.88 | 17.88 | 201 | 101 | 164.6 | 230.7 | 230.8 | 0 | 0 |
| b | TWO | 2 | 17.85 | 17.85 | 202 | 101 | 164.3 | 216.8 | 217.3 | 0 | 0 |
| c 5 Mbit/s, 50 ms each way, 1% loss | IDLE | 1 | - | - | 60 | 30 | 101.0 | 1789.1 | 1789.1 | 1 | 0 |
| c | ONE | 1 | 1.77 | 1.77 | 507 | 94 | 5980.7 | 8503.0 | 8503.0 | 92 | 0 |
| c | ONE | 2 | 1.76 | 1.76 | 511 | 67 | 7928.8 | 12009.1 | 12009.1 | 65 | 9 |
| c | TWO | 1 | 1.76 | 1.76 | 512 | 257 | 100.7 | 404.5 | 408.8 | 0 | 0 |
| c | TWO | 2 | 1.74 | 1.74 | 518 | 259 | 100.8 | 407.4 | 497.3 | 0 | 0 |

p99 equals max where n is under 100. The first IDLE sample of each profile includes connection setup
(the p99/max of IDLE is that sample), not a late heartbeat. Profile c's load lasted about 510 s, not 180 s:
with 1% loss each way and a 100 ms round trip TCP reached only 1.75 Mbit/s per direction of the 5 Mbit/s,
so the same bytes took about 2.8 times longer (the stream sizes were fixed from the nominal rate).

### Reading it

- Profile a (100 Mbit/s): ONE and TWO both pass. Under load both have a median near 178 ms against 21 ms
  idle, because the load fills the shaped queue (about 100 ms each way) that both connections share.
  ONE worst 402 ms, TWO worst 237 ms. Nothing over 1 s.
- Profile b (20 Mbit/s): ONE passes the 10 s limit but not comfortably: median 1.04 to 1.06 s,
  worst 1.78 s, 52 of 100 heartbeats over 1 s. TWO: median 164 ms, worst 231 ms (run 1 230.8, run 2 217.3), none over 1 s.
- Profile c (5 Mbit/s, loss): ONE fails the 10 s limit in run 2 (worst 12.0 s, 9 heartbeats over 10 s) and
  is near it in run 1 (worst 8.5 s); median 6 to 8 s and 92 of 94 and 65 of 67 heartbeats over 1 s. TWO
  stayed at median 101 ms (the round trip), worst 498 ms, none over 1 s.
- So ONE against TWO: on a fast link ONE is enough; as the link slows, ONE's heartbeat grows with the
  bulk data queued in the one connection and crosses 10 s at 5 Mbit/s with loss, while TWO's stays within
  a few hundred ms of the idle value. Two connections are needed for a host on a slow link.
- Limits of this measurement: two runs per case; one fixed queue depth (about 100 ms of data), which
  is what keeps TWO low here (TWO shares the shaped path, but its heartbeat is a trickle that waits only for
  the queue), a real WAN buffer may be deeper; loss is random (netem), not bursty; the heartbeat is `cat`,
  not a server RPC; the OpenSSH `ServerAlive*` options in the load script (5 s x 6) never fired, no
  connection dropped (no `timeout` or `closed` lines).
- Aborted first attempt: the first launch of the driver (as a user unit) was killed when my SSH session ended
  about a minute in and left the profile a shaping on for about 10 minutes (04:13 to 04:23 UTC, port 2222 only).
  I removed it, deleted its partial output, and re-ran everything; no number above comes from it.

### Cleanup

The driver removed the tc rules after each profile. After the run: `tc qdisc show dev eth0` on <host> and
<primary> show only the default `mq` root with its `fq_codel` children (no `htb`, `tbf` or `netem`);
`spike-b2-sshd` stopped (inactive, nothing listens on 2222 on either machine); no data files existed
(the load used `urandom` streams and wrote nothing to disk; `/var/lib/aether/spike-b2` is gone).
