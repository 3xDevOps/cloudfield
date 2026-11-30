# Queue runs at 22 jobs

Written by `scripts/after_shards.py`. #1348 and #1349 merged at 04:13Z and 04:16Z on 2026-11-30 and added three jobs to a queue run (two integration jobs became four, two dashboard-e2e shards three). Passing runs only; `CI gate` and `changes` left out of the job counts and waits. Minutes.

Runs created from 2026-11-30T04:16Z and finished when fetched: 11 (cancelled 2, failure 2, success 7); first 2026-11-30T04:16:06Z, last 2026-11-30T06:01:44Z.

| runs | passing | jobs a run (median) | run length | longest wait for a runner in the run | wait for a runner, every job | job-minutes a run (median) |
| --- | --- | --- | --- | --- | --- | --- |
| window to 2026-11-30T02:27Z | 132 | 18 | n=132 median 31.2 p90 39.4 max 94.3 | n=132 median 6.5 p90 17.4 max 71.9 | n=2427 median 1.2 p90 9.2 max 71.9 | 184 |
| of those, after #1339 evened the integration jobs (11-29 20:21Z) | 14 | 18 | n=14 median 22.8 p90 32.6 max 34.2 | n=14 median 4.4 p90 11.6 max 15.4 | n=252 median 0.3 p90 6.8 max 15.4 | 162 |
| since #1348 and #1349 | 7 | 21 | n=7 median 17.5 p90 30.0 max 30.0 | n=7 median 0.1 p90 5.4 max 5.4 | n=148 median 0.1 p90 2.8 max 5.4 | 181 |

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
