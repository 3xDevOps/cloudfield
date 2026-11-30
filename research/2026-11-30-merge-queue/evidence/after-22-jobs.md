# Queue runs at 22 jobs

Written by `scripts/after_shards.py`. #1348 and #1349 merged at 04:13Z and 04:16Z on 2026-11-30 and added three jobs to a queue run (two integration jobs became four, two dashboard-e2e shards three). Passing runs only; `CI gate` and `changes` left out of the job counts and waits. Minutes.

Runs created from 2026-11-30T04:16Z and finished when fetched: 31 (cancelled 7, failure 7, success 17); first 2026-11-30T04:16:06Z, last 2026-11-30T09:55:08Z.

| runs | passing | jobs a run (median) | run length | longest wait for a runner in the run | wait for a runner, every job | job-minutes a run (median) |
| --- | --- | --- | --- | --- | --- | --- |
| window to 2026-11-30T02:27Z | 132 | 18 | n=132 median 31.2 p90 39.4 max 94.3 | n=132 median 6.5 p90 17.4 max 71.9 | n=2427 median 1.2 p90 9.2 max 71.9 | 184 |
| of those, after #1339 evened the integration jobs (11-29 20:21Z) | 14 | 18 | n=14 median 22.8 p90 32.6 max 34.2 | n=14 median 4.4 p90 11.6 max 15.4 | n=252 median 0.3 p90 6.8 max 15.4 | 162 |
| since #1348 and #1349 | 17 | 21 | n=17 median 19.1 p90 30.0 max 33.5 | n=17 median 0.1 p90 0.2 max 5.4 | n=360 median 0.1 p90 0.1 max 5.4 | 183 |

One row per run since the change:

| run id | created | conclusion | jobs started | length | longest wait | last job to finish |
| --- | --- | --- | --- | --- | --- | --- |
| 46352162348 | 04:16 | success | 21 | 17.3 | 5.4 | suite / dashboard-e2e (3/3) |
| 46353341024 | 04:27 | failure | 21 | 14.3 | 0.1 | suite / integration (scheduler, other packages) |
| 46354083580 | 04:34 | cancelled | 21 | 8.4 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46354911779 | 04:42 | success | 21 | 15.6 | 0.1 | suite / windows-install / update (arm64, running aether.exe and desktop) |
| 46354913859 | 04:42 | success | 21 | 15.2 | 0.1 | build-and-test |
| 46356499618 | 04:57 | success | 21 | 19.1 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46357012485 | 05:02 | success | 21 | 17.5 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46360352793 | 05:33 | failure | 22 | 27.9 | 0.1 | suite / kvm / make test-kvm |
| 46361701475 | 05:45 | cancelled | 22 | 16.8 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46363493499 | 06:01 | success | 21 | 19.9 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46363495022 | 06:01 | success | 22 | 30.0 | 0.1 | suite / kvm / make test-kvm |
| 46365824179 | 06:22 | failure | 22 | 28.0 | 0.1 | suite / kvm / make test-kvm |
| 46367052221 | 06:32 | cancelled | 22 | 18.9 | 0.1 | suite / kvm / make test-kvm |
| 46369264905 | 06:50 | failure | 21 | 19.0 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46370895899 | 07:03 | cancelled | 21 | 6.9 | 0.1 | suite / dashboard-e2e (3/3) |
| 46371683888 | 07:10 | failure | 21 | 18.3 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46375427046 | 07:39 | success | 21 | 19.1 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46375429310 | 07:39 | cancelled | 21 | 41.1 | 0.1 | suite / dashboard-e2e (3/3) |
| 46377927624 | 07:59 | failure | 21 | 19.0 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46380612718 | 08:18 | cancelled | 21 | 2.9 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46380953139 | 08:21 | success | 21 | 18.9 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46380957460 | 08:21 | failure | 21 | 19.6 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46383752597 | 08:40 | cancelled | 22 | 1.0 | 0.1 | suite / kvm / make test-kvm |
| 46383834189 | 08:41 | success | 22 | 28.2 | 0.1 | suite / kvm / make test-kvm |
| 46383836092 | 08:41 | success | 22 | 33.5 | 0.2 | suite / kvm / make test-kvm |
| 46387998041 | 09:10 | success | 21 | 18.5 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46388788851 | 09:15 | success | 21 | 19.9 | 0.1 | suite / arm64 |
| 46390911647 | 09:28 | success | 21 | 19.4 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46392028698 | 09:35 | success | 21 | 18.7 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46394058715 | 09:48 | success | 21 | 20.2 | 0.1 | suite / integration (server-chaos, agents, smoke) |
| 46395054641 | 09:55 | success | 21 | 19.5 | 0.1 | suite / integration (server-chaos, agents, smoke) |
