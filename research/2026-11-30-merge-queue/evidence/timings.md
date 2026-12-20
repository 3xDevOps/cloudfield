# Timings of the merge queue, 2026-11-27 to 2026-11-30

Written by `scripts/analyze.py` from `data/`. Runs created 2026-11-27T00:21Z to 2026-11-30T02:27Z. `before` and `after` split at 2026-11-29T22:09Z, when the queue began to drop a failed entry alone. Minutes; p90 is nearest rank.

## 1. Runs

`a job failed`: runs with at least one failed job other than `CI gate`, whatever the run's conclusion; a run cancelled after a job failed counts here.

| period | runs | success | failure | cancelled | of those, a job had failed | in progress | a job failed, of finished runs |
| --- | --- | --- | --- | --- | --- | --- | --- |
| before | 254 | 125 | 76 | 53 | 20 | 0 | 96 of 254 (38%) |
| after | 11 | 7 | 0 | 2 | 1 | 2 | 1 of 9 (11%) |

## 2. Length of a successful run and the job that ends it

Length: run `created_at` to the latest job `completed_at` (the `CI gate` job excluded from 'ends it'). `without ready jobs`: the same run if the two integration jobs and the two dashboard end-to-end shards, which #1342 now runs when a pull request is marked ready, were not in the queue run. `without suite`: if no `suite / ...` job were.

- before: length n=125 median 32.1 p90 42.3 max 108.0; without ready jobs n=125 median 22.9 p90 31.3 max 92.8; without suite n=125 median 15.2 p90 29.6 max 92.8
  - last job to finish: suite / integration (server-rest, browser) 72, suite / integration (server-flows, scheduler, rest, agents, smoke) 36, suite / kvm / make test-kvm 9, suite / dashboard-e2e (2/2) 6, suite / dashboard-e2e (1/2) 2
- after: length n=7 median 22.2 p90 34.3 max 34.3; without ready jobs n=7 median 16.9 p90 28.6 max 28.6; without suite n=7 median 15.3 p90 28.6 max 28.6
  - last job to finish: suite / integration (server-rest, browser) 5, suite / integration (server-flows, scheduler, rest, agents, smoke) 2

| job | period | ran (success) | runtime | wait for a runner |
| --- | --- | --- | --- | --- |
| CI gate | before | 125 | n=125 median 0.1 p90 0.1 max 0.1 | n=125 median 0.1 p90 3.5 max 13.7 |
| CI gate | after | 7 | n=7 median 0.1 p90 0.1 max 0.1 | n=7 median 0.1 p90 0.2 max 0.2 |
| audit | before | 248 | n=248 median 0.1 p90 0.1 max 0.2 | n=248 median 0.1 p90 11.8 max 48.8 |
| audit | after | 9 | n=9 median 0.1 p90 0.1 max 0.1 | n=9 median 0.1 p90 15.3 max 15.3 |
| build-and-test | before | 190 | n=190 median 11.9 p90 15.1 max 17.2 | n=190 median 0.3 p90 9.7 max 71.9 |
| build-and-test | after | 7 | n=7 median 14.4 p90 16.8 max 16.8 | n=7 median 0.2 p90 13.6 max 13.6 |
| changes | before | 250 | n=250 median 0.1 p90 0.2 max 0.3 | n=250 median 0.1 p90 2.2 max 10.3 |
| changes | after | 9 | n=9 median 0.1 p90 0.2 max 0.2 | n=9 median 0.1 p90 2.2 max 2.2 |
| dashboard | before | 223 | n=223 median 10.4 p90 13.9 max 14.9 | n=223 median 0.2 p90 11.6 max 69.0 |
| dashboard | after | 8 | n=8 median 5.3 p90 7.6 max 7.6 | n=8 median 0.1 p90 14.9 max 14.9 |
| lint | before | 221 | n=221 median 6.4 p90 8.2 max 9.6 | n=221 median 0.1 p90 10.9 max 70.3 |
| lint | after | 8 | n=8 median 7.4 p90 8.6 max 8.6 | n=8 median 0.1 p90 11.6 max 11.6 |
| store-tests | before | 240 | n=240 median 4.5 p90 5.5 max 6.0 | n=240 median 0.2 p90 10.8 max 65.8 |
| store-tests | after | 9 | n=9 median 4.5 p90 5.5 max 5.5 | n=9 median 0.1 p90 14.2 max 14.2 |
| suite / arm64 | before | 241 | n=241 median 2.8 p90 3.3 max 4.0 | n=241 median 0.5 p90 6.0 max 22.3 |
| suite / arm64 | after | 9 | n=9 median 2.6 p90 2.8 max 2.8 | n=9 median 0.1 p90 10.6 max 10.6 |
| suite / dashboard-e2e (1/2) | before | 222 | n=222 median 15.2 p90 16.6 max 28.3 | n=222 median 2.2 p90 12.8 max 64.5 |
| suite / dashboard-e2e (1/2) | after | 7 | n=7 median 14.6 p90 18.3 max 18.3 | n=7 median 3.5 p90 13.3 max 13.3 |
| suite / dashboard-e2e (2/2) | before | 202 | n=202 median 19.2 p90 20.7 max 32.7 | n=202 median 3.0 p90 13.8 max 26.1 |
| suite / dashboard-e2e (2/2) | after | 7 | n=7 median 15.7 p90 17.5 max 17.5 | n=7 median 2.7 p90 9.9 max 9.9 |
| suite / edge-image / build and smoke (arm64) | before | 244 | n=244 median 1.0 p90 1.2 max 1.7 | n=244 median 1.3 p90 5.7 max 14.1 |
| suite / edge-image / build and smoke (arm64) | after | 9 | n=9 median 0.9 p90 1.0 max 1.0 | n=9 median 0.8 p90 8.8 max 8.8 |
| suite / edge-image / build, smoke and upgrade (amd64) | before | 234 | n=234 median 4.9 p90 5.8 max 7.2 | n=234 median 1.8 p90 7.3 max 21.1 |
| suite / edge-image / build, smoke and upgrade (amd64) | after | 8 | n=8 median 4.9 p90 6.0 max 6.0 | n=8 median 1.3 p90 14.0 max 14.0 |
| suite / integration (server-flows, scheduler, rest, agents, smoke) | before | 191 | n=191 median 23.4 p90 26.1 max 28.3 | n=191 median 1.7 p90 12.2 max 45.9 |
| suite / integration (server-flows, scheduler, rest, agents, smoke) | after | 7 | n=7 median 19.6 p90 21.6 max 21.6 | n=7 median 0.3 p90 15.4 max 15.4 |
| suite / integration (server-rest, browser) | before | 203 | n=203 median 26.1 p90 30.1 max 31.8 | n=203 median 2.2 p90 11.8 max 57.5 |
| suite / integration (server-rest, browser) | after | 7 | n=7 median 20.7 p90 21.7 max 21.7 | n=7 median 0.5 p90 13.4 max 13.4 |
| suite / kvm / make test-kvm | before | 87 | n=87 median 23.3 p90 26.1 max 28.6 | n=87 median 1.9 p90 6.9 max 22.2 |
| suite / release-build (binaries, desktop, android) | before | 231 | n=231 median 6.7 p90 7.5 max 16.7 | n=231 median 3.0 p90 12.9 max 48.8 |
| suite / release-build (binaries, desktop, android) | after | 8 | n=8 median 7.0 p90 7.5 max 7.5 | n=8 median 0.2 p90 9.2 max 9.2 |
| suite / windows | before | 212 | n=212 median 4.0 p90 4.5 max 6.3 | n=212 median 0.4 p90 3.9 max 12.2 |
| suite / windows | after | 8 | n=8 median 4.1 p90 4.2 max 4.2 | n=8 median 0.2 p90 3.8 max 3.8 |
| suite / windows-install / install (powershell, Node on PATH, desktop zip) | before | 231 | n=231 median 7.7 p90 8.6 max 12.0 | n=231 median 1.5 p90 7.7 max 28.6 |
| suite / windows-install / install (powershell, Node on PATH, desktop zip) | after | 8 | n=8 median 7.2 p90 8.4 max 8.4 | n=8 median 0.1 p90 5.5 max 5.5 |
| suite / windows-install / install (pwsh, Node downloaded, desktop source) | before | 236 | n=236 median 7.4 p90 8.4 max 13.6 | n=236 median 1.8 p90 6.4 max 17.2 |
| suite / windows-install / install (pwsh, Node downloaded, desktop source) | after | 8 | n=8 median 7.0 p90 7.8 max 7.8 | n=8 median 0.2 p90 7.4 max 7.4 |
| suite / windows-install / update (amd64, running aether.exe and desktop) | before | 220 | n=220 median 13.1 p90 14.2 max 15.9 | n=220 median 1.9 p90 6.8 max 19.1 |
| suite / windows-install / update (amd64, running aether.exe and desktop) | after | 7 | n=7 median 13.2 p90 13.9 max 13.9 | n=7 median 0.1 p90 2.3 max 2.3 |
| suite / windows-install / update (arm64, running aether.exe and desktop) | before | 222 | n=222 median 13.9 p90 15.3 max 17.1 | n=222 median 1.0 p90 5.4 max 11.6 |
| suite / windows-install / update (arm64, running aether.exe and desktop) | after | 8 | n=8 median 13.5 p90 14.9 max 14.9 | n=8 median 0.1 p90 4.3 max 4.3 |

## 3. Waiting for a runner, by hour

Per job that started (success or failure, `CI gate` and `changes` excluded): `started_at - created_at`. A job is created when its `needs` are met, so this is time with no runner. Hours with a p90 of 2 minutes or more are listed; the others had less.

| hour (UTC) | jobs | wait | longest-waiting job |
| --- | --- | --- | --- |
| 11-27 00:00 | 60 | n=60 median 0.2 p90 7.2 max 10.0 | suite / kvm / make test-kvm |
| 11-27 01:00 | 87 | n=87 median 2.1 p90 14.1 max 18.5 | suite / dashboard-e2e (2/2) |
| 11-27 02:00 | 43 | n=43 median 2.6 p90 13.8 max 16.4 | suite / dashboard-e2e (2/2) |
| 11-27 03:00 | 74 | n=74 median 4.7 p90 16.0 max 19.8 | suite / dashboard-e2e (2/2) |
| 11-27 04:00 | 58 | n=58 median 0.4 p90 4.4 max 8.2 | suite / edge-image / build and smoke (arm64) |
| 11-27 05:00 | 38 | n=38 median 0.1 p90 3.8 max 4.9 | suite / windows-install / install (pwsh, Node downloaded, desktop source) |
| 11-27 07:00 | 18 | n=18 median 0.1 p90 3.7 max 4.4 | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 11-27 08:00 | 77 | n=77 median 0.3 p90 4.8 max 7.9 | suite / integration (server-rest, browser) |
| 11-27 09:00 | 53 | n=53 median 0.1 p90 9.8 max 14.5 | suite / dashboard-e2e (2/2) |
| 11-27 10:00 | 36 | n=36 median 4.9 p90 17.8 max 20.9 | suite / dashboard-e2e (1/2) |
| 11-27 11:00 | 49 | n=49 median 4.4 p90 24.4 max 34.4 | audit |
| 11-27 12:00 | 39 | n=39 median 18.0 p90 65.8 max 71.9 | build-and-test |
| 11-27 13:00 | 2 | n=2 median 2.7 p90 3.9 max 3.9 | suite / windows |
| 11-27 14:00 | 73 | n=73 median 5.1 p90 19.4 max 22.9 | store-tests |
| 11-27 15:00 | 55 | n=55 median 0.2 p90 9.1 max 13.9 | suite / release-build (binaries, desktop, android) |
| 11-27 16:00 | 70 | n=70 median 0.1 p90 5.8 max 7.4 | audit |
| 11-27 17:00 | 74 | n=74 median 1.0 p90 9.9 max 14.3 | build-and-test |
| 11-27 18:00 | 75 | n=75 median 0.1 p90 3.2 max 7.9 | suite / release-build (binaries, desktop, android) |
| 11-27 19:00 | 95 | n=95 median 0.1 p90 3.8 max 6.8 | suite / edge-image / build and smoke (arm64) |
| 11-27 20:00 | 41 | n=41 median 0.3 p90 5.6 max 8.1 | suite / dashboard-e2e (2/2) |
| 11-27 21:00 | 53 | n=53 median 6.2 p90 19.4 max 24.3 | suite / dashboard-e2e (1/2) |
| 11-27 22:00 | 52 | n=52 median 5.2 p90 14.7 max 17.8 | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 11-27 23:00 | 78 | n=78 median 0.4 p90 6.4 max 11.8 | suite / dashboard-e2e (1/2) |
| 11-28 00:00 | 71 | n=71 median 0.3 p90 4.2 max 12.8 | store-tests |
| 11-28 01:00 | 93 | n=93 median 5.9 p90 19.9 max 28.6 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-28 02:00 | 38 | n=38 median 1.9 p90 10.4 max 12.7 | lint |
| 11-28 03:00 | 76 | n=76 median 5.2 p90 19.1 max 24.6 | suite / release-build (binaries, desktop, android) |
| 11-28 05:00 | 73 | n=73 median 3.0 p90 8.6 max 15.3 | dashboard |
| 11-28 06:00 | 73 | n=73 median 0.2 p90 3.7 max 5.2 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-28 07:00 | 75 | n=75 median 0.4 p90 11.0 max 14.5 | suite / arm64 |
| 11-28 08:00 | 73 | n=73 median 0.9 p90 6.0 max 9.6 | suite / release-build (binaries, desktop, android) |
| 11-28 09:00 | 76 | n=76 median 0.3 p90 6.1 max 7.1 | suite / dashboard-e2e (2/2) |
| 11-28 10:00 | 76 | n=76 median 1.9 p90 5.6 max 7.8 | suite / integration (server-rest, browser) |
| 11-28 11:00 | 74 | n=74 median 0.1 p90 2.4 max 5.7 | suite / windows-install / update (arm64, running aether.exe and desktop) |
| 11-28 12:00 | 74 | n=74 median 0.3 p90 6.2 max 11.3 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-28 13:00 | 72 | n=72 median 0.1 p90 9.4 max 18.3 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-28 14:00 | 91 | n=91 median 1.2 p90 8.8 max 13.7 | suite / dashboard-e2e (2/2) |
| 11-28 15:00 | 39 | n=39 median 0.1 p90 2.7 max 4.5 | suite / windows |
| 11-28 16:00 | 55 | n=55 median 0.1 p90 4.4 max 6.1 | suite / dashboard-e2e (1/2) |
| 11-28 17:00 | 39 | n=39 median 3.2 p90 9.4 max 13.4 | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 11-28 18:00 | 76 | n=76 median 0.3 p90 7.3 max 11.4 | suite / release-build (binaries, desktop, android) |
| 11-28 19:00 | 74 | n=74 median 1.1 p90 4.3 max 7.1 | suite / release-build (binaries, desktop, android) |
| 11-28 20:00 | 57 | n=57 median 0.1 p90 5.5 max 8.0 | suite / edge-image / build and smoke (arm64) |
| 11-28 21:00 | 52 | n=52 median 0.1 p90 4.8 max 7.7 | dashboard |
| 11-28 22:00 | 57 | n=57 median 0.3 p90 5.9 max 8.7 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-28 23:00 | 57 | n=57 median 0.3 p90 6.0 max 10.8 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-29 00:00 | 37 | n=37 median 2.3 p90 24.0 max 26.7 | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 11-29 01:00 | 64 | n=64 median 2.5 p90 7.4 max 9.7 | suite / release-build (binaries, desktop, android) |
| 11-29 02:00 | 72 | n=72 median 4.2 p90 8.6 max 10.3 | suite / integration (server-rest, browser) |
| 11-29 03:00 | 52 | n=52 median 0.1 p90 3.4 max 5.9 | suite / arm64 |
| 11-29 04:00 | 73 | n=73 median 0.2 p90 6.2 max 8.9 | suite / integration (server-rest, browser) |
| 11-29 05:00 | 89 | n=89 median 0.4 p90 7.4 max 12.9 | suite / release-build (binaries, desktop, android) |
| 11-29 06:00 | 54 | n=54 median 2.5 p90 12.2 max 15.0 | suite / edge-image / build, smoke and upgrade (amd64) |
| 11-29 07:00 | 36 | n=36 median 0.1 p90 4.5 max 5.2 | suite / release-build (binaries, desktop, android) |
| 11-29 08:00 | 52 | n=52 median 0.1 p90 4.3 max 6.8 | suite / dashboard-e2e (1/2) |
| 11-29 09:00 | 49 | n=49 median 3.2 p90 9.9 max 13.6 | build-and-test |
| 11-29 10:00 | 54 | n=54 median 0.7 p90 6.4 max 8.7 | suite / dashboard-e2e (2/2) |
| 11-29 12:00 | 17 | n=17 median 1.1 p90 3.6 max 4.4 | suite / integration (server-rest, browser) |
| 11-29 13:00 | 55 | n=55 median 1.5 p90 6.6 max 10.0 | suite / dashboard-e2e (1/2) |
| 11-29 14:00 | 73 | n=73 median 2.6 p90 7.4 max 12.1 | lint |
| 11-29 15:00 | 72 | n=72 median 1.5 p90 6.2 max 7.5 | suite / integration (server-rest, browser) |
| 11-29 16:00 | 66 | n=66 median 4.7 p90 12.7 max 15.5 | suite / dashboard-e2e (2/2) |
| 11-29 17:00 | 71 | n=71 median 6.0 p90 16.5 max 25.8 | suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 11-29 18:00 | 74 | n=74 median 2.6 p90 5.7 max 9.3 | build-and-test |
| 11-29 19:00 | 72 | n=72 median 4.0 p90 14.4 max 17.4 | build-and-test |
| 11-29 20:00 | 72 | n=72 median 0.2 p90 3.1 max 6.2 | suite / release-build (binaries, desktop, android) |
| 11-29 21:00 | 72 | n=72 median 1.6 p90 9.2 max 11.5 | build-and-test |
| 11-29 22:00 | 89 | n=89 median 3.1 p90 11.6 max 15.4 | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 11-29 23:00 | 19 | n=19 median 0.1 p90 3.5 max 3.6 | suite / edge-image / build and smoke (arm64) |

- all jobs, before: n=4289 median 1.1 p90 9.1 max 71.9
- all jobs, after: n=90 median 0.1 p90 0.5 max 3.6

Per run, the longest wait any of its jobs had (success and failure runs):

- before: n=201 median 6.4 p90 16.4 max 71.9
- after: n=7 median 3.6 p90 15.4 max 15.4

## 4. A merged pull request, ready to merged

Pull requests merged in the window. `before`: merged before the split. `after`: first queued after it. `straddle`: queued before, merged after. ready = the last ready event at or before the first queueing (creation when never a draft).

| part | before | straddle | after |
| --- | --- | --- | --- |
| ready to first queued | n=163 median 0.4 p90 122.4 max 599.1 | n=5 median 0.1 p90 13.9 max 13.9 | n=5 median 0.0 p90 231.1 max 231.1 |
| first queued to merged | n=163 median 121.8 p90 521.2 max 1380.2 | n=5 median 147.3 p90 460.2 max 460.2 | n=5 median 26.0 p90 52.5 max 52.5 |
| in the queue in stints that ended in removal | n=163 median 0.0 p90 207.2 max 998.2 | n=5 median 0.0 p90 255.0 max 255.0 | n=5 median 0.0 p90 0.0 max 0.0 |
| out of the queue between stints | n=163 median 0.0 p90 50.5 max 938.1 | n=5 median 0.0 p90 131.7 max 131.7 | n=5 median 0.0 p90 0.0 max 0.0 |
| last queueing to merged | n=163 median 102.0 p90 256.1 max 408.2 | n=5 median 132.6 p90 147.3 max 147.3 | n=5 median 26.0 p90 52.5 max 52.5 |
| last queueing to its first run created | n=161 median 56.6 p90 211.2 max 383.2 | n=5 median 83.1 p90 122.8 max 122.8 | n=5 median 0.3 p90 21.0 max 21.0 |
| first run created to the passing run created (repeats) | n=123 median 0.0 p90 28.6 max 91.7 | n=5 median 0.0 p90 19.7 max 19.7 | n=4 median 0.0 p90 3.1 max 3.1 |
| the passing run | n=123 median 32.1 p90 42.3 max 108.0 | n=5 median 24.4 p90 34.3 max 34.3 | n=4 median 22.1 p90 31.1 max 31.1 |
| passing run finished to merged | n=123 median 0.4 p90 0.5 max 0.5 | n=5 median 0.4 p90 9.3 max 9.3 | n=4 median 0.4 p90 0.5 max 0.5 |
| queue runs per pull request (count) | n=163 median 1.0 p90 2.0 max 5.0 | n=5 median 1.0 p90 2.0 max 2.0 | n=5 median 1.0 p90 2.0 max 2.0 |
| queue runs in the last stint (count) | n=163 median 1.0 p90 2.0 max 3.0 | n=5 median 1.0 p90 2.0 max 2.0 | n=5 median 1.0 p90 2.0 max 2.0 |
| times queued (count) | n=163 median 1.0 p90 2.0 max 5.0 | n=5 median 1.0 p90 4.0 max 4.0 | n=5 median 1.0 p90 1.0 max 1.0 |

- before: 163 merged; 40 queued more than once; 45 with more than one run in the last stint; sum of minutes: queue 35382, of which stints that ended in removal 8862, out of the queue 5917, repeats in the last stint 865, waiting for the first run 12957, the passing run 4169, after it 34
- straddle: 5 merged; 2 queued more than once; 2 with more than one run in the last stint; sum of minutes: queue 1048, of which stints that ended in removal 383, out of the queue 154, repeats in the last stint 23, waiting for the first run 341, the passing run 136, after it 11
- after: 5 merged; 0 queued more than once; 1 with more than one run in the last stint; sum of minutes: queue 158, of which stints that ended in removal 0, out of the queue 0, repeats in the last stint 3, waiting for the first run 22, the passing run 96, after it 2

## 5. Leaving the queue without merging

| period (by removal) | reason | removals | minutes in the queue before removal | runs in the stint | queued again | minutes until queued again |
| --- | --- | --- | --- | --- | --- | --- |
| before | failed_checks | 5 | n=5 median 67.5 p90 330.4 max 330.4 | n=5 median 1.0 p90 1.0 max 1.0 | 5 | n=5 median 25.8 p90 108.6 max 108.6 |
| before | manual | 47 | n=47 median 118.2 p90 340.1 max 363.1 | n=47 median 1.0 p90 2.0 max 2.0 | 46 | n=46 median 2.0 p90 230.9 max 938.1 |
| before | merge_conflict | 11 | n=11 median 200.7 p90 281.1 max 326.6 | n=11 median 0.0 p90 0.0 max 0.0 | 11 | n=11 median 250.4 p90 468.4 max 481.5 |
| after | manual | 1 | n=1 median 12.5 p90 12.5 max 12.5 | n=1 median 1.0 p90 1.0 max 1.0 | 0 | n=0 |
| after | merge_conflict | 1 | n=1 median 127.8 p90 127.8 max 127.8 | n=1 median 0.0 p90 0.0 max 0.0 | 1 | n=1 median 22.4 p90 22.4 max 22.4 |

What the last run of the stint had concluded when a `manual` removal happened (a person or an agent dequeued it):

- after, no finished run: 1
- before, cancelled: 2
- before, failure: 26
- before, no finished run: 19

Pull requests removed twice or more (any reason but merged):

| PR | removals | reasons in order | first queued | merged or last event |
| --- | --- | --- | --- | --- |
| #1132 | 4 | manual, manual, manual, manual | 11-27 10:48 | 11-28 06:46 (merged) |
| #1155 | 3 | manual, merge_conflict, merge_conflict | 11-27 10:22 | 11-28 09:22 (merged) |
| #1174 | 3 | manual, manual, manual | 11-27 16:11 | 11-28 06:07 (merged) |
| #1270 | 3 | manual, manual, manual | 11-29 01:12 | 11-29 05:59 (manual) |
| #1308 | 3 | manual, merge_conflict, manual | 11-29 15:28 | 11-29 23:08 (merged) |
| #1181 | 2 | manual, manual | 11-27 09:51 | 11-27 22:29 (merged) |
| #1176 | 2 | failed_checks, manual | 11-27 14:56 | 11-28 11:07 (merged) |
| #1187 | 2 | manual, manual | 11-27 15:59 | 11-28 02:32 (merged) |
| #1157 | 2 | manual, manual | 11-27 16:11 | 11-28 03:39 (merged) |
| #1220 | 2 | manual, manual | 11-27 23:05 | 11-28 07:04 (merged) |
| #1222 | 2 | manual, manual | 11-27 23:55 | 11-28 05:38 (merged) |
| #1149 | 2 | merge_conflict, manual | 11-28 01:46 | 11-28 10:28 (merged) |
| #1253 | 2 | manual, failed_checks | 11-28 15:49 | 11-28 17:13 (merged) |
| #1302 | 2 | manual, manual | 11-29 14:34 | 11-29 18:17 (merged) |
| #1289 | 2 | manual, manual | 11-29 20:06 | 11-30 02:04 (manual) |

## 6. Runs that did not pass: what ended each

GitHub does not stop the run of a group the queue discarded; the `changes` job of the next queue run cancels it (`scripts/ci-reap-queue-runs.sh`). So a cancelled run is one whose group was discarded, and the moment its first job was cancelled is later than the cause. Cause: the last removal other than a merge in the 15 minutes before that moment. `own removal`: this entry left the queue. `entry ahead`: another entry left, so the groups behind it were rebuilt. `a job had failed`: the run already had a failed job when it was cancelled, so its conclusion `cancelled` hides a failure.

| period | cancelled runs ended by | a job had failed | runs |
| --- | --- | --- | --- |
| after | entry ahead removed (manual) | no | 1 |
| after | own removal (manual) | yes | 1 |
| before | entry ahead removed (failed_checks) | yes | 2 |
| before | entry ahead removed (manual) | no | 24 |
| before | entry ahead removed (manual) | yes | 13 |
| before | entry ahead removed (merge_conflict) | no | 4 |
| before | not established | no | 3 |
| before | not established | yes | 2 |
| before | own removal (manual) | no | 2 |
| before | own removal (manual) | yes | 3 |

| run id | PR | created | first job cancelled | minutes run | built on | cause | jobs that had failed |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 45918736171 | #1163 | 11-27 00:46 | 11-27 01:06 | 20 | #1162 run 45916772971 | entry ahead removed (#1162, manual) | - |
| 45919920152 | #1158 | 11-27 00:59 | 11-27 01:06 | 7 | #1163 run 45918736171 | entry ahead removed (#1162, manual) | - |
| 45924126234 | #1161 | 11-27 01:42 | 11-27 01:53 | 11 | #1158 run 45920425881 | entry ahead removed (#1158, manual) | - |
| 45924618014 | #1156 | 11-27 01:47 | 11-27 01:53 | 5 | #1161 run 45924126234 | entry ahead removed (#1158, manual) | - |
| 45927801515 | #1154 | 11-27 02:21 | 11-27 02:31 | 10 | #1156 run 45925040590 | entry ahead removed (#1156, manual) | - |
| 45928476811 | #1162 | 11-27 02:27 | 11-27 02:31 | 3 | #1154 run 45927801515 | entry ahead removed (#1156, manual) | - |
| 45964180598 | #1182 | 11-27 08:14 | 11-27 08:39 | 25 | #1134 run 45963494353 | entry ahead removed (#1134, manual) | - |
| 45966291575 | #1189 | 11-27 08:31 | 11-27 08:39 | 8 | #1182 run 45964180598 | entry ahead removed (#1134, manual) | - |
| 45977184623 | #1150 | 11-27 09:51 | 11-27 10:26 | 35 | #1134 run 45970775776 | not established | build-and-test |
| 45981865669 | #1152 | 11-27 10:24 | 11-27 11:12 | 48 | #1151 run 45977186740 | not established | - |
| 45994728089 | #1160 | 11-27 11:58 | 11-27 12:41 | 43 | #1181 run 45988480576 | entry ahead removed (#1181, manual) | - |
| 45998352167 | #1192 | 11-27 12:24 | 11-27 12:41 | 17 | #1160 run 45994728089 | entry ahead removed (#1181, manual) | - |
| 46023657853 | #1201 | 11-27 15:18 | 11-27 15:38 | 20 | #1165 run 46020463545 | entry ahead removed (#1132, manual) | build-and-test, suite / windows-install / install (powershell, Node on PATH, desktop zip) |
| 46026062735 | #1198 | 11-27 15:34 | 11-27 15:37 | 4 | #1201 run 46023657853 | entry ahead removed (#1132, manual) | - |
| 46026334793 | #1201 | 11-27 15:35 | 11-27 15:37 | 2 | #1132 run 46018852895 | entry ahead removed (#1132, manual) | - |
| 46026336227 | #1198 | 11-27 15:35 | 11-27 15:37 | 2 | #1201 run 46026334793 | entry ahead removed (#1132, manual) | - |
| 46036392115 | #1185 | 11-27 16:46 | 11-27 17:09 | 23 | #1181 run 46035370190 | entry ahead removed (#1203, merge_conflict) | - |
| 46039306577 | #1212 | 11-27 17:07 | 11-27 17:09 | 2 | #1185 run 46036392115 | entry ahead removed (#1203, merge_conflict) | - |
| 46063174747 | #1181 | 11-27 20:22 | 11-27 20:26 | 5 | #1133 run 46060472377 | entry ahead removed (#1176, failed_checks) | lint |
| 46078561898 | #1148 | 11-27 22:45 | 11-27 23:21 | 36 | #1132 run 46076964488 | entry ahead removed (#1132, manual) | build-and-test |
| 46081726163 | #1200 | 11-27 23:18 | 11-27 23:21 | 3 | #1148 run 46078561898 | entry ahead removed (#1132, manual) | - |
| 46087098356 | #1176 | 11-28 00:17 | 11-28 00:34 | 16 | #1187 run 46085150649 | entry ahead removed (#1174, manual) | lint |
| 46087991230 | #1157 | 11-28 00:27 | 11-28 00:33 | 6 | #1176 run 46087098356 | entry ahead removed (#1174, manual) | lint |
| 46088170711 | #1157 | 11-28 00:29 | 11-28 00:55 | 26 | #1176 run 46088169349 | own removal (manual) | lint |
| 46093332671 | #1186 | 11-28 01:29 | 11-28 01:46 | 18 | #1132 run 46090769409 | entry ahead removed (#1220, manual) | build-and-test, lint |
| 46093752869 | #1187 | 11-28 01:34 | 11-28 01:46 | 13 | #1186 run 46093332671 | entry ahead removed (#1220, manual) | lint |
| 46094733605 | #1220 | 11-28 01:45 | 11-28 01:46 | 1 | #1206 run 46084867742 | own removal (manual) | - |
| 46094757431 | #1186 | 11-28 01:46 | 11-28 02:33 | 47 | #1206 run 46084867742 | not established | - |
| 46098592021 | #1221 | 11-28 02:32 | 11-28 03:05 | 33 | #1174 run 46098590792 | entry ahead removed (#1174, manual) | suite / kvm / make test-kvm |
| 46100870549 | #1157 | 11-28 03:01 | 11-28 03:05 | 4 | #1221 run 46098592021 | entry ahead removed (#1174, manual) | - |
| 46108825416 | #1222 | 11-28 04:43 | 11-28 05:08 | 25 | #1220 run 46107818555 | entry ahead removed (#1149, merge_conflict) | - |
| 46109955465 | #1226 | 11-28 04:58 | 11-28 05:07 | 9 | #1222 run 46108825416 | entry ahead removed (#1149, merge_conflict) | - |
| 46110667173 | #1222 | 11-28 05:07 | 11-28 05:38 | 31 | #1218 run 46103890054 | entry ahead removed (#1224, manual) | - |
| 46119531422 | #1223 | 11-28 07:04 | 11-28 07:29 | 25 | #1149 run 46118196060 | entry ahead removed (#1149, manual) | build-and-test, suite / windows-install / update (amd64, running aether.exe and desktop) |
| 46121013070 | #1233 | 11-28 07:23 | 11-28 07:29 | 6 | #1223 run 46119531422 | entry ahead removed (#1149, manual) | - |
| 46142728271 | #1238 | 11-28 12:02 | 11-28 12:26 | 24 | #1247 run 46142247444 | entry ahead removed (#1237, failed_checks) | suite / windows |
| 46144669797 | #1225 | 11-28 12:26 | 11-28 12:38 | 12 | #1197 run 46136368415 | own removal (manual) | - |
| 46144670879 | #1228 | 11-28 12:26 | 11-28 12:38 | 12 | #1225 run 46144669797 | own removal (manual) | build-and-test |
| 46193960316 | #1230 | 11-28 21:54 | 11-28 22:09 | 15 | #1229 run 46190484369 | not established | suite / windows |
| 46199063569 | #1215 | 11-28 22:55 | 11-28 23:26 | 30 | #1261 run 46197566334 | entry ahead removed (#1230, manual) | suite / windows |
| 46205809616 | #1250 | 11-29 00:19 | 11-29 01:14 | 55 | #1215 run 46204836726 | not established | - |
| 46212069400 | #1273 | 11-29 01:37 | 11-29 02:08 | 31 | #1270 run 46210252258 | entry ahead removed (#1270, manual) | build-and-test, suite / dashboard-e2e (2/2) |
| 46212904856 | #1268 | 11-29 01:49 | 11-29 02:08 | 19 | #1273 run 46212069400 | entry ahead removed (#1270, manual) | suite / windows-install / update (amd64, running aether.exe and desktop) |
| 46222126283 | #1257 | 11-29 03:50 | 11-29 04:02 | 13 | #1270 run 46220456783 | entry ahead removed (#1270, manual) | suite / windows |
| 46222933252 | #1279 | 11-29 04:01 | 11-29 04:02 | 1 | #1257 run 46222126283 | entry ahead removed (#1270, manual) | - |
| 46241704088 | #1286 | 11-29 08:15 | 11-29 08:44 | 29 | #1288 run 46240268086 | entry ahead removed (#1288, manual) | suite / integration (server-flows, scheduler, rest, agents, smoke) |
| 46246653407 | #1288 | 11-29 09:17 | 11-29 09:33 | 16 | #1285 run 46244807477 | entry ahead removed (#1285, manual) | - |
| 46286346393 | #1330 | 11-29 16:51 | 11-29 17:10 | 19 | #1302 run 46284986762 | entry ahead removed (#1311, manual) | - |
| 46287915847 | #1333 | 11-29 17:08 | 11-29 17:10 | 2 | #1330 run 46286346393 | entry ahead removed (#1311, manual) | - |
| 46300376836 | #1336 | 11-29 19:20 | 11-29 19:49 | 28 | #1319 run 46299850190 | own removal (manual) | build-and-test |
| 46302352796 | #1328 | 11-29 19:42 | 11-29 19:48 | 7 | #1336 run 46300376836 | entry ahead removed (#1336, manual) | - |
| 46313526970 | #1301 | 11-29 21:41 | 11-29 22:01 | 21 | #1289 run 46312149722 | entry ahead removed (#1289, manual) | - |
| 46314997190 | #1339 | 11-29 21:57 | 11-29 22:01 | 4 | #1301 run 46313526970 | entry ahead removed (#1289, manual) | - |
| 46337376036 | #1289 | 11-30 01:51 | 11-30 02:06 | 15 | #1343 run 46332506812 | own removal (manual) | build-and-test |
| 46338288912 | #1342 | 11-30 02:01 | 11-30 02:06 | 5 | #1289 run 46337376036 | entry ahead removed (#1289, manual) | - |

For a failed run: what happened to the entry next.

| period | after a failed run the entry | runs |
| --- | --- | --- |
| before | left the queue (failed_checks) | 5 |
| before | left the queue (manual) | 23 |
| before | left the queue (merged) | 33 |
| before | rebuilt in the same stint | 14 |
| before | still queued at the end of the window | 1 |

## 7. How deep the queue was

Entries in the queue (added and not yet removed), time-weighted over each period, and runs in progress (created and not yet ended).

- before (70.2 h): empty 6% of the time; more than 2 entries 79%; more than 5 55%; more than 10 22%; deepest 27
- after (4.3 h): empty 36% of the time; more than 2 entries 16%; more than 5 2%; more than 10 0%; deepest 6
